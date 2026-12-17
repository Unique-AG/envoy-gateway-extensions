// Package backend is the dummy application behind the gateway: it reports what it received so a black-box suite can
// assert on identity headers, routing, streaming, timeouts and uploads.
package backend

import (
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"google.golang.org/grpc"

	"github.com/Unique-AG/envoy-gateway-extensions/test/mock-services/internal/httpjson"
)

// Config holds the settings that differ per pod.
type Config struct {
	// Instance names this replica in every response (MOCK_INSTANCE).
	Instance string
	// UploadLimit is the largest PUT /upload body in bytes (MOCK_UPLOAD_LIMIT).
	UploadLimit int64
	// RoutePrefixes are the path prefixes the routes keep, answered like / (MOCK_ROUTE_PREFIXES).
	RoutePrefixes []string
	// IdleTimeout is how long a keep-alive connection may wait for its next request (MOCK_IDLE_TIMEOUT, 0: no limit). A
	// request after a longer wait gets a TCP reset and is not handled; the connection is not closed before, so a client
	// cannot see the expiry coming. Needs ConnContext and ConnState on the http.Server.
	IdleTimeout time.Duration
}

// Server serves the backend endpoints.
type Server struct {
	cfg   Config
	conns idleConns
	grpc  *grpc.Server
}

// New returns the backend handler.
func New(cfg Config) *Server {
	return &Server{cfg: cfg, conns: idleConns{since: map[net.Conn]time.Time{}, idle: map[net.Conn]time.Duration{}}, grpc: newGRPC()}
}

const (
	maxEchoBody = 1 << 20
	maxSeconds  = 3600
)

// ServeHTTP answers the same endpoints under / and under each route prefix.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if s.expired(r) {
		reset(w)
		return
	}
	if isGRPC(r) {
		s.grpc.ServeHTTP(w, r)
		return
	}
	route := httpjson.TrimRoutePrefix(r.URL.Path, s.cfg.RoutePrefixes)
	switch {
	case route == "/echo" || strings.HasPrefix(route, "/echo/"):
		s.echo(w, r)
	case route == "/graphql":
		s.graphql(w, r)
	case route == "/ws/echo":
		s.wsEcho(w, r)
	case route == "/sse":
		s.sse(w, r)
	case route == "/slow":
		s.slow(w, r)
	case route == "/upload":
		s.upload(w, r)
	case route == "/metrics":
		// Reaching this proves the gateway's block route for /metrics failed.
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = io.WriteString(w, "sandbox-backend-metrics-reached\n")
	case route == "/probe" || route == "/healthz":
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = io.WriteString(w, "ok\n")
	default:
		httpjson.Write(w, http.StatusNotFound, map[string]string{"error": "not found", "path": r.URL.Path})
	}
}

type echoResponse struct {
	Method     string              `json:"method"`
	Path       string              `json:"path"`
	RawQuery   string              `json:"rawQuery"`
	Headers    map[string][]string `json:"headers"`
	RemoteAddr string              `json:"remoteAddr"`
	Instance   string              `json:"instance"`
	Body       string              `json:"body"`
}

// echo reports the request as received. ?status= sets the response status and each ?set-header=Name:Value adds a
// response header, so pass-through of status and headers can be checked.
func (s *Server) echo(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	status := http.StatusOK
	if raw := query.Get("status"); raw != "" {
		code, err := strconv.Atoi(raw)
		if err != nil || code < 200 || code > 599 {
			httpjson.Write(w, http.StatusBadRequest, map[string]string{"error": "status must be 200 to 599"})
			return
		}
		status = code
	}
	for _, spec := range query["set-header"] {
		name, value, ok := strings.Cut(spec, ":")
		name = strings.TrimSpace(name)
		if !ok || name == "" {
			httpjson.Write(w, http.StatusBadRequest, map[string]string{"error": "set-header must be Name:Value"})
			return
		}
		w.Header().Add(name, strings.TrimSpace(value))
	}

	body, _ := io.ReadAll(io.LimitReader(r.Body, maxEchoBody))
	httpjson.Write(w, status, echoResponse{
		Method:     r.Method,
		Path:       r.URL.Path,
		RawQuery:   r.URL.RawQuery,
		Headers:    HeaderMap(r),
		RemoteAddr: r.RemoteAddr,
		Instance:   s.cfg.Instance,
		Body:       string(body),
	})
}

// HeaderMap returns every request header under its canonical name, including Host
// (Go moves it out of r.Header).
func HeaderMap(r *http.Request) map[string][]string {
	headers := make(map[string][]string, len(r.Header)+1)
	for name, values := range r.Header {
		headers[name] = append([]string(nil), values...)
	}
	if r.Host != "" {
		headers["Host"] = []string{r.Host}
	}
	return headers
}

// seconds reads a non-negative duration in (fractional) seconds from the query.
func seconds(query url.Values, name string, def float64) (time.Duration, bool) {
	value := def
	if raw := query.Get(name); raw != "" {
		parsed, err := strconv.ParseFloat(raw, 64)
		if err != nil || parsed < 0 || parsed > maxSeconds {
			return 0, false
		}
		value = parsed
	}
	return time.Duration(value * float64(time.Second)), true
}

// slow answers 200 after ?seconds=, to test the gateway's response timeouts.
func (s *Server) slow(w http.ResponseWriter, r *http.Request) {
	delay, ok := seconds(r.URL.Query(), "seconds", 1)
	if !ok {
		httpjson.Write(w, http.StatusBadRequest, map[string]string{"error": "seconds must be 0 to 3600"})
		return
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-timer.C:
		httpjson.Write(w, http.StatusOK, map[string]any{"seconds": delay.Seconds(), "instance": s.cfg.Instance})
	case <-r.Context().Done():
	}
}

// sse sends ?events= events with ?gap= seconds of silence between them and
// flushes each one, so buffering in the gateway shows as late events.
func (s *Server) sse(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	events := 5
	if raw := query.Get("events"); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < 1 || parsed > 100000 {
			httpjson.Write(w, http.StatusBadRequest, map[string]string{"error": "events must be 1 to 100000"})
			return
		}
		events = parsed
	}
	gap, ok := seconds(query, "gap", 1)
	if !ok {
		httpjson.Write(w, http.StatusBadRequest, map[string]string{"error": "gap must be 0 to 3600"})
		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache, no-transform")
	// Streaming services behind an nginx-based gateway send this header, which asks the gateway not to buffer.
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	rc := http.NewResponseController(w)
	for seq := 1; seq <= events; seq++ {
		if seq > 1 {
			timer := time.NewTimer(gap)
			select {
			case <-timer.C:
			case <-r.Context().Done():
				timer.Stop()
				return
			}
		}
		_, err := io.WriteString(w, "data: {\"seq\":"+strconv.Itoa(seq)+",\"instance\":"+strconv.Quote(s.cfg.Instance)+
			",\"remoteAddr\":"+strconv.Quote(r.RemoteAddr)+"}\n\n")
		if err != nil || rc.Flush() != nil {
			return
		}
	}
}

// upload counts the PUT body and answers 413 above the configured limit. It
// reads the whole body either way so the client sees the answer, not a reset.
func (s *Server) upload(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPut {
		w.Header().Set("Allow", http.MethodPut)
		httpjson.Write(w, http.StatusMethodNotAllowed, map[string]string{"error": "use PUT"})
		return
	}
	n, err := io.Copy(io.Discard, r.Body)
	if err != nil {
		httpjson.Write(w, http.StatusBadRequest, map[string]string{"error": "body read failed: " + err.Error()})
		return
	}
	if n > s.cfg.UploadLimit {
		httpjson.Write(w, http.StatusRequestEntityTooLarge, map[string]any{
			"error": "payload too large", "bytes": n, "limit": s.cfg.UploadLimit,
		})
		return
	}
	httpjson.Write(w, http.StatusOK, map[string]any{"bytes": n})
}

// isUpgrade reports whether r asks for a WebSocket upgrade.
func isUpgrade(r *http.Request) bool {
	if !strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
		return false
	}
	for _, token := range strings.Split(r.Header.Get("Connection"), ",") {
		if strings.EqualFold(strings.TrimSpace(token), "upgrade") {
			return true
		}
	}
	return false
}
