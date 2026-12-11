package sandbox

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"time"
)

// WaitReady polls url until it answers 200 or timeout passes. Gateways answer
// 503 for a few seconds after they report Programmed; this absorbs that.
func WaitReady(ctx context.Context, client *http.Client, url string, timeout, interval time.Duration) error {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var last string
	for attempt := 1; ; attempt++ {
		ans := probeOnce(ctx, client, url)
		if ans == "" {
			return nil
		}
		// A probe cut short by the overall deadline only reports the deadline; keep the last real answer.
		if ctx.Err() == nil || last == "" {
			last = ans
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("%s not ready after %s and %d attempts: last answer %s", url, timeout, attempt, last)
		case <-time.After(interval):
		}
	}
}

func probeOnce(ctx context.Context, client *http.Client, url string) string {
	reqCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, url, http.NoBody)
	if err != nil {
		return err.Error()
	}
	resp, err := client.Do(req)
	if err != nil {
		return err.Error()
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode == http.StatusOK {
		return ""
	}
	return resp.Status
}
