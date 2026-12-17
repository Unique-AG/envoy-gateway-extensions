// Package streaming tests incremental delivery, long calls, long silences and
// upstream keep-alive (T-15 to T-17).
package streaming

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Unique-AG/envoy-gateway-extensions/test/e2e/internal/sandbox"
)

// T-15: SSE events arrive as they are sent, not buffered until the end. The suite's packages run side by side, so a
// load test next to this one can stall the path for a moment and release two events together. Buffering repeats, a stall
// does not: the test reports it only when a second run shows it too.
func TestT15IncrementalStreaming(t *testing.T) {
	env := sandbox.Get(t)
	env.Run(t, "T-15", func(r *sandbox.Recorder) {
		problems := streamingProblems(r, env)
		if len(problems) > 0 {
			r.Logf("events were not incremental, measuring again: %v", problems)
			problems = streamingProblems(r, env)
		}
		for _, p := range problems {
			r.Findingf("%s", p)
		}
	})
}

// streamingProblems reads a five-event stream with a 2 s gap and returns what shows buffering. A broken stream fails the
// test, because buffering is the only outcome that may be a known finding.
func streamingProblems(r *sandbox.Recorder, env *sandbox.Env) []string {
	const events, gap = 5, 2 * time.Second
	start := time.Now()
	stream, err := env.OpenSSE(r.Context(), env.Cfg.Hosts.Services,
		fmt.Sprintf("%s?events=%d&gap=%d", sandbox.StreamSSEPath, events, int(gap/time.Second)),
		sandbox.Bearer(env.ValidToken(r)))
	if err != nil {
		r.Fatalf("opening the stream: %v", err)
	}
	defer stream.Close()
	var arrivals []time.Duration
	for i := 0; i < events; i++ {
		if _, err := stream.Next(gap + 15*time.Second); err != nil {
			r.Fatalf("event %d of %d: %v", i+1, events, err)
		}
		arrivals = append(arrivals, time.Since(start))
	}
	r.Logf("event arrivals: %v", arrivals)
	var problems []string
	total := time.Duration(events-1) * gap
	if first, last := arrivals[0], arrivals[events-1]; last-first < total/2 {
		problems = append(problems, fmt.Sprintf("first event at %s, last at %s: events were buffered (want them about %s apart)", first, last, total))
	}
	for i := 1; i < events; i++ {
		if d := arrivals[i] - arrivals[i-1]; d < gap/2 {
			problems = append(problems, fmt.Sprintf("events %d and %d arrived %s apart, want about %s", i, i+1, d, gap))
		}
	}
	return problems
}

// T-16: the default route has no total limit but ends 60 s without a byte: a stream that keeps sending outlives the
// 60 s, a silence ends it, and a 75 s call gets 504 at about 60 s. The streaming route allows long answers and silences.
func TestT16LongCalls(t *testing.T) {
	sandbox.Long(t)
	env := sandbox.Get(t)
	env.Run(t, "T-16", func(r *sandbox.Recorder) {
		token := env.ValidToken(r)
		host := env.Cfg.Hosts.Services
		var wg sync.WaitGroup
		wg.Go(func() {
			resp, err := env.Do(r.Context(), sandbox.Request{
				Host: host, Path: sandbox.StreamSlowPath + "?seconds=90",
				Header: sandbox.Bearer(token), Timeout: 3 * time.Minute,
			})
			switch {
			case err != nil:
				r.Errorf("90 s call on %s: %v", sandbox.StreamApp, err)
			case resp.Status != http.StatusOK:
				r.Errorf("90 s call on %s: status %d, want 200", sandbox.StreamApp, resp.Status)
			}
		})
		wg.Go(func() {
			stream, err := env.OpenSSE(r.Context(), host, sandbox.StreamSSEPath+"?events=2&gap=120", sandbox.Bearer(token))
			if err != nil {
				r.Errorf("opening the silent stream: %v", err)
				return
			}
			defer stream.Close()
			for i := 1; i <= 2; i++ {
				if _, err := stream.Next(3 * time.Minute); err != nil {
					r.Errorf("silent stream event %d of 2 (120 s gap): %v", i, err)
					return
				}
			}
		})
		wg.Go(func() {
			// POST, like the chat calls: a gateway retries a timed-out GET on another target, which turns the
			// 60 s timeout into several minutes before the 504.
			start := time.Now()
			resp, err := env.Do(r.Context(), sandbox.Request{
				Method: http.MethodPost, Host: host, Path: sandbox.EchoSlowPath + "?seconds=75",
				Header: sandbox.Bearer(token), Timeout: 3 * time.Minute,
			})
			took := time.Since(start)
			switch {
			case err != nil:
				r.Errorf("75 s call on %s: %v", sandbox.EchoApp, err)
			case resp.Status != http.StatusGatewayTimeout:
				r.Errorf("75 s call on %s: status %d, want 504 from the default timeout", sandbox.EchoApp, resp.Status)
			case !idleCut(took):
				r.Errorf("75 s call on %s: 504 after %s, want it after %s to %s", sandbox.EchoApp, took.Round(time.Second), idleCutEarliest, idleCutLatest)
			}
		})
		wg.Go(func() { activeStream(r, env, token) })
		wg.Go(func() { silenceAfterHeaders(r, env, token) })
		wg.Go(func() { pacedUpload(r, env, token) })
		wg.Wait()
	})
}

// The window in which the default route's 60 s idle timeout must end a silent request.
const idleCutEarliest, idleCutLatest = 55 * time.Second, 70 * time.Second

func idleCut(d time.Duration) bool { return d >= idleCutEarliest && d <= idleCutLatest }

// activeStream reads an event stream on the default route for 144 s, more than twice the idle timeout: every event
// must arrive, so the route has no total limit.
func activeStream(r *sandbox.Recorder, env *sandbox.Env, token string) {
	const events, gap = 12, 12 * time.Second
	stream, err := env.OpenSSE(r.Context(), env.Cfg.Hosts.Services,
		fmt.Sprintf("%s?events=%d&gap=%d", sandbox.EchoSSEPath, events, int(gap/time.Second)), sandbox.Bearer(token))
	if err != nil {
		r.Errorf("opening the active stream on %s: %v", sandbox.EchoApp, err)
		return
	}
	defer stream.Close()
	for i := 1; i <= events; i++ {
		if _, err := stream.Next(gap + 15*time.Second); err != nil {
			r.Errorf("active stream on %s, event %d of %d (%s apart): %v", sandbox.EchoApp, i, events, gap, err)
			return
		}
	}
}

// silenceAfterHeaders opens a stream on the default route whose second event comes 75 s after the first: the gateway
// must end the stream about 60 s after the first event, and the second must not arrive.
func silenceAfterHeaders(r *sandbox.Recorder, env *sandbox.Env, token string) {
	stream, err := env.OpenSSE(r.Context(), env.Cfg.Hosts.Services, sandbox.EchoSSEPath+"?events=2&gap=75", sandbox.Bearer(token))
	if err != nil {
		r.Errorf("opening the stream that falls silent on %s: %v", sandbox.EchoApp, err)
		return
	}
	defer stream.Close()
	first, err := stream.Next(30 * time.Second)
	if err != nil {
		r.Errorf("stream that falls silent on %s, first event: %v", sandbox.EchoApp, err)
		return
	}
	if _, err := stream.Next(2 * time.Minute); err == nil {
		r.Errorf("stream that falls silent on %s: the event after 75 s of silence arrived, want the stream cut", sandbox.EchoApp)
	} else if took := time.Since(first.Received); !idleCut(took) {
		r.Errorf("stream that falls silent on %s: ended %s after the first event (%v), want after %s to %s",
			sandbox.EchoApp, took.Round(time.Second), err, idleCutEarliest, idleCutLatest)
	}
}

// pacedUpload sends a body on the default route over 120 s, a chunk every half second: an upload that keeps sending
// must not be cut by the idle timeout.
func pacedUpload(r *sandbox.Recorder, env *sandbox.Env, token string) {
	const chunks, chunk, gap = 240, 64 << 10, 500 * time.Millisecond
	body := &pacedReader{left: chunks, chunk: make([]byte, chunk), gap: gap}
	resp, err := env.Do(r.Context(), sandbox.Request{
		Method: http.MethodPut, Host: env.Cfg.Hosts.Services, Path: sandbox.EchoUploadPath,
		Header: sandbox.Bearer(token), Body: body, Timeout: 4 * time.Minute,
	})
	switch {
	case err != nil:
		r.Errorf("120 s upload on %s: %v", sandbox.EchoApp, err)
	case resp.Status != http.StatusOK:
		r.Errorf("120 s upload on %s: status %d %s, want 200", sandbox.EchoApp, resp.Status, sandbox.Snippet(resp.Body))
	default:
		var got sandbox.UploadResult
		if err := json.Unmarshal(resp.Body, &got); err != nil || got.Bytes != chunks*chunk {
			r.Errorf("120 s upload on %s: backend got %s, want %d bytes", sandbox.EchoApp, sandbox.Snippet(resp.Body), chunks*chunk)
		}
	}
}

// pacedReader yields left chunks, the first at once and each further one after gap.
type pacedReader struct {
	left, sent int
	chunk      []byte
	gap        time.Duration
	pending    []byte
}

func (p *pacedReader) Read(b []byte) (int, error) {
	if len(p.pending) == 0 {
		if p.left == 0 {
			return 0, io.EOF
		}
		if p.sent > 0 {
			time.Sleep(p.gap)
		}
		p.left--
		p.sent++
		p.pending = p.chunk
	}
	n := copy(b, p.pending)
	p.pending = p.pending[n:]
	return n, nil
}

// T-17: no request after a long idle phase goes out on an upstream connection the backend has given up. The sandbox
// backend resets a keep-alive connection reused after more than the services' 75 s idle, without closing it before, so a
// gateway that keeps idle upstream connections longer answers 502.
func TestT17UpstreamKeepAlive(t *testing.T) {
	sandbox.Long(t)
	env := sandbox.Get(t)
	env.Run(t, "T-17", func(r *sandbox.Recorder) {
		// Longer than the backend's keep-alive, shorter than a gateway upstream idle timeout that is too long.
		const idle, requests, parallel = 80 * time.Second, 64, 16
		token := env.ValidToken(r)
		burst := func(phase string) {
			// New client connections spread the requests over every gateway replica and worker; parallel requests open
			// several upstream connections in each.
			client := env.FreshClient()
			slots := make(chan struct{}, parallel)
			var wg sync.WaitGroup
			for i := range requests {
				wg.Go(func() {
					slots <- struct{}{}
					defer func() { <-slots }()
					// POST: a gateway may retry an idempotent request on a new connection, which hides the 502.
					resp, err := env.Do(r.Context(), sandbox.Request{
						Method: http.MethodPost, Host: env.Cfg.Hosts.Services, Path: sandbox.EchoPath + "/t17",
						Header: sandbox.Bearer(token), Body: strings.NewReader("t17"), Client: client,
					})
					switch {
					case err != nil:
						r.Errorf("%s request %d: %v", phase, i+1, err)
					case resp.Status == http.StatusOK:
					case resp.Status == http.StatusBadGateway:
						// A stale upstream connection is the only outcome that may be a known finding.
						r.Findingf("%s request %d: 502, the gateway reused an upstream connection the backend had expired", phase, i+1)
					default:
						r.Errorf("%s request %d: status %d, want 200", phase, i+1, resp.Status)
					}
				})
			}
			wg.Wait()
		}
		burst("warm-up")
		time.Sleep(idle)
		burst("after idle")
	})
}
