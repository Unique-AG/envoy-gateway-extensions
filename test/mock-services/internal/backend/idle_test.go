package backend

import (
	"bufio"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// keepAliveConn sends requests one after the other on one raw connection, as a gateway reuses a pooled one.
type keepAliveConn struct {
	conn net.Conn
	r    *bufio.Reader
}

func dialKeepAlive(t *testing.T, timeout time.Duration) keepAliveConn {
	t.Helper()
	backend := New(Config{Instance: "pod-a", IdleTimeout: timeout})
	srv := httptest.NewUnstartedServer(backend)
	srv.Config.ConnContext, srv.Config.ConnState = backend.ConnContext, backend.ConnState
	srv.Start()
	t.Cleanup(srv.Close)
	conn, err := net.Dial("tcp", srv.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return keepAliveConn{conn: conn, r: bufio.NewReader(conn)}
}

// post sends a POST and returns the status, or the error of the exchange.
func (k keepAliveConn) post(t *testing.T) (int, error) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, "http://backend/echo/idle", http.NoBody)
	if err != nil {
		t.Fatal(err)
	}
	_ = k.conn.SetDeadline(time.Now().Add(5 * time.Second))
	if err := req.Write(k.conn); err != nil {
		return 0, err
	}
	resp, err := http.ReadResponse(k.r, req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	return resp.StatusCode, nil
}

func TestIdleTimeout(t *testing.T) {
	t.Parallel()
	cases := map[string]struct {
		timeout, pause time.Duration
		expired        bool
	}{
		"reused within the timeout": {timeout: time.Second, pause: 50 * time.Millisecond},
		"reused after the timeout":  {timeout: 50 * time.Millisecond, pause: 300 * time.Millisecond, expired: true},
		"no timeout":                {pause: 300 * time.Millisecond},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			k := dialKeepAlive(t, tc.timeout)
			if status, err := k.post(t); err != nil || status != http.StatusOK {
				t.Fatalf("first request: status %d err %v, want 200", status, err)
			}
			time.Sleep(tc.pause)
			status, err := k.post(t)
			switch {
			case tc.expired && err == nil:
				t.Errorf("request on an expired connection got %d, want a reset", status)
			case !tc.expired && (err != nil || status != http.StatusOK):
				t.Errorf("second request: status %d err %v, want 200", status, err)
			}
		})
	}
}
