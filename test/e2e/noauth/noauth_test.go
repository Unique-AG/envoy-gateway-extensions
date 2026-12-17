// Package noauth tests routes without authentication: scoped routes, web
// apps, CORS, block lists, redirects and opt-out routes (T-14, T-20 to T-22, T-44), and the
// Strict-Transport-Security header on every answer (T-56).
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

// corsRequestHeaders are the headers the browser apps send cross-origin: identity, chunked upload, tracing and MCP.
var corsRequestHeaders = []string{
	"authorization", "content-type", "x-app-id", "x-company-id", "x-user-id",
	"x-chunk-index", "x-chunk-sha256", "traceparent", "mcp-session-id",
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
					"Access-Control-Request-Headers": {strings.Join(corsRequestHeaders, ",")},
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
		// A wildcard covers every requested header but Authorization, which must be named.
		if got := resp.Header.Get("Access-Control-Allow-Headers"); !allowsHeaders(got, corsRequestHeaders...) {
			r.Errorf("allowed origin: Access-Control-Allow-Headers %q, want each of %v named or covered by *", got, corsRequestHeaders)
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

// T-22: an Upgrade request to a web app is never upgraded: the gateway refuses it with 4xx, or removes the header and
// the web app answers. The known finding is the Upgrade reaching the web app over HTTP/1.1: a 101, the header at the
// app, or no answer within 20 s; any other error is a plain failure.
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
		default:
			r.Logf("%s%s: upgrade answered %d", web, sandbox.WebWSPath, status)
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
		echo, fromApp := resp.Echo()
		switch {
		case !fromApp && resp.Status >= 400 && resp.Status < 500:
			r.Logf("%s%s with an Upgrade header: refused by the gateway with %d", web, sandbox.WebEchoPath, resp.Status)
		case resp.Status != http.StatusOK || !fromApp:
			r.Fatalf("%s%s: want 200 from the web app or a 4xx refusal by the gateway, got %d %s",
				web, sandbox.WebEchoPath, resp.Status, sandbox.Snippet(resp.Body))
		case echo.Has("upgrade"):
			r.Findingf("the web app received Upgrade %q", echo.Values("upgrade"))
		}
	})
}

// allowsHeaders reports whether an Access-Control-Allow-Headers value lets a browser send names without credentials:
// each is named, or covered by *, which never covers authorization.
func allowsHeaders(list string, names ...string) bool {
	have := map[string]bool{}
	for _, item := range strings.Split(list, ",") {
		have[strings.ToLower(strings.TrimSpace(item))] = true
	}
	for _, name := range names {
		if !have[name] && (name == "authorization" || !have["*"]) {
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

// T-44: a route opted out of authentication (an MCP host, SCIM, a webhook path, the root .well-known) answers without
// credentials, with a bad one and with a valid one, while everything else stays protected: a sibling route on the MCP
// host, the JWT route, the blocked path, and the same prefixes on the other host.
func TestT44OptOutRoutes(t *testing.T) {
	env := sandbox.Get(t)
	env.Run(t, "T-44", func(r *sandbox.Recorder) {
		hosts := env.Cfg.Hosts
		token := env.ValidToken(r)
		const body = `{"event":"t44"}`
		for _, route := range sandbox.OptOutRoutes {
			host := route.Host(hosts)
			for _, auth := range []struct {
				name   string
				header http.Header
			}{{"no credentials", nil}, {"a malformed token", sandbox.Bearer("not-a-jwt")}, {"a valid token", sandbox.Bearer(token)}} {
				resp := env.MustDo(r, sandbox.Request{
					Method: http.MethodPost, Host: host, Path: route.Path + "/probe",
					Header: auth.header.Clone(), Body: strings.NewReader(body),
				})
				echo, ok := resp.Echo()
				switch {
				case resp.Status != http.StatusOK || !ok:
					r.Errorf("%s with %s: status %d %s, want the backend's 200", route.Name, auth.name, resp.Status, sandbox.Snippet(resp.Body))
				case echo.Path != route.AtApp || echo.Body != body:
					r.Errorf("%s with %s: the backend got %s with body %q, want %s with %q", route.Name, auth.name, echo.Path, echo.Body, route.AtApp, body)
				case auth.header == nil && echo.Has("x-user-id"):
					r.Errorf("%s: the backend got an x-user-id (%q) for a request without credentials", route.Name, echo.Header("x-user-id"))
				}
			}
		}

		// Everything else stays protected.
		anonymous := func(what, host, path string) {
			r.Helper()
			resp := env.MustDo(r, sandbox.Request{Host: host, Path: path})
			sandbox.ExpectRejected(r, what, resp, "", http.StatusUnauthorized)
		}
		anonymous("the protected route on the MCP host", hosts.MCP, sandbox.MCPAdminPath+"/probe")
		anonymous("the JWT route", hosts.Services, sandbox.EchoPath+"/t44")
		anonymous("the JWT route of the stream app", hosts.Services, sandbox.StreamSSEPath)
		resp := env.MustDo(r, sandbox.Request{Host: hosts.MCP, Path: sandbox.MCPAdminPath + "/probe", Header: sandbox.Bearer(token)})
		if echo, ok := resp.Echo(); resp.Status != http.StatusOK || !ok || echo.Header("x-user-id") != sandbox.UserID {
			r.Errorf("the protected route on the MCP host with a valid token: status %d %s, want 200 with x-user-id %s", resp.Status, sandbox.Snippet(resp.Body), sandbox.UserID)
		}
		for _, auth := range []http.Header{nil, sandbox.Bearer(token)} {
			resp := env.MustDo(r, sandbox.Request{Host: hosts.Services, Path: sandbox.BlockedPath, Header: auth})
			if resp.Status != http.StatusForbidden || strings.Contains(string(resp.Body), sandbox.BackendMetricsMarker) {
				r.Errorf("the blocked path: status %d, want 403 without the backend's metrics", resp.Status)
			}
		}
		// An opt-out belongs to its route: the prefixes are not routed on the other host.
		for _, other := range []struct{ name, host, path string }{
			{"the MCP prefix on the services host", hosts.Services, sandbox.MCPPath + "/probe"},
			{"the SCIM prefix on the MCP host", hosts.MCP, sandbox.SCIMPath + "/probe"},
			{"the webhook prefix on the web host", hosts.Web, sandbox.WebhookPath + "/probe"},
		} {
			resp := env.MustDo(r, sandbox.Request{Host: other.host, Path: other.path})
			if sandbox.ReachedBackend(resp) {
				r.Errorf("%s reached the backend: %d %s", other.name, resp.Status, sandbox.Snippet(resp.Body))
			}
		}
	})
}

// T-56: every answer carries Strict-Transport-Security, the gateway's own refusals, its answer for an unknown path and
// its preflight answers included, so a browser never falls back to plain HTTP after the first visit.
func TestT56HSTSOnEveryAnswer(t *testing.T) {
	env := sandbox.Get(t)
	env.Run(t, "T-56", func(r *sandbox.Recorder) {
		host := env.Cfg.Hosts.Services
		cases := []struct {
			name string
			req  sandbox.Request
		}{
			{"backend answer", sandbox.Request{Host: host, Path: sandbox.EchoPath + "/t56", Header: sandbox.Bearer(env.ValidToken(r))}},
			{"refused without a token", sandbox.Request{Host: host, Path: sandbox.EchoPath + "/t56"}},
			{"blocked path", sandbox.Request{Host: host, Path: sandbox.BlockedPath}},
			{"path no route serves", sandbox.Request{Host: host, Path: "/t56-no-such-route"}},
			{"preflight", sandbox.Request{
				Method: http.MethodOptions, Host: host, Path: sandbox.EchoPath + "/t56",
				Header: http.Header{"Origin": {"https://" + env.Cfg.Hosts.Web}, "Access-Control-Request-Method": {http.MethodPost}},
			}},
		}
		for _, c := range cases {
			resp := env.MustDo(r, c.req)
			got := resp.Header.Get("Strict-Transport-Security")
			r.Logf("%s: %d, Strict-Transport-Security %q", c.name, resp.Status, got)
			if !strings.HasPrefix(got, "max-age=") || strings.HasPrefix(got, "max-age=0") {
				r.Errorf("%s: Strict-Transport-Security %q, want a max-age above 0", c.name, got)
			}
		}
	})
}
