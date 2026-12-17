// Package limits tests body and header size limits and the longest uploads, silences and connections a gateway holds
// (T-18, T-19, T-42).
package limits

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/Unique-AG/envoy-gateway-extensions/test/e2e/internal/sandbox"
)

const mib = 1 << 20

// zeros is an endless body source.
type zeros struct{}

func (zeros) Read(p []byte) (int, error) {
	clear(p)
	return len(p), nil
}

// T-18: a 500 MiB upload reaches the app; 520 MiB gets the app's own 413.
func TestT18LargeUpload(t *testing.T) {
	sandbox.Long(t)
	env := sandbox.Get(t)
	env.Run(t, "T-18", func(r *sandbox.Recorder) {
		upload := func(size int64) sandbox.Response {
			resp, err := env.Do(r.Context(), sandbox.Request{
				Method: http.MethodPut, Host: env.Cfg.Hosts.Services, Path: sandbox.ScopedUploadPath,
				Header:        http.Header{"Content-Type": {"application/octet-stream"}},
				Body:          io.LimitReader(zeros{}, size),
				ContentLength: size,
				Client:        env.FreshClient(),
				Timeout:       10 * time.Minute,
			})
			if err != nil {
				r.Fatalf("PUT %d MiB: %v", size/mib, err)
			}
			return resp
		}
		const small, large = 500 * mib, 520 * mib
		if small >= sandbox.UploadLimit || large <= sandbox.UploadLimit {
			r.Fatalf("test sizes do not straddle the backend limit of %d MiB", sandbox.UploadLimit/mib)
		}
		resp := upload(small)
		var ok sandbox.UploadResult
		if resp.Status != http.StatusOK || json.Unmarshal(resp.Body, &ok) != nil || ok.Bytes != small {
			r.Errorf("500 MiB: %d %s, want 200 with bytes=%d", resp.Status, sandbox.Snippet(resp.Body), int64(small))
		}
		resp = upload(large)
		var rejected sandbox.UploadRejected
		if resp.Status != http.StatusRequestEntityTooLarge {
			r.Errorf("520 MiB: status %d, want 413", resp.Status)
		} else if json.Unmarshal(resp.Body, &rejected) != nil || rejected.Limit != sandbox.UploadLimit {
			r.Errorf("520 MiB: the 413 is not the app's own answer: %s", sandbox.Snippet(resp.Body))
		}
	})
}

// T-19: a 100 KiB request header reaches the backend intact.
func TestT19LargeHeaders(t *testing.T) {
	env := sandbox.Get(t)
	env.Run(t, "T-19", func(r *sandbox.Recorder) {
		value := strings.Repeat("c", 100<<10)
		h := sandbox.Bearer(env.ValidToken(r))
		h.Set("X-Sandbox-Large", value)
		resp := env.MustDo(r, sandbox.Request{Host: env.Cfg.Hosts.Services, Path: sandbox.EchoPath + "/t19", Header: h})
		echo, ok := resp.Echo()
		if resp.Status != http.StatusOK || !ok {
			r.Fatalf("100 KiB header: status %d %s, want 200 from the backend", resp.Status, sandbox.Snippet(resp.Body))
		}
		if got := echo.Header("X-Sandbox-Large"); got != value {
			r.Errorf("100 KiB header arrived with %d bytes, want %d", len(got), len(value))
		}
	})
}

// T-42: the limits of a production-shaped gateway. A request header just under 128 KiB reaches the backend and a larger
// one is refused at the gateway (431, or 400 from an nginx-based one); the largest uploads and a 300 s silence on a
// stream pass. The soak run holds the connections and the request that take hours (TestT42Soak).
func TestT42Limits(t *testing.T) {
	env := sandbox.Get(t)
	env.Run(t, "T-42", func(r *sandbox.Recorder) {
		token := env.ValidToken(r)
		host := env.Cfg.Hosts.Services

		// The 128 KiB limit counts every header of the request, so the value stays 4 KiB under it for the others.
		const justUnder, over = 124 << 10, 140 << 10
		for _, c := range []struct {
			size int
			want string
		}{{justUnder, "reach the backend"}, {over, "be refused at the gateway"}} {
			h := sandbox.Bearer(token)
			value := strings.Repeat("h", c.size)
			h.Set("X-Sandbox-Large", value)
			resp, err := env.Do(r.Context(), sandbox.Request{Host: host, Path: sandbox.EchoPath + "/t42", Header: h, Client: env.FreshClient()})
			echo, fromBackend := resp.Echo()
			switch {
			case c.size == justUnder && (err != nil || resp.Status != http.StatusOK || !fromBackend || echo.Header("X-Sandbox-Large") != value):
				r.Errorf("a %d KiB header must %s: status %d, error %v", c.size>>10, c.want, resp.Status, err)
			case c.size == over && err != nil:
				r.Errorf("a %d KiB header must %s: %v", c.size>>10, c.want, err)
			case c.size == over:
				r.Logf("a %d KiB header answered %d %s", c.size>>10, resp.Status, sandbox.Snippet(resp.Body))
				if fromBackend || (resp.Status != http.StatusRequestHeaderFieldsTooLarge && resp.Status != http.StatusBadRequest) {
					r.Errorf("a %d KiB header must %s with 431 or 400, got %d (backend answered: %t)", c.size>>10, c.want, resp.Status, fromBackend)
				}
			}
		}

		if testing.Short() {
			r.Logf("uploads and the silent stream skipped: long part of the test, skipped with -short")
			return
		}
		var wg sync.WaitGroup
		wg.Go(func() {
			// 300 s between two events, 100 s past the 120 s silence T-16 holds.
			stream, err := env.OpenSSE(r.Context(), host, sandbox.StreamSSEPath+"?events=2&gap=300", sandbox.Bearer(token))
			if err != nil {
				r.Errorf("opening the stream with a 300 s silence: %v", err)
				return
			}
			defer stream.Close()
			for i := 1; i <= 2; i++ {
				if _, err := stream.Next(6 * time.Minute); err != nil {
					r.Errorf("event %d of 2 (300 s silence): %v", i, err)
					return
				}
			}
		})
		wg.Go(func() {
			// 1 GiB must pass. 2 GiB needs the disk and memory of the host and of the gateway's buffering, so a failure
			// there is logged as the limit reached (a 413 of the gateway included); it never hides a failure at 1 GiB.
			largest := int64(0)
			for _, size := range []int64{1 << 30, 2 << 30} {
				start := time.Now()
				resp, err := env.Do(r.Context(), sandbox.Request{
					Method: http.MethodPut, Host: host, Path: sandbox.StreamUploadPath,
					Header:        http.Header{"Content-Type": {"application/octet-stream"}},
					Body:          io.LimitReader(zeros{}, size),
					ContentLength: size,
					Client:        env.FreshClient(),
					Timeout:       15 * time.Minute,
				})
				var ok sandbox.UploadResult
				if err == nil && resp.Status == http.StatusOK && json.Unmarshal(resp.Body, &ok) == nil && ok.Bytes == size {
					largest = size
					r.Logf("upload of %d GiB: 200 in %s", size>>30, time.Since(start).Round(time.Second))
					continue
				}
				reason := fmt.Sprintf("status %d %s", resp.Status, sandbox.Snippet(resp.Body))
				if err != nil {
					reason = err.Error()
				}
				if size == 1<<30 {
					r.Errorf("upload of 1 GiB: %s", reason)
				} else {
					r.Logf("upload of %d GiB: not sustained after %s (%s)", size>>30, time.Since(start).Round(time.Second), reason)
				}
				break
			}
			r.Logf("largest upload sustained: %d GiB", largest>>30)
		})
		wg.Wait()
	})
}

// The longest request of the soak run: just under the hour the stream route allows, so the answer and the route's own
// timeout never race.
const longestRequest = 59*time.Minute + 30*time.Second

// TestT42Soak holds what takes hours: a WebSocket that stays active, a WebSocket that stays idle and one request that
// waits for the answer, each for E2E_SOAK_DURATION (the request for at most 59.5 minutes). It reports the limit it
// reached. The idle WebSocket closing early is only logged (T-10 asserts the 15 minutes); the other two failing is a
// failure.
func TestT42Soak(t *testing.T) {
	env := sandbox.Get(t)
	env.Run(t, "T-42", func(r *sandbox.Recorder) {
		soak := env.Cfg.SoakDuration
		if soak == 0 {
			r.Skipf("E2E_SOAK_DURATION is not set: the soak run holds a WebSocket and a request for that long (for example 1h)")
		}
		token := env.ValidToken(r)
		host := env.Cfg.Hosts.Services
		start := time.Now()
		var wg sync.WaitGroup

		wg.Go(func() { // a request that waits for its answer
			wait := min(soak, longestRequest)
			resp, err := env.Do(r.Context(), sandbox.Request{
				Host: host, Path: fmt.Sprintf("%s?seconds=%d", sandbox.StreamSlowPath, int(wait/time.Second)),
				Header: sandbox.Bearer(token), Timeout: wait + 3*time.Minute,
			})
			switch {
			case err != nil:
				r.Errorf("request held for %s: failed after %s: %v", wait, time.Since(start).Round(time.Second), err)
			case resp.Status != http.StatusOK:
				r.Errorf("request held for %s: status %d after %s", wait, resp.Status, time.Since(start).Round(time.Second))
			default:
				r.Logf("limit reached: a request held for %s was answered 200 after %s", wait, time.Since(start).Round(time.Second))
			}
		})
		wg.Go(func() { // a WebSocket with an echo every 30 s
			conn, err := env.DialWS(r.Context(), host, sandbox.WSEchoPath, sandbox.Bearer(token))
			if err != nil {
				r.Errorf("opening the active WebSocket: %v", err)
				return
			}
			defer conn.Close(websocket.StatusNormalClosure, "")
			if _, _, err := conn.Read(r.Context()); err != nil {
				r.Errorf("reading the upgrade report: %v", err)
				return
			}
			echoes := 0
			for time.Since(start) < soak {
				select {
				case <-r.Context().Done():
					return
				case <-time.After(30 * time.Second):
				}
				if err := echo(r, conn, fmt.Sprintf("ping-%d", echoes)); err != nil {
					r.Errorf("active WebSocket: no echo after %s (%d echoes): %v", time.Since(start).Round(time.Second), echoes, err)
					return
				}
				echoes++
			}
			r.Logf("limit reached: an active WebSocket stayed open for %s (%d echoes, one every 30 s)", time.Since(start).Round(time.Second), echoes)
		})
		wg.Go(func() { // a WebSocket that carries no traffic
			conn, err := env.DialWS(r.Context(), host, sandbox.WSEchoPath, sandbox.Bearer(token))
			if err != nil {
				r.Errorf("opening the idle WebSocket: %v", err)
				return
			}
			defer conn.Close(websocket.StatusNormalClosure, "")
			ctx, cancel := context.WithDeadline(r.Context(), start.Add(soak))
			defer cancel()
			if _, _, err := conn.Read(ctx); err != nil { // the upgrade report
				r.Errorf("reading the upgrade report: %v", err)
				return
			}
			if _, _, err := conn.Read(ctx); err != nil && ctx.Err() == nil {
				r.Logf("limit reached: an idle WebSocket was closed by the gateway after %s: %v", time.Since(start).Round(time.Second), err)
				return
			}
			r.Logf("limit reached: an idle WebSocket stayed open for %s", time.Since(start).Round(time.Second))
		})
		wg.Wait()
	})
}

// echo sends msg on conn and reads the same message back within 10 s.
func echo(r *sandbox.Recorder, conn *websocket.Conn, msg string) error {
	ctx, cancel := context.WithDeadline(r.Context(), time.Now().Add(10*time.Second))
	defer cancel()
	if err := conn.Write(ctx, websocket.MessageText, []byte(msg)); err != nil {
		return fmt.Errorf("write: %w", err)
	}
	_, data, err := conn.Read(ctx)
	if err != nil {
		return fmt.Errorf("read: %w", err)
	}
	if string(data) != msg {
		return errors.New("echo differs from the message")
	}
	return nil
}
