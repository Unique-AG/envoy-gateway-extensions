package sandbox

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// streamServer serves /sse and a graphql-transport-ws /graphql shaped like the backend.
func streamServer(t *testing.T) *Env {
	t.Helper()
	const host = "gateway.sandbox.test"
	caPEM, cert := testCA(t, host)
	mux := http.NewServeMux()
	mux.HandleFunc("/sse", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		for i := 1; i <= 3; i++ {
			fmt.Fprintf(w, "id: %d\ndata: {\"seq\":%d,\"instance\":\"pod-a\",\"remoteAddr\":%q}\n\n", i, i, r.RemoteAddr)
			_ = http.NewResponseController(w).Flush()
		}
	})
	mux.HandleFunc("/graphql", func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{GraphQLWSProtocol}})
		if err != nil {
			return
		}
		defer conn.CloseNow()
		ctx := r.Context()
		var msg wsMessage
		if readJSON(ctx, conn, &msg) != nil || msg.Type != "connection_init" {
			return
		}
		ack, _ := json.Marshal(WSAck{Headers: r.Header, RawQuery: r.URL.RawQuery, Instance: "pod-a", RemoteAddr: r.RemoteAddr})
		_ = writeJSON(ctx, conn, wsMessage{Type: "connection_ack", Payload: ack})
		if readJSON(ctx, conn, &msg) != nil || msg.Type != "subscribe" {
			return
		}
		for i := 1; i <= 2; i++ {
			payload, _ := json.Marshal(map[string]any{"data": map[string]any{"me": Me{UserID: r.Header.Get("X-User-Id")}, "seq": i}})
			_ = writeJSON(ctx, conn, wsMessage{ID: msg.ID, Type: "next", Payload: payload})
		}
		if r.URL.Query().Has("drop") {
			return // the connection drops without the protocol's complete
		}
		_ = writeJSON(ctx, conn, wsMessage{ID: msg.ID, Type: "complete"})
		_, _, _ = conn.Read(ctx)
	})
	srv := httptest.NewUnstartedServer(mux)
	srv.TLS = &tls.Config{Certificates: []tls.Certificate{cert}}
	srv.StartTLS()
	t.Cleanup(srv.Close)
	_, port, _ := net.SplitHostPort(srv.Listener.Addr().String())
	p, _ := strconv.Atoi(port)
	roots := x509.NewCertPool()
	roots.AppendCertsFromPEM(caPEM)
	path := DialPath{Kind: PathAddr, Addr: srv.Listener.Addr().String()}
	return &Env{Cfg: Config{Port: p, Hosts: Hosts{Services: host}}, Path: path, Roots: roots, client: NewHTTPClient(path, roots, true)}
}

func TestOpenSSEParsesEventsAndEnd(t *testing.T) {
	t.Parallel()
	env := streamServer(t)
	s, err := env.OpenSSE(context.Background(), env.Cfg.Hosts.Services, "/sse", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for i := 1; i <= 3; i++ {
		ev, err := s.Next(5 * time.Second)
		if err != nil || ev.Seq != i || ev.Instance != "pod-a" || ev.RemoteAddr == "" || ev.Received.IsZero() {
			t.Fatalf("event %d: %+v %v", i, ev, err)
		}
	}
	if _, err := s.Next(5 * time.Second); !errors.Is(err, ErrStreamEnded) {
		t.Fatalf("after the last event: %v", err)
	}
}

func TestSubscribeRunsTheProtocol(t *testing.T) {
	t.Parallel()
	env := streamServer(t)
	sub, err := env.Subscribe(context.Background(), env.Cfg.Hosts.Services, "/graphql?x=1",
		http.Header{"X-User-Id": {"u1"}}, 2)
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()
	if sub.Ack.RawQuery != "x=1" || sub.Ack.Echo().Header("x-user-id") != "u1" || sub.Ack.RemoteAddr == "" {
		t.Fatalf("ack %+v", sub.Ack)
	}
	for i := 1; i <= 2; i++ {
		ev, err := sub.Next(5 * time.Second)
		if err != nil || ev.Data.Seq != i || ev.Data.Me.UserID != "u1" || ev.Received.IsZero() {
			t.Fatalf("event %d: %+v %v", i, ev, err)
		}
	}
	if _, err := sub.Next(5 * time.Second); !errors.Is(err, ErrStreamCompleted) || !errors.Is(err, ErrStreamEnded) {
		t.Fatalf("after complete: %v", err)
	}
}

func TestSubscribeDroppedConnectionIsNotCompleted(t *testing.T) {
	t.Parallel()
	env := streamServer(t)
	sub, err := env.Subscribe(context.Background(), env.Cfg.Hosts.Services, "/graphql?drop=1", nil, 2)
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()
	for i := 1; i <= 2; i++ {
		if _, err := sub.Next(5 * time.Second); err != nil {
			t.Fatalf("event %d: %v", i, err)
		}
	}
	_, err = sub.Next(5 * time.Second)
	if !errors.Is(err, ErrStreamEnded) || errors.Is(err, ErrStreamCompleted) {
		t.Fatalf("after the dropped connection: want an end without completion, got %v", err)
	}
}

func TestDialWSReportsRefusedStatus(t *testing.T) {
	t.Parallel()
	env := streamServer(t)
	_, err := env.DialWS(context.Background(), env.Cfg.Hosts.Services, "/sse", nil)
	var hs *HandshakeError
	if !errors.As(err, &hs) || hs.Status != http.StatusOK {
		t.Fatalf("want a handshake error carrying the 200 of a non-WebSocket handler, got %v", err)
	}
}

type fakeItem struct {
	at  time.Time
	err error
}

// fakeLive replays items as a stream's reader queue would, then reports no event.
func fakeLive(items ...fakeItem) (*LiveStream, *int) {
	reads := 0
	return &LiveStream{
		next: func(d time.Duration) (time.Time, error) {
			reads++
			if len(items) == 0 {
				return time.Time{}, fmt.Errorf("%w within %s", ErrNoEvent, d)
			}
			it := items[0]
			items = items[1:]
			return it.at, it.err
		},
		close: func() {},
	}, &reads
}

func TestLiveStreamDelivering(t *testing.T) {
	t.Parallel()
	stale := time.Now().Add(-time.Minute)
	cases := []struct {
		name  string
		items []fakeItem
		want  bool
	}{
		{"end queued behind old events", []fakeItem{{at: stale}, {err: fmt.Errorf("%w: EOF", ErrStreamEnded)}}, false},
		{"old events, then silence", []fakeItem{{at: stale}, {at: stale}}, false},
		{"broken stream", []fakeItem{{err: errors.New("next payload: bad json")}}, false},
		{"old events, then a fresh one", []fakeItem{{at: stale}, {at: time.Now().Add(time.Hour)}}, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			s, _ := fakeLive(c.items...)
			if got := s.Delivering(time.Second); got != c.want || s.Ended() == c.want {
				t.Fatalf("Delivering %v, Ended %v; want Delivering %v", got, s.Ended(), c.want)
			}
		})
	}
}

func TestLiveStreamEndedIsFinal(t *testing.T) {
	t.Parallel()
	s, reads := fakeLive(fakeItem{at: time.Now().Add(time.Hour)})
	s.End()
	if s.Delivering(time.Second) || *reads != 0 {
		t.Fatalf("a stream given up counts as delivering again (reads %d)", *reads)
	}
}

func TestLiveStreamNextMarksOnlyAnEndOrError(t *testing.T) {
	t.Parallel()
	s, _ := fakeLive(fakeItem{at: time.Now()})
	if _, err := s.Next(time.Second); err != nil || s.Ended() {
		t.Fatalf("an event: %v, ended %v", err, s.Ended())
	}
	if _, err := s.Next(time.Second); !errors.Is(err, ErrNoEvent) || s.Ended() {
		t.Fatalf("a timeout must leave the stream open: %v, ended %v", err, s.Ended())
	}
	s, _ = fakeLive(fakeItem{err: fmt.Errorf("%w: complete", ErrStreamEnded)})
	if _, err := s.Next(time.Second); !errors.Is(err, ErrStreamEnded) || !s.Ended() {
		t.Fatalf("the end: %v, ended %v", err, s.Ended())
	}
}

func TestLiveStreamNextAfterSkipsBufferedEvents(t *testing.T) {
	t.Parallel()
	mark := time.Now()
	s, reads := fakeLive(fakeItem{at: mark.Add(-2 * time.Second)}, fakeItem{at: mark.Add(-time.Second)}, fakeItem{at: mark.Add(time.Second)})
	if err := s.NextAfter(mark, time.Second); err != nil || *reads != 3 {
		t.Fatalf("got %v after %d reads, want the third event", err, *reads)
	}
}

func TestFollowTracksRealStreams(t *testing.T) {
	t.Parallel()
	env := streamServer(t)
	sse, err := env.OpenSSE(context.Background(), env.Cfg.Hosts.Services, "/sse", nil)
	if err != nil {
		t.Fatal(err)
	}
	live := sse.Follow()
	defer live.Close()
	for i := 0; i < 3; i++ {
		if _, err := live.Next(5 * time.Second); err != nil {
			t.Fatalf("event %d: %v", i+1, err)
		}
	}
	// The server ends the stream after three events; Delivering reads the queued end instead of counting the stream.
	if live.Delivering(2 * time.Second) {
		t.Fatal("an ended SSE stream counts as delivering")
	}
}
