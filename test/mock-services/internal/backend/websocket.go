package backend

import (
	"context"
	"encoding/json"
	"net/http"

	"github.com/coder/websocket"
)

// wsEcho is a plain WebSocket echo. Its first message reports the upgrade
// request as the backend saw it, so a test can check which headers survived.
func (s *Server) wsEcho(w http.ResponseWriter, r *http.Request) {
	if !isUpgrade(r) {
		http.Error(w, "WebSocket upgrade required", http.StatusUpgradeRequired)
		return
	}
	// The gateway enforces origins; this backend accepts any.
	c, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
	if err != nil {
		return
	}
	defer c.CloseNow()
	c.SetReadLimit(maxEchoBody)

	ctx := r.Context()
	first, _ := json.Marshal(map[string]any{
		"path":       r.URL.Path,
		"rawQuery":   r.URL.RawQuery,
		"headers":    HeaderMap(r),
		"remoteAddr": r.RemoteAddr,
		"instance":   s.cfg.Instance,
	})
	if c.Write(ctx, websocket.MessageText, first) != nil {
		return
	}
	echoLoop(ctx, c)
}

func echoLoop(ctx context.Context, c *websocket.Conn) {
	for {
		typ, data, err := c.Read(ctx)
		if err != nil {
			return
		}
		if c.Write(ctx, typ, data) != nil {
			return
		}
	}
}
