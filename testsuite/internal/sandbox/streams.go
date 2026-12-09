package sandbox

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/coder/websocket"
)

// GraphQLWSProtocol is the subprotocol of the backend's /graphql upgrade.
const GraphQLWSProtocol = "graphql-transport-ws"

// ErrStreamEnded is returned by Next once the stream ended: the server completed it, closed it, or the read failed.
var ErrStreamEnded = errors.New("stream ended")

// ErrStreamCompleted is the ErrStreamEnded of a subscription the server completed by protocol (graphql-transport-ws
// "complete"); a closed connection or a read failure ends the stream without it.
var ErrStreamCompleted = fmt.Errorf("%w: completed by the server", ErrStreamEnded)

// ErrNoEvent is returned by Next when no event arrived within its timeout; the stream may still be open.
var ErrNoEvent = errors.New("no event")

// streamBuffer holds minutes of the backend's one event per second, so a reader never blocks and an event's
// Received time is when it arrived.
const streamBuffer = 256

// handshakeTimeout bounds a WebSocket dial and the wait for an SSE response's headers.
const handshakeTimeout = 20 * time.Second

// HandshakeError carries the HTTP status of a refused WebSocket upgrade.
type HandshakeError struct {
	Status int
	Err    error
}

func (e *HandshakeError) Error() string {
	return fmt.Sprintf("websocket upgrade answered %d: %v", e.Status, e.Err)
}

// DialWS opens a WebSocket to host+path over a new connection.
func (e *Env) DialWS(ctx context.Context, host, path string, header http.Header, subprotocols ...string) (*websocket.Conn, error) {
	dialCtx, cancel := context.WithTimeout(ctx, handshakeTimeout)
	defer cancel()
	conn, resp, err := websocket.Dial(dialCtx, e.Cfg.WSURL(host, path), &websocket.DialOptions{
		HTTPClient:   e.FreshClient(),
		HTTPHeader:   header,
		Subprotocols: subprotocols,
	})
	if err != nil {
		status := 0
		if resp != nil {
			status = resp.StatusCode
		}
		return nil, &HandshakeError{Status: status, Err: err}
	}
	conn.SetReadLimit(1 << 20)
	return conn, nil
}

// Subscription is one graphql-transport-ws subscription.
type Subscription struct {
	Ack    WSAck
	conn   *websocket.Conn
	events chan subscriptionItem
}

type subscriptionItem struct {
	event SubscriptionEvent
	err   error
}

type wsMessage struct {
	ID      string          `json:"id,omitempty"`
	Type    string          `json:"type"`
	Payload json.RawMessage `json:"payload,omitempty"`
}

// Subscribe opens /graphql on host+path, runs connection_init and subscribes
// to count identity events (0: until closed). The stream ends with ctx.
func (e *Env) Subscribe(ctx context.Context, host, path string, header http.Header, count int) (*Subscription, error) {
	conn, err := e.DialWS(ctx, host, path, header, GraphQLWSProtocol)
	if err != nil {
		return nil, err
	}
	fail := func(err error) (*Subscription, error) {
		conn.Close(websocket.StatusNormalClosure, "")
		return nil, err
	}
	stepCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	if err := writeJSON(stepCtx, conn, wsMessage{Type: "connection_init"}); err != nil {
		return fail(fmt.Errorf("connection_init: %w", err))
	}
	var ack wsMessage
	if err := readJSON(stepCtx, conn, &ack); err != nil {
		return fail(fmt.Errorf("waiting for connection_ack: %w", err))
	}
	if ack.Type != "connection_ack" {
		return fail(fmt.Errorf("want connection_ack, got %q", ack.Type))
	}
	sub := &Subscription{conn: conn, events: make(chan subscriptionItem, streamBuffer)}
	if len(ack.Payload) > 0 {
		if err := json.Unmarshal(ack.Payload, &sub.Ack); err != nil {
			return fail(fmt.Errorf("connection_ack payload: %w", err))
		}
	}
	payload, _ := json.Marshal(map[string]any{
		"query":     GraphQLSubscriptionMe,
		"variables": map[string]any{"count": count},
	})
	if err := writeJSON(stepCtx, conn, wsMessage{ID: "1", Type: "subscribe", Payload: payload}); err != nil {
		return fail(fmt.Errorf("subscribe: %w", err))
	}
	go sub.read(ctx)
	return sub, nil
}

func (s *Subscription) read(ctx context.Context) {
	defer close(s.events)
	send := func(item subscriptionItem) {
		select {
		case s.events <- item:
		case <-ctx.Done():
		}
	}
	for {
		var msg wsMessage
		if err := readJSON(ctx, s.conn, &msg); err != nil {
			send(subscriptionItem{err: fmt.Errorf("%w: %w", ErrStreamEnded, err)})
			return
		}
		switch msg.Type {
		case "next":
			ev := SubscriptionEvent{Received: time.Now()}
			if err := json.Unmarshal(msg.Payload, &ev); err != nil {
				send(subscriptionItem{err: fmt.Errorf("next payload: %w", err)})
				return
			}
			send(subscriptionItem{event: ev})
		case "complete":
			send(subscriptionItem{err: ErrStreamCompleted})
			return
		case "ping":
			_ = writeJSON(ctx, s.conn, wsMessage{Type: "pong"})
		case "error":
			send(subscriptionItem{err: fmt.Errorf("subscription error: %s", msg.Payload)})
			return
		}
	}
}

// Next waits up to timeout for the next event.
func (s *Subscription) Next(timeout time.Duration) (SubscriptionEvent, error) {
	select {
	case item, ok := <-s.events:
		if !ok {
			return SubscriptionEvent{}, ErrStreamEnded
		}
		return item.event, item.err
	case <-time.After(timeout):
		return SubscriptionEvent{}, fmt.Errorf("%w within %s", ErrNoEvent, timeout)
	}
}

// Close ends the subscription.
func (s *Subscription) Close() { s.conn.Close(websocket.StatusNormalClosure, "") }

// SSEStream is one open server-sent events response.
type SSEStream struct {
	Status int
	events chan sseItem
	cancel context.CancelFunc
}

type sseItem struct {
	event SSEEvent
	err   error
}

// OpenSSE starts GET host+path over a new connection and parses its events; the response headers must arrive within
// handshakeTimeout.
func (e *Env) OpenSSE(ctx context.Context, host, path string, header http.Header) (*SSEStream, error) {
	ctx, cancel := context.WithCancel(ctx)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, e.Cfg.URL(host, path), http.NoBody)
	if err != nil {
		cancel()
		return nil, fmt.Errorf("SSE request %s: %w", path, err)
	}
	for k, vs := range header {
		req.Header[k] = vs
	}
	req.Header.Set("Accept", "text/event-stream")
	headers := time.AfterFunc(handshakeTimeout, cancel)
	//nolint:bodyclose // the event reader goroutine below owns and closes the body.
	resp, err := e.FreshClient().Do(req)
	if !headers.Stop() {
		if err == nil {
			resp.Body.Close()
		}
		return nil, fmt.Errorf("SSE stream: no response headers within %s", handshakeTimeout)
	}
	if err != nil {
		cancel()
		return nil, fmt.Errorf("SSE stream: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		cancel()
		return nil, fmt.Errorf("%s: status %d", path, resp.StatusCode)
	}
	s := &SSEStream{Status: resp.StatusCode, events: make(chan sseItem, streamBuffer), cancel: cancel}
	send := func(item sseItem) {
		select {
		case s.events <- item:
		case <-ctx.Done():
		}
	}
	go func() {
		defer close(s.events)
		defer resp.Body.Close()
		scanner := bufio.NewScanner(resp.Body)
		var data strings.Builder
		for scanner.Scan() {
			line := scanner.Text()
			if v, ok := strings.CutPrefix(line, "data:"); ok {
				data.WriteString(strings.TrimSpace(v))
				continue
			}
			if line != "" || data.Len() == 0 {
				continue
			}
			ev := SSEEvent{Received: time.Now()}
			if err := json.Unmarshal([]byte(data.String()), &ev); err != nil {
				send(sseItem{err: fmt.Errorf("event data %q: %w", data.String(), err)})
				return
			}
			data.Reset()
			send(sseItem{event: ev})
		}
		send(sseItem{err: fmt.Errorf("%w: %w", ErrStreamEnded, scanner.Err())})
	}()
	return s, nil
}

// Next waits up to timeout for the next event.
func (s *SSEStream) Next(timeout time.Duration) (SSEEvent, error) {
	select {
	case item, ok := <-s.events:
		if !ok {
			return SSEEvent{}, ErrStreamEnded
		}
		return item.event, item.err
	case <-time.After(timeout):
		return SSEEvent{}, fmt.Errorf("%w within %s", ErrNoEvent, timeout)
	}
}

// Close ends the stream.
func (s *SSEStream) Close() { s.cancel() }

func writeJSON(ctx context.Context, conn *websocket.Conn, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return fmt.Errorf("encode message: %w", err)
	}
	if err := conn.Write(ctx, websocket.MessageText, b); err != nil {
		return fmt.Errorf("write message: %w", err)
	}
	return nil
}

func readJSON(ctx context.Context, conn *websocket.Conn, v any) error {
	_, b, err := conn.Read(ctx)
	if err != nil {
		return fmt.Errorf("read message: %w", err)
	}
	if err := json.Unmarshal(b, v); err != nil {
		return fmt.Errorf("decode message %q: %w", b, err)
	}
	return nil
}

// LiveStream follows an open subscription or SSE stream through a disruption. The reader queues a stream's end like
// an event, so a stream counts as ended only once that end was read; Delivering reads it.
type LiveStream struct {
	next  func(time.Duration) (time.Time, error) // the arrival time of the next event
	close func()
	ended bool
}

// Follow tracks the subscription as a LiveStream.
func (s *Subscription) Follow() *LiveStream {
	return &LiveStream{
		next:  func(d time.Duration) (time.Time, error) { ev, err := s.Next(d); return ev.Received, err },
		close: s.Close,
	}
}

// Follow tracks the SSE stream as a LiveStream.
func (s *SSEStream) Follow() *LiveStream {
	return &LiveStream{
		next:  func(d time.Duration) (time.Time, error) { ev, err := s.Next(d); return ev.Received, err },
		close: s.Close,
	}
}

// Next waits up to timeout for the next event and returns its arrival time. Any error but ErrNoEvent means the
// stream ended or broke, and marks it ended.
func (l *LiveStream) Next(timeout time.Duration) (time.Time, error) {
	at, err := l.next(timeout)
	if err != nil && !errors.Is(err, ErrNoEvent) {
		l.ended = true
	}
	return at, err
}

// NextAfter waits up to limit for an event that arrived after t, skipping events buffered before it.
func (l *LiveStream) NextAfter(t time.Time, limit time.Duration) error {
	deadline := time.Now().Add(limit)
	for {
		left := time.Until(deadline)
		if left <= 0 {
			return fmt.Errorf("%w arrived within %s", ErrNoEvent, limit)
		}
		at, err := l.Next(left)
		if err != nil {
			return err
		}
		if at.After(t) {
			return nil
		}
	}
}

// Delivering reports whether an event arrives after the call within limit. A stream that ended, also with its end
// still queued, or that stays silent is marked ended, so it no longer counts as open.
func (l *LiveStream) Delivering(limit time.Duration) bool {
	if l.ended || l.NextAfter(time.Now(), limit) != nil {
		l.ended = true
		return false
	}
	return true
}

// Ended reports whether the stream ended or was given up.
func (l *LiveStream) Ended() bool { return l.ended }

// End stops counting on the stream; it stays open until Close.
func (l *LiveStream) End() { l.ended = true }

// Close closes the stream.
func (l *LiveStream) Close() { l.close() }
