// Package streaming tests incremental delivery, long calls, long silences and
// upstream keep-alive (T-15 to T-17).
package streaming

import (
	"fmt"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/Unique-AG/envoy-gateway-extensions/testsuite/internal/sandbox"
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

// T-17: a request after 80 s without traffic does not hit a stale upstream connection.
func TestT17UpstreamKeepAlive(t *testing.T) {
	sandbox.Long(t)
	env := sandbox.Get(t)
	env.Run(t, "T-17", func(r *sandbox.Recorder) {
		const idle = 80 * time.Second
		token := env.ValidToken(r)
		send := func(phase string, n int) {
			for i := 0; i < n; i++ {
				resp := env.MustDo(r, sandbox.Request{Host: env.Cfg.Hosts.Services, Path: sandbox.EchoPath + "/t17", Header: sandbox.Bearer(token)})
				switch {
				case resp.Status == http.StatusOK:
				case phase == "after idle" && resp.Status == http.StatusBadGateway:
					// A stale upstream connection is the only outcome that may be a known finding.
					r.Findingf("%s request %d: 502, the gateway reused a stale upstream connection", phase, i+1)
				default:
					r.Errorf("%s request %d: status %d, want 200", phase, i+1, resp.Status)
				}
			}
		}
		send("warm-up", 10)
		time.Sleep(idle)
		send("after idle", 10)
	})
}
