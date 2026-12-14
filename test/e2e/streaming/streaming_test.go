// Package streaming tests incremental delivery, long calls, long silences and
// upstream keep-alive (T-15 to T-17).
package streaming

import (
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Unique-AG/envoy-gateway-extensions/test/e2e/internal/sandbox"
)

// T-15: SSE events arrive as they are sent, not buffered until the end.
func TestT15IncrementalStreaming(t *testing.T) {
	env := sandbox.Get(t)
	env.Run(t, "T-15", func(r *sandbox.Recorder) {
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
		total := time.Duration(events-1) * gap
		// Buffering is the only outcome that may be a known finding; a broken stream fails above.
		if first, last := arrivals[0], arrivals[events-1]; last-first < total/2 {
			r.Findingf("first event at %s, last at %s: events were buffered (want them about %s apart)", first, last, total)
		}
		for i := 1; i < events; i++ {
			if d := arrivals[i] - arrivals[i-1]; d < gap/2 {
				r.Findingf("events %d and %d arrived %s apart, want about %s", i, i+1, d, gap)
			}
		}
	})
}

// T-16: the streaming route allows long answers and long silences; the
// default route still ends a 75 s call with 504.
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
			resp, err := env.Do(r.Context(), sandbox.Request{
				Method: http.MethodPost, Host: host, Path: sandbox.EchoSlowPath + "?seconds=75",
				Header: sandbox.Bearer(token), Timeout: 3 * time.Minute,
			})
			switch {
			case err != nil:
				r.Errorf("75 s call on %s: %v", sandbox.EchoApp, err)
			case resp.Status != http.StatusGatewayTimeout:
				r.Errorf("75 s call on %s: status %d, want 504 from the default timeout", sandbox.EchoApp, resp.Status)
			}
		})
		wg.Wait()
	})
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
