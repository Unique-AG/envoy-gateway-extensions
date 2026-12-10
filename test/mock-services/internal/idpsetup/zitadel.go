package idpsetup

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"time"
)

// errNotFound and errExists are the answers 404 and 409 of the Zitadel API.
var (
	errNotFound = errors.New("not found")
	errExists   = errors.New("already exists")
)

// zitadel calls the Zitadel API in-cluster: the Host header picks the instance, the token is the first machine user's.
type zitadel struct {
	base, host, token string
	client            *http.Client
}

// call sends body as JSON with method to path and decodes the answer into out (when not nil). A 404 returns
// errNotFound, a 409 errExists, any other status outside 2xx an error with the answer. The v2 services answer the
// Connect protocol on their RPC paths, the older ones REST; both take JSON.
func (z *zitadel) call(ctx context.Context, method, path string, body, out any, header http.Header) error {
	var payload io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return fmt.Errorf("encode %s: %w", path, err)
		}
		payload = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, z.base+path, payload)
	if err != nil {
		return fmt.Errorf("request %s: %w", path, err)
	}
	req.Host = z.host
	req.Header.Set("Authorization", "Bearer "+z.token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Connect-Protocol-Version", "1")
	for k, v := range header {
		req.Header[k] = v
	}
	resp, err := z.client.Do(req)
	if err != nil {
		return fmt.Errorf("%s %s: %w", method, path, err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return fmt.Errorf("read the answer of %s: %w", path, err)
	}
	switch {
	case resp.StatusCode == http.StatusNotFound:
		return fmt.Errorf("%s: %w", path, errNotFound)
	case resp.StatusCode == http.StatusConflict:
		return fmt.Errorf("%s: %w", path, errExists)
	case resp.StatusCode/100 != 2:
		return fmt.Errorf("%s %s: %d %s", method, path, resp.StatusCode, bytes.TrimSpace(raw))
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("decode the answer of %s: %w", path, err)
	}
	return nil
}

// rpc is a POST to a v2 service method.
func (z *zitadel) rpc(ctx context.Context, method string, body, out any) error {
	return z.call(ctx, http.MethodPost, "/"+method, body, out, nil)
}

// create runs a create call and reports whether it created the object; an existing one is no error.
func create(err error) (bool, error) {
	if errors.Is(err, errExists) {
		return false, nil
	}
	return err == nil, err
}

// waitReady retries a cheap authenticated call until Zitadel answers it, so a run started while the instance still
// starts up does not fail on its first request.
func (z *zitadel) waitReady(ctx context.Context, timeout, interval time.Duration) error {
	deadline := time.Now().Add(timeout)
	for {
		err := z.rpc(ctx, "zitadel.org.v2.OrganizationService/ListOrganizations", map[string]any{}, nil)
		if err == nil {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("zitadel did not answer within %s: %w", timeout, err)
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("wait for zitadel: %w", ctx.Err())
		case <-time.After(interval):
		}
	}
}

// sameSet reports whether a and b hold the same strings, in any order.
func sameSet(a, b []string) bool {
	x, y := slices.Clone(a), slices.Clone(b)
	slices.Sort(x)
	slices.Sort(y)
	return slices.Equal(x, y)
}
