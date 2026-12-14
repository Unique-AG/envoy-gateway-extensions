package backend

import (
	"context"
	"net"
	"net/http"
	"sync"
	"time"
)

// connKey carries the connection of a request into its context.
type connKey struct{}

// idleConns tracks how long each keep-alive connection waited for its next request.
type idleConns struct {
	mu    sync.Mutex
	since map[net.Conn]time.Time // when the connection went idle
	idle  map[net.Conn]time.Duration
}

// ConnContext puts the connection into the context of its requests; set it as http.Server.ConnContext.
func (s *Server) ConnContext(ctx context.Context, c net.Conn) context.Context {
	return context.WithValue(ctx, connKey{}, c)
}

// ConnState records when a connection goes idle and, when its next request arrives, how long it was idle; set it as
// http.Server.ConnState.
func (s *Server) ConnState(c net.Conn, state http.ConnState) {
	if s.cfg.IdleTimeout <= 0 {
		return
	}
	s.conns.mu.Lock()
	defer s.conns.mu.Unlock()
	switch state {
	case http.StateIdle:
		s.conns.since[c] = time.Now()
	case http.StateActive:
		if since, ok := s.conns.since[c]; ok {
			s.conns.idle[c] = time.Since(since)
		}
	case http.StateHijacked, http.StateClosed:
		delete(s.conns.since, c)
		delete(s.conns.idle, c)
	case http.StateNew:
	}
}

// expired reports whether r arrived on a connection that was idle longer than IdleTimeout.
func (s *Server) expired(r *http.Request) bool {
	if s.cfg.IdleTimeout <= 0 {
		return false
	}
	c, ok := r.Context().Value(connKey{}).(net.Conn)
	if !ok {
		return false
	}
	s.conns.mu.Lock()
	defer s.conns.mu.Unlock()
	return s.conns.idle[c] > s.cfg.IdleTimeout
}

// reset drops the connection with a TCP reset and no answer, as a client sees it when its request crosses the
// server's close of an idle connection.
func reset(w http.ResponseWriter) {
	conn, _, err := http.NewResponseController(w).Hijack()
	if err != nil {
		return
	}
	if tcp, ok := conn.(*net.TCPConn); ok {
		_ = tcp.SetLinger(0)
	}
	_ = conn.Close()
}
