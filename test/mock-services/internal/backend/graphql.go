package backend

import (
	"context"
	"encoding/json"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/Unique-AG/envoy-gateway-extensions/test/mock-services/internal/httpjson"
)

const graphqlWSProtocol = "graphql-transport-ws"

var meQuery = regexp.MustCompile(`\bme\b`)

// identity is what the gateway stamps on a request after authentication.
type identity struct {
	UserID    string   `json:"userId"`
	CompanyID string   `json:"companyId"`
	Roles     []string `json:"roles"`
}

func identityFrom(r *http.Request) identity {
	roles := []string{}
	for _, role := range strings.Split(r.Header.Get("x-user-roles"), ",") {
		if role = strings.TrimSpace(role); role != "" {
			roles = append(roles, role)
		}
	}
	return identity{
		UserID:    r.Header.Get("x-user-id"),
		CompanyID: r.Header.Get("x-company-id"),
		Roles:     roles,
	}
}

func (s *Server) graphql(w http.ResponseWriter, r *http.Request) {
	if isUpgrade(r) {
		s.graphqlWS(w, r)
		return
	}
	if r.Method != http.MethodPost {
		// The request as received, so a test can see what a gateway let through on a request without an upgrade (the
		// polling start of a Socket.IO client carries the ticket in the query).
		httpjson.Write(w, http.StatusBadRequest, map[string]any{
			"errors":   []map[string]string{{"message": "use POST, or a WebSocket upgrade for subscriptions"}},
			"method":   r.Method,
			"path":     r.URL.Path,
			"rawQuery": r.URL.RawQuery,
			"headers":  HeaderMap(r),
			"instance": s.cfg.Instance,
		})
		return
	}
	var req struct {
		Query string `json:"query"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxEchoBody)).Decode(&req); err != nil {
		httpjson.Write(w, http.StatusBadRequest, map[string]any{
			"errors": []map[string]string{{"message": "request body must be JSON with a query"}},
		})
		return
	}
	if !meQuery.MatchString(req.Query) {
		httpjson.Write(w, http.StatusOK, map[string]any{
			"errors": []map[string]string{{"message": "only query { me { userId companyId roles } } is supported"}},
		})
		return
	}
	httpjson.Write(w, http.StatusOK, map[string]any{"data": map[string]any{"me": identityFrom(r)}})
}

// wsMessage is one graphql-transport-ws frame.
type wsMessage struct {
	ID      string          `json:"id,omitempty"`
	Type    string          `json:"type"`
	Payload json.RawMessage `json:"payload,omitempty"`
}

// initTimeout is how long a client may take to send connection_init.
const initTimeout = 10 * time.Second

// graphqlWS speaks graphql-transport-ws: the ack reports the upgrade request, each subscribe streams one event per
// second with its identity (variables.count events, default 5, 0 until the client completes).
func (s *Server) graphqlWS(w http.ResponseWriter, r *http.Request) {
	// The gateway enforces origins; this backend accepts any.
	c, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		Subprotocols:       []string{graphqlWSProtocol},
		InsecureSkipVerify: true,
	})
	if err != nil {
		return
	}
	defer c.CloseNow()
	if c.Subprotocol() != graphqlWSProtocol {
		_ = c.Close(4406, "Subprotocol not acceptable")
		return
	}

	who := identityFrom(r)
	ctx, cancel := context.WithCancel(r.Context())
	var wg sync.WaitGroup
	defer wg.Wait()
	defer cancel()

	send := func(msg wsMessage) error {
		data, _ := json.Marshal(msg)
		return c.Write(ctx, websocket.MessageText, data)
	}

	subs := map[string]context.CancelFunc{}
	var mu sync.Mutex
	acked := false

	for {
		readCtx, stop := ctx, func() {}
		if !acked {
			readCtx, stop = context.WithTimeout(ctx, initTimeout)
		}
		_, data, err := c.Read(readCtx)
		stop()
		if err != nil {
			if !acked && ctx.Err() == nil {
				_ = c.Close(4408, "Connection initialisation timeout")
			}
			return
		}
		var msg wsMessage
		if json.Unmarshal(data, &msg) != nil {
			_ = c.Close(4400, "Invalid message")
			return
		}

		switch msg.Type {
		case "connection_init":
			if acked {
				_ = c.Close(4429, "Too many initialisation requests")
				return
			}
			acked = true
			ack, _ := json.Marshal(map[string]any{
				"headers":    HeaderMap(r),
				"rawQuery":   r.URL.RawQuery,
				"instance":   s.cfg.Instance,
				"remoteAddr": r.RemoteAddr,
			})
			if send(wsMessage{Type: "connection_ack", Payload: ack}) != nil {
				return
			}
		case "ping":
			if send(wsMessage{Type: "pong"}) != nil {
				return
			}
		case "pong":
		case "subscribe":
			if !acked {
				_ = c.Close(4401, "Unauthorized")
				return
			}
			mu.Lock()
			_, exists := subs[msg.ID]
			subCtx, subCancel := context.WithCancel(ctx)
			if !exists {
				subs[msg.ID] = subCancel
			}
			mu.Unlock()
			if exists {
				subCancel()
				_ = c.Close(4409, "Subscriber for "+msg.ID+" already exists")
				return
			}
			wg.Add(1)
			go func(id string, payload json.RawMessage) {
				defer wg.Done()
				defer subCancel()
				s.stream(subCtx, id, subscribeCount(payload), who, send)
				mu.Lock()
				delete(subs, id)
				mu.Unlock()
			}(msg.ID, msg.Payload)
		case "complete":
			mu.Lock()
			if cancelSub, ok := subs[msg.ID]; ok {
				cancelSub()
			}
			mu.Unlock()
		default:
			_ = c.Close(4400, "Invalid message")
			return
		}
	}
}

// subscribeCount reads variables.count from a subscribe payload.
func subscribeCount(payload json.RawMessage) int {
	var p struct {
		Variables struct {
			Count *int `json:"count"`
		} `json:"variables"`
	}
	if json.Unmarshal(payload, &p) != nil || p.Variables.Count == nil || *p.Variables.Count < 0 {
		return 5
	}
	return *p.Variables.Count
}

// stream sends one event per second, then complete once count events went out.
func (s *Server) stream(ctx context.Context, id string, count int, who identity, send func(wsMessage) error) {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for seq := 1; count == 0 || seq <= count; seq++ {
		if seq > 1 {
			select {
			case <-ticker.C:
			case <-ctx.Done():
				return
			}
		}
		payload, _ := json.Marshal(map[string]any{"data": map[string]any{"me": who, "seq": seq}})
		if send(wsMessage{ID: id, Type: "next", Payload: payload}) != nil {
			return
		}
	}
	_ = send(wsMessage{ID: id, Type: "complete"})
}
