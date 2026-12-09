package main

import (
	"context"
	"io"
	"net"
	"net/http"
	"testing"
	"time"
)

func TestNewHandlerPicksRoleAndPort(t *testing.T) {
	t.Parallel()
	for role, port := range map[string]string{"backend": "8080", "idp": "8080", "apprepo": "8088"} {
		handler, got, err := newHandler(role)
		if err != nil || handler == nil || got != port {
			t.Errorf("role %s: handler %v port %q err %v, want port %s", role, handler, got, err, port)
		}
	}
	for _, role := range []string{"", "gateway"} {
		if _, _, err := newHandler(role); err == nil {
			t.Errorf("role %q accepted", role)
		}
	}
}

func TestBackendRejectsBadUploadLimit(t *testing.T) {
	t.Setenv("SANDBOX_UPLOAD_LIMIT", "lots")
	if _, _, err := newHandler("backend"); err == nil {
		t.Error("non-numeric SANDBOX_UPLOAD_LIMIT accepted")
	}
}

func TestServeWaitsForRequestsInFlight(t *testing.T) {
	t.Parallel()
	started, release := make(chan struct{}), make(chan struct{})
	srv := &http.Server{ReadHeaderTimeout: time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		close(started)
		<-release
		_, _ = w.Write([]byte("done"))
	})}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithCancel(t.Context())
	served := make(chan error, 1)
	go func() { served <- serve(ctx, srv, ln, 10*time.Millisecond) }()

	answered := make(chan string, 1)
	go func() {
		resp, err := http.Get("http://" + ln.Addr().String())
		if err != nil {
			answered <- err.Error()
			return
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		answered <- string(body)
	}()
	<-started
	stop()
	select {
	case err := <-served:
		t.Fatalf("serve returned while a request was in flight: %v", err)
	case <-time.After(300 * time.Millisecond):
	}
	close(release)
	if got := <-answered; got != "done" {
		t.Fatalf("request in flight got %q, want the full answer", got)
	}
	if err := <-served; err != nil {
		t.Fatalf("serve: %v", err)
	}
}
