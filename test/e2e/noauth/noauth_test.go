// Package noauth tests routes without authentication: scoped routes, web
// apps, CORS, block lists and redirects (T-14, T-20 to T-22).
package noauth

import (
	"bufio"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptrace"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Unique-AG/envoy-gateway-extensions/test/e2e/internal/sandbox"
)

// T-14: status, response headers and bodies pass unchanged on routes without auth; a method-restricted route refuses
// other methods but answers the CORS preflight.
func TestT14RoutesWithoutAuth(t *testing.T) {
	env := sandbox.Get(t)
	env.Run(t, "T-14", func(r *sandbox.Recorder) {
		const body = `{"upload":"t14","unicode":"äöü ✓"}`
		routes := []struct {
			name, host, path, atApp string
		}{
			{"scoped route", env.Cfg.Hosts.Services, sandbox.ScopedEchoPath, sandbox.ScopedEchoAtApp},
			{"frontend route", env.Cfg.Hosts.Web, sandbox.WebEchoPath + "/t14", ""},
		}
		for _, route := range routes {
			resp := env.MustDo(r, sandbox.Request{
				Method: http.MethodPost, Host: route.host,
				Path:   route.path + "?status=201&set-header=X-Sandbox-Reply:t14-value",
				Header: http.Header{"Content-Type": {"application/json"}},
				Body:   strings.NewReader(body),
			})
			if resp.Status != http.StatusCreated {
				r.Errorf("%s: status %d, want the backend's 201", route.name, resp.Status)
			}
			if got := resp.Header.Get("X-Sandbox-Reply"); got != "t14-value" {
				r.Errorf("%s: response header X-Sandbox-Reply %q, want t14-value", route.name, got)
			}
			echo, ok := resp.Echo()
			if !ok {
				r.Errorf("%s: body is not the backend's echo: %s", route.name, sandbox.Snippet(resp.Body))
				continue
			}
			if echo.Method != http.MethodPost || echo.Body != body {
				r.Errorf("%s: backend got %s with body %q, want POST with %q", route.name, echo.Method, echo.Body, body)
			}
			if route.atApp != "" && echo.Path != route.atApp {
				r.Errorf("%s: backend path %q, want %q", route.name, echo.Path, route.atApp)
			}
		}

		// The scoped echo path allows GET and POST only; other methods stop at the gateway.
		for _, method := range []string{http.MethodDelete, http.MethodPut} {
			resp := env.MustDo(r, sandbox.Request{Method: method, Host: env.Cfg.Hosts.Services, Path: sandbox.ScopedEchoPath})
			if _, ok := resp.Echo(); ok || resp.Status < 400 {
				r.Errorf("scoped route: %s answered %d %s, want a gateway refusal of the method", method, resp.Status, sandbox.Snippet(resp.Body))
			}
		}
		// Logged, not asserted: a GET match covers HEAD on some gateways only, so routes list HEAD where they need it.
		head := env.MustDo(r, sandbox.Request{Method: http.MethodHead, Host: env.Cfg.Hosts.Services, Path: sandbox.ScopedEchoPath})
		r.Logf("scoped route: HEAD answered %d", head.Status)
		// A method restriction must still let the browser's preflight through to the CORS answer.
		allowed := "https://" + env.Cfg.Hosts.Web
		resp := env.MustDo(r, sandbox.Request{
			Method: http.MethodOptions, Host: env.Cfg.Hosts.Services, Path: sandbox.ScopedEchoPath,
			Header: http.Header{"Origin": {allowed}, "Access-Control-Request-Method": {http.MethodPost}},
		})
		_, fromBackend := resp.Echo()
		if resp.Status >= 300 || fromBackend || resp.Header.Get("Access-Control-Allow-Origin") != allowed {
			r.Errorf("scoped route: preflight answered %d, Access-Control-Allow-Origin %q, from the backend %t; want 2xx with %q from the gateway",
				resp.Status, resp.Header.Get("Access-Control-Allow-Origin"), fromBackend, allowed)
		}
	})
}

// T-20: CORS preflights answer allowed origins only.
func TestT20CORSPreflight(t *testing.T) {
	env := sandbox.Get(t)
	env.Run(t, "T-20", func(r *sandbox.Recorder) {
		preflight := func(origin string) sandbox.Response {
			return env.MustDo(r, sandbox.Request{
				Method: http.MethodOptions, Host: env.Cfg.Hosts.Services, Path: sandbox.EchoPath + "/t20",
				Header: http.Header{
					"Origin":                         {origin},
					"Access-Control-Request-Method":  {http.MethodPost},
					"Access-Control-Request-Headers": {"authorization,content-type"},
				},
			})
		}
		allowed := "https://" + env.Cfg.Hosts.Web
		resp := preflight(allowed)
		if resp.Status >= 300 {
			r.Errorf("allowed origin: preflight status %d, want 2xx", resp.Status)
		}
		if got := resp.Header.Get("Access-Control-Allow-Origin"); got != allowed {
			r.Errorf("allowed origin: Access-Control-Allow-Origin %q, want %q", got, allowed)
		}
		if got := strings.ToUpper(resp.Header.Get("Access-Control-Allow-Methods")); !strings.Contains(got, http.MethodPost) {
			r.Errorf("allowed origin: Access-Control-Allow-Methods %q does not allow POST", got)
		}
		if _, fromBackend := resp.Echo(); fromBackend {
			r.Errorf("allowed origin: the preflight reached the backend")
		}
		// Credentials stay off: with them, every allowed origin could call the APIs with the user's cookies.
		if got := resp.Header.Get("Access-Control-Allow-Credentials"); strings.EqualFold(strings.TrimSpace(got), "true") {
			r.Errorf("allowed origin: Access-Control-Allow-Credentials %q, want absent or not true", got)
		}
		// Named, not *: a wildcard does not cover Authorization.
		if got := resp.Header.Get("Access-Control-Allow-Headers"); !listsAll(got, "authorization", "content-type") {
			r.Errorf("allowed origin: Access-Control-Allow-Headers %q, want the requested authorization and content-type", got)
		}

		resp = preflight("https://evil.example")
		if got := resp.Header.Get("Access-Control-Allow-Origin"); got == "*" || got == "https://evil.example" {
			r.Errorf("other origin: Access-Control-Allow-Origin %q, want none", got)
		}
		if got := resp.Header.Get("Access-Control-Allow-Credentials"); got == "true" && resp.Header.Get("Access-Control-Allow-Origin") != "" {
			r.Errorf("other origin: credentials allowed for %q", resp.Header.Get("Access-Control-Allow-Origin"))
		}
	})
}

// T-21: blocked paths answer 403 at the gateway; entry URLs redirect.
func TestT21BlockedPathsAndRedirects(t *testing.T) {
	env := sandbox.Get(t)
	env.Run(t, "T-21", func(r *sandbox.Recorder) {
		// With and without a valid token: a block list that only stops anonymous calls is not a block list.
		for _, auth := range []struct {
			name   string
			header http.Header
		}{{"no token", nil}, {"valid token", sandbox.Bearer(env.ValidToken(r))}} {
			for _, sub := range []string{"", "/", "/x"} {
				resp := env.MustDo(r, sandbox.Request{Host: env.Cfg.Hosts.Services, Path: sandbox.BlockedPath + sub, Header: auth.header})
				if resp.Status != http.StatusForbidden || strings.Contains(string(resp.Body), sandbox.BackendMetricsMarker) {
					r.Errorf("%s%s (%s): status %d, want 403 without the backend's metrics", sandbox.BlockedPath, sub, auth.name, resp.Status)
				}
			}
		}

		resp := env.MustDo(r, sandbox.Request{Host: env.Cfg.Hosts.Web, Path: "/"})
		loc := resp.Header.Get("Location")
		if resp.Status != http.StatusFound || !strings.Contains(loc, env.Cfg.Hosts.Web) || !strings.Contains(loc, "/"+sandbox.WebApp) {
			r.Errorf("web root: %d Location %q, want 302 to https://%s/%s", resp.Status, loc, env.Cfg.Hosts.Web, sandbox.WebApp)
		}

		resp = env.MustDo(r, sandbox.Request{Host: env.Cfg.Hosts.Docs, Path: "/"})
		loc = resp.Header.Get("Location")
		if resp.Status != http.StatusMovedPermanently || !strings.HasPrefix(loc, "https://") {
			r.Errorf("docs: %d Location %q, want 301 to an https URL", resp.Status, loc)
		}
	})
}

// T-22: an Upgrade request to a web app is never upgraded. The known finding is the Upgrade reaching the web app
// over HTTP/1.1: a 101, the header at the app, or no answer within 20 s; any other error is a plain failure.
func TestT22UpgradeRemovedOnFrontends(t *testing.T) {
	env := sandbox.Get(t)
	env.Run(t, "T-22", func(r *sandbox.Recorder) {
		web := env.Cfg.Hosts.Web
		status, err := rawUpgrade(r.Context(), env, web, sandbox.WebWSPath)
		switch {
		case errors.Is(err, errNoAnswer) && isTimeout(err):
			r.Findingf("%s%s: no answer to the Upgrade request within 20 s, it reached the web app", web, sandbox.WebWSPath)
		case err != nil:
			r.Fatalf("upgrade request: %v", err)
		case status == http.StatusSwitchingProtocols:
			r.Findingf("%s%s: answered 101, the Upgrade header reached the web app", web, sandbox.WebWSPath)
		}
		// Only a timeout after the request went out is the finding; a connect or TLS timeout is a plain failure.
		var sent atomic.Bool
		trace := &httptrace.ClientTrace{WroteRequest: func(info httptrace.WroteRequestInfo) { sent.Store(info.Err == nil) }}
		resp, err := env.Do(httptrace.WithClientTrace(r.Context(), trace), sandbox.Request{
			Host: web, Path: sandbox.WebEchoPath + "/t22", Timeout: 20 * time.Second,
			Header: http.Header{"Upgrade": {"websocket"}, "Connection": {"Upgrade"}},
		})
		if isTimeout(err) && sent.Load() {
			r.Findingf("%s%s with an Upgrade header: no answer within 20 s, it reached the web app", web, sandbox.WebEchoPath)
			return
		}
		if err != nil {
			r.Fatalf("%s%s: %v", web, sandbox.WebEchoPath, err)
		}
		echo, ok := resp.Echo()
		if resp.Status != http.StatusOK || !ok {
			r.Fatalf("%s%s: want 200 from the web app, got %d %s", web, sandbox.WebEchoPath, resp.Status, sandbox.Snippet(resp.Body))
		}
		if echo.Has("upgrade") {
			r.Findingf("the web app received Upgrade %q", echo.Values("upgrade"))
		}
	})
}

// listsAll reports whether the comma-separated list names every one of names, case-insensitively.
func listsAll(list string, names ...string) bool {
	have := map[string]bool{}
	for _, item := range strings.Split(list, ",") {
		have[strings.ToLower(strings.TrimSpace(item))] = true
	}
	for _, name := range names {
		if !have[name] {
			return false
		}
	}
	return true
}

// errNoAnswer marks a raw upgrade that was sent but got no response.
var errNoAnswer = errors.New("no response to the upgrade request")

func isTimeout(err error) bool {
	var ne net.Error
	return errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &ne) && ne.Timeout())
}

// rawUpgrade sends a WebSocket upgrade by hand so a 101 is visible as such.
func rawUpgrade(ctx context.Context, env *sandbox.Env, host, path string) (int, error) {
	addr := env.Path.Addr
	if addr == "" {
		addr = net.JoinHostPort(host, strconv.Itoa(env.Cfg.Port))
	}
	dialer := &tls.Dialer{Config: &tls.Config{ServerName: host, RootCAs: env.Roots, NextProtos: []string{"http/1.1"}}}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	conn, err := dialer.DialContext(ctx, "tcp", addr)
	if err != nil {
		return 0, err
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(20 * time.Second))
	req, err := http.NewRequest(http.MethodGet, env.Cfg.URL(host, path), http.NoBody)
	if err != nil {
		return 0, err
	}
	req.Header.Set("Upgrade", "websocket")
	req.Header.Set("Connection", "Upgrade")
	req.Header.Set("Sec-WebSocket-Version", "13")
	req.Header.Set("Sec-WebSocket-Key", "dGhlIHNhbXBsZSBub25jZQ==")
	if err := req.Write(conn); err != nil {
		return 0, err
	}
	resp, err := http.ReadResponse(bufio.NewReader(conn), req)
	if err != nil {
		return 0, fmt.Errorf("%w: %w", errNoAnswer, err)
	}
	resp.Body.Close()
	return resp.StatusCode, nil
}
