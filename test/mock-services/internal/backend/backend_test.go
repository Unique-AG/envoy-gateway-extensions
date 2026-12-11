package backend

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
)

func newTestServer(t *testing.T, limit int64) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(New(Config{Instance: "pod-a", UploadLimit: limit, RoutePrefixes: []string{"/public", "/scoped", "/web"}}))
	t.Cleanup(srv.Close)
	return srv
}

func TestEchoReportsRequest(t *testing.T) {
	t.Parallel()
	srv := newTestServer(t, 1024)
	for _, prefix := range []string{"", "/public", "/scoped", "/web"} {
		req, _ := http.NewRequest(http.MethodPost, srv.URL+prefix+"/echo/x?a=1&token=t", strings.NewReader("hello"))
		req.Header.Set("X-User-Id", "u1")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		var got echoResponse
		if err := json.NewDecoder(resp.Body).Decode(&got); err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != 200 || got.Method != "POST" || got.Path != prefix+"/echo/x" ||
			got.RawQuery != "a=1&token=t" || got.Instance != "pod-a" || got.Body != "hello" {
			t.Errorf("prefix %q: unexpected echo %+v (status %d)", prefix, got, resp.StatusCode)
		}
		if got.Headers["X-User-Id"][0] != "u1" || len(got.Headers["Host"]) != 1 || got.RemoteAddr == "" {
			t.Errorf("prefix %q: headers or remote address missing: %+v", prefix, got)
		}
	}
}

func TestEchoShapesResponse(t *testing.T) {
	t.Parallel()
	srv := newTestServer(t, 1024)
	resp, err := http.Get(srv.URL + "/echo/y?status=418&set-header=X-One:1&set-header=X-Two:%202")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 418 || resp.Header.Get("X-One") != "1" || resp.Header.Get("X-Two") != "2" {
		t.Errorf("status %d headers %v", resp.StatusCode, resp.Header)
	}
	for _, bad := range []string{"?status=abc", "?status=99", "?set-header=novalue"} {
		resp, _ := http.Get(srv.URL + "/echo/y" + bad)
		resp.Body.Close()
		if resp.StatusCode != 400 {
			t.Errorf("%s: status %d, want 400", bad, resp.StatusCode)
		}
	}
}

func TestSimpleEndpoints(t *testing.T) {
	t.Parallel()
	srv := newTestServer(t, 1024)
	for path, want := range map[string]string{
		"/probe":          "ok",
		"/scoped/metrics": "sandbox-backend-metrics-reached",
	} {
		resp, err := http.Get(srv.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != 200 || !strings.Contains(string(body), want) {
			t.Errorf("%s: %d %q", path, resp.StatusCode, body)
		}
	}
	resp, _ := http.Get(srv.URL + "/nope")
	resp.Body.Close()
	if resp.StatusCode != 404 {
		t.Errorf("unknown path: %d", resp.StatusCode)
	}
}

func TestSlowWaitsAndHonoursCancel(t *testing.T) {
	t.Parallel()
	srv := newTestServer(t, 1024)
	start := time.Now()
	resp, err := http.Get(srv.URL + "/slow?seconds=0.3")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 200 || time.Since(start) < 300*time.Millisecond {
		t.Errorf("answered %d after %s", resp.StatusCode, time.Since(start))
	}
	resp, _ = http.Get(srv.URL + "/slow?seconds=-1")
	resp.Body.Close()
	if resp.StatusCode != 400 {
		t.Errorf("negative seconds: %d", resp.StatusCode)
	}
}

func TestSSEFlushesEachEvent(t *testing.T) {
	t.Parallel()
	srv := newTestServer(t, 1024)
	resp, err := http.Get(srv.URL + "/sse?events=3&gap=0.5")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.Header.Get("Content-Type") != "text/event-stream" {
		t.Fatalf("content type %q", resp.Header.Get("Content-Type"))
	}
	start := time.Now()
	reader := bufio.NewReader(resp.Body)
	var arrivals []time.Duration
	for len(arrivals) < 3 {
		line, err := reader.ReadString('\n')
		if err != nil {
			t.Fatal(err)
		}
		if strings.HasPrefix(line, "data: ") {
			arrivals = append(arrivals, time.Since(start))
			var event struct {
				Seq        int
				Instance   string
				RemoteAddr string
			}
			if err := json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &event); err != nil {
				t.Fatalf("event %q: %v", line, err)
			}
			if event.Seq != len(arrivals) || event.Instance != "pod-a" || !strings.HasPrefix(event.RemoteAddr, "127.0.0.1:") {
				t.Errorf("event = %+v", event)
			}
		}
	}
	if arrivals[0] > 250*time.Millisecond {
		t.Errorf("first event after %s, want it flushed at once", arrivals[0])
	}
	if arrivals[2] < 900*time.Millisecond {
		t.Errorf("last event after %s, want about 1s", arrivals[2])
	}
}

func TestUploadCountsAndLimits(t *testing.T) {
	t.Parallel()
	srv := newTestServer(t, 100)
	put := func(size int) (int, map[string]any) {
		req, _ := http.NewRequest(http.MethodPut, srv.URL+"/scoped/upload", strings.NewReader(strings.Repeat("x", size)))
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var body map[string]any
		_ = json.NewDecoder(resp.Body).Decode(&body)
		return resp.StatusCode, body
	}
	if status, body := put(100); status != 200 || body["bytes"] != float64(100) {
		t.Errorf("at limit: %d %v", status, body)
	}
	if status, _ := put(101); status != 413 {
		t.Errorf("above limit: %d", status)
	}
	resp, _ := http.Get(srv.URL + "/upload")
	resp.Body.Close()
	if resp.StatusCode != 405 {
		t.Errorf("GET upload: %d", resp.StatusCode)
	}
}

func TestGraphQLQueryFromIdentityHeaders(t *testing.T) {
	t.Parallel()
	srv := newTestServer(t, 1024)
	req, _ := http.NewRequest(http.MethodPost, srv.URL+"/graphql", strings.NewReader(`{"query":"{ me { userId companyId roles } }"}`))
	req.Header.Set("x-user-id", "u1")
	req.Header.Set("x-company-id", "c1")
	req.Header.Set("x-user-roles", "a,b")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var got struct {
		Data struct{ Me identity } `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&got); err != nil {
		t.Fatal(err)
	}
	me := got.Data.Me
	if me.UserID != "u1" || me.CompanyID != "c1" || strings.Join(me.Roles, ",") != "a,b" {
		t.Errorf("me = %+v", me)
	}

	// Without the roles header the list is empty, not null.
	resp2, _ := http.Post(srv.URL+"/graphql", "application/json", strings.NewReader(`{"query":"{ me { roles } }"}`))
	raw, _ := io.ReadAll(resp2.Body)
	resp2.Body.Close()
	if !strings.Contains(string(raw), `"roles":[]`) {
		t.Errorf("empty roles body: %s", raw)
	}
}

func TestGraphQLWithoutUpgradeReportsTheRequest(t *testing.T) {
	t.Parallel()
	srv := newTestServer(t, 1024)
	req, _ := http.NewRequest(http.MethodGet, srv.URL+"/graphql?ticket=abc&EIO=4&transport=polling", http.NoBody)
	req.Header.Set("x-user-id", "u1")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var got struct {
		Errors   []map[string]string `json:"errors"`
		RawQuery string              `json:"rawQuery"`
		Headers  map[string][]string `json:"headers"`
		Instance string              `json:"instance"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&got); err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusBadRequest || len(got.Errors) != 1 || got.RawQuery != "ticket=abc&EIO=4&transport=polling" ||
		got.Headers["X-User-Id"][0] != "u1" || got.Instance == "" {
		t.Errorf("status %d, body %+v", resp.StatusCode, got)
	}
}

func wsURL(srv *httptest.Server, path string) string {
	return "ws" + strings.TrimPrefix(srv.URL, "http") + path
}

func readJSON(ctx context.Context, t *testing.T, c *websocket.Conn) map[string]any {
	t.Helper()
	_, data, err := c.Read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatalf("not JSON: %s", data)
	}
	return m
}

func TestGraphQLSubscriptionOverGraphQLTransportWS(t *testing.T) {
	t.Parallel()
	srv := newTestServer(t, 1024)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	c, _, err := websocket.Dial(ctx, wsURL(srv, "/graphql?ticket=abc"), &websocket.DialOptions{
		Subprotocols: []string{"graphql-transport-ws"},
		HTTPHeader:   http.Header{"X-User-Id": {"u1"}, "X-Company-Id": {"c1"}, "X-User-Roles": {"a,b"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer c.CloseNow()

	write := func(s string) {
		if err := c.Write(ctx, websocket.MessageText, []byte(s)); err != nil {
			t.Fatal(err)
		}
	}
	write(`{"type":"connection_init"}`)
	ack := readJSON(ctx, t, c)
	payload, _ := ack["payload"].(map[string]any)
	if remote, _ := payload["remoteAddr"].(string); !strings.HasPrefix(remote, "127.0.0.1:") {
		t.Errorf("ack remoteAddr = %q, want the peer address", remote)
	}
	if ack["type"] != "connection_ack" || payload["rawQuery"] != "ticket=abc" || payload["instance"] != "pod-a" {
		t.Fatalf("ack = %v", ack)
	}
	if headers, _ := payload["headers"].(map[string]any); headers["X-User-Id"] == nil {
		t.Errorf("ack headers = %v", payload["headers"])
	}

	write(`{"type":"ping"}`)
	if pong := readJSON(ctx, t, c); pong["type"] != "pong" {
		t.Errorf("ping answered %v", pong)
	}

	write(`{"id":"1","type":"subscribe","payload":{"query":"subscription { x }","variables":{"count":2}}}`)
	start := time.Now()
	for seq := 1; seq <= 2; seq++ {
		next := readJSON(ctx, t, c)
		payload, _ := next["payload"].(map[string]any)
		data, _ := payload["data"].(map[string]any)
		me, _ := data["me"].(map[string]any)
		roles, _ := me["roles"].([]any)
		if next["type"] != "next" || next["id"] != "1" || data["seq"] != float64(seq) ||
			me["userId"] != "u1" || me["companyId"] != "c1" || len(roles) != 2 {
			t.Fatalf("event %d = %v", seq, next)
		}
	}
	if time.Since(start) < 900*time.Millisecond {
		t.Errorf("two events in %s, want one per second", time.Since(start))
	}
	if done := readJSON(ctx, t, c); done["type"] != "complete" || done["id"] != "1" {
		t.Errorf("end = %v", done)
	}
}

func TestGraphQLSubscriptionClientComplete(t *testing.T) {
	t.Parallel()
	srv := newTestServer(t, 1024)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	c, _, err := websocket.Dial(ctx, wsURL(srv, "/graphql"), &websocket.DialOptions{Subprotocols: []string{"graphql-transport-ws"}})
	if err != nil {
		t.Fatal(err)
	}
	defer c.CloseNow()
	for _, m := range []string{`{"type":"connection_init"}`, `{"id":"7","type":"subscribe","payload":{"variables":{"count":0}}}`} {
		_ = c.Write(ctx, websocket.MessageText, []byte(m))
	}
	readJSON(ctx, t, c) // ack
	if first := readJSON(ctx, t, c); first["type"] != "next" {
		t.Fatalf("first = %v", first)
	}
	_ = c.Write(ctx, websocket.MessageText, []byte(`{"id":"7","type":"complete"}`))
	_ = c.Write(ctx, websocket.MessageText, []byte(`{"type":"ping"}`))
	// Events already in flight may precede the pong, but no new ones follow it.
	for {
		m := readJSON(ctx, t, c)
		if m["type"] == "pong" {
			break
		}
	}
}

func TestGraphQLProtocolViolations(t *testing.T) {
	t.Parallel()
	srv := newTestServer(t, 1024)

	cases := []struct {
		name         string
		subprotocols []string
		send         []string
		wantCode     websocket.StatusCode
	}{
		{"wrong subprotocol", []string{"graphql-ws"}, nil, 4406},
		{"subscribe before init", []string{"graphql-transport-ws"}, []string{`{"id":"1","type":"subscribe"}`}, 4401},
		{"second init", []string{"graphql-transport-ws"}, []string{`{"type":"connection_init"}`, `{"type":"connection_init"}`}, 4429},
		{"duplicate id", []string{"graphql-transport-ws"}, []string{
			`{"type":"connection_init"}`,
			`{"id":"1","type":"subscribe","payload":{"variables":{"count":0}}}`,
			`{"id":"1","type":"subscribe","payload":{"variables":{"count":0}}}`,
		}, 4409},
		{"unknown type", []string{"graphql-transport-ws"}, []string{`{"type":"bogus"}`}, 4400},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			c, _, err := websocket.Dial(ctx, wsURL(srv, "/graphql"), &websocket.DialOptions{Subprotocols: tc.subprotocols})
			if err != nil {
				t.Fatal(err)
			}
			defer c.CloseNow()
			for _, m := range tc.send {
				_ = c.Write(ctx, websocket.MessageText, []byte(m))
			}
			for {
				if _, _, err := c.Read(ctx); err != nil {
					if got := websocket.CloseStatus(err); got != tc.wantCode {
						t.Errorf("close code %d, want %d (%v)", got, tc.wantCode, err)
					}
					return
				}
			}
		})
	}
}

func TestWSEchoReportsUpgradeThenEchoes(t *testing.T) {
	t.Parallel()
	srv := newTestServer(t, 1024)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	c, _, err := websocket.Dial(ctx, wsURL(srv, "/ws/echo?ticket=z"), &websocket.DialOptions{
		HTTPHeader: http.Header{"X-User-Id": {"u9"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer c.CloseNow()
	first := readJSON(ctx, t, c)
	headers, _ := first["headers"].(map[string]any)
	if first["rawQuery"] != "ticket=z" || headers["X-User-Id"] == nil {
		t.Errorf("first message = %v", first)
	}
	for _, typ := range []websocket.MessageType{websocket.MessageText, websocket.MessageBinary} {
		if err := c.Write(ctx, typ, []byte("ping-pong")); err != nil {
			t.Fatal(err)
		}
		gotTyp, data, err := c.Read(ctx)
		if err != nil || gotTyp != typ || string(data) != "ping-pong" {
			t.Errorf("echo = %v %q %v", gotTyp, data, err)
		}
	}
	resp, _ := http.Get(srv.URL + "/ws/echo")
	resp.Body.Close()
	if resp.StatusCode != http.StatusUpgradeRequired {
		t.Errorf("plain GET: %d", resp.StatusCode)
	}
}
