// Package limits tests body and header size limits (T-18, T-19).
package limits

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Unique-AG/envoy-gateway-extensions/testsuite/internal/sandbox"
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
