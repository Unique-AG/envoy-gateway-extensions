// Package routemode tests the auth mode a route chooses with an annotation of its own (T-50 to T-52): the mode follows
// the annotation while the route lives, a value outside the known modes is refused, and so is a mode the route's
// namespace is not granted. Each test creates its own HTTPRoute on the wildcard listener and deletes it at the end.
package routemode

import (
	"net/http"
	"testing"

	"k8s.io/client-go/dynamic"

	"github.com/Unique-AG/envoy-gateway-extensions/test/e2e/internal/sandbox"
)

// identityHeaders are the headers a client must not set on its own: the gateway's identity headers and x-service-id.
var identityHeaders = append([]string{"x-service-id"}, sandbox.IdentityHeaders...)

// fixture is a route of one test and the requests the tests send it.
type fixture struct {
	env    *sandbox.Env
	r      *sandbox.Recorder
	client dynamic.Interface
	key    string
	route  sandbox.TestRoute
	token  string
}

// newFixture creates the route of a test, or skips the test when the gateway reads no mode annotation.
func newFixture(r *sandbox.Recorder, env *sandbox.Env, route sandbox.TestRoute) *fixture {
	r.Helper()
	modes := env.Cfg.RouteModes
	if modes.Annotation == "" {
		r.Skipf("GATEWAY_ROUTE_MODE_ANNOTATION is not set: the gateway reads no auth mode from a route's annotation")
	}
	if modes.Parent == "" {
		r.Skipf("GATEWAY_ROUTE_PARENT is not set: the Gateway the test's route attaches to is unknown")
	}
	route.Parent = modes.Parent
	f := &fixture{env: env, r: r, client: env.Dynamic(r), key: modes.Annotation, route: route, token: env.ValidToken(r)}
	sandbox.CreateRoute(r, f.client, route)
	return f
}

// annotate sets the mode annotation of the route, or removes it when value is nil.
func (f *fixture) annotate(value *string) {
	f.r.Helper()
	sandbox.AnnotateRoute(f.r, f.client, f.route.Namespace, f.route.Name, f.key, value)
}

// send sends a GET with header to the route.
func (f *fixture) send(header http.Header) sandbox.Response {
	f.r.Helper()
	return f.env.MustDo(f.r, sandbox.Request{Host: f.route.Host, Path: "/echo/" + f.route.Name, Header: header.Clone()})
}

// await waits until the route answers a request with header with want, which shows that the gateway applies the
// route's current annotation.
func (f *fixture) await(what string, header http.Header, want int) {
	f.r.Helper()
	var last sandbox.Response
	if !sandbox.Eventually(f.r, f.env.Cfg.ReadyTimeout, func() bool {
		last = f.send(header)
		return last.Status == want
	}) {
		f.r.Fatalf("%s: the route still answered %d %s, want %d", what, last.Status, sandbox.Snippet(last.Body), want)
	}
}

// refused checks that a request with header is refused with 403 before the backend, whatever its credentials.
func (f *fixture) refused(what string, header http.Header) {
	f.r.Helper()
	resp := f.send(header)
	sandbox.ExpectRejected(f.r, what, resp, "")
	if resp.Status != http.StatusForbidden {
		f.r.Errorf("%s: status %d, want 403", what, resp.Status)
	}
}

// preflight checks that the gateway answers a CORS preflight of an allowed origin itself, before any credential check.
func (f *fixture) preflight(mode string) {
	f.r.Helper()
	allowed := "https://" + f.env.Cfg.Hosts.Web
	resp := f.env.MustDo(f.r, sandbox.Request{
		Method: http.MethodOptions, Host: f.route.Host, Path: "/echo/" + f.route.Name,
		Header: http.Header{"Origin": {allowed}, "Access-Control-Request-Method": {http.MethodPost}, "Access-Control-Request-Headers": {"authorization"}},
	})
	_, fromBackend := resp.Echo()
	if resp.Status >= 300 || fromBackend || resp.Header.Get("Access-Control-Allow-Origin") != allowed {
		f.r.Errorf("%s: preflight answered %d, Access-Control-Allow-Origin %q, from the backend %t; want 2xx with %q from the gateway",
			mode, resp.Status, resp.Header.Get("Access-Control-Allow-Origin"), fromBackend, allowed)
	}
}

func ptr(s string) *string { return &s }

// T-50: a route's mode follows its annotation while the route lives: none (JWT), public, api-key, blocked and back to
// none. A public route answers without credentials and its backend gets no client copy of an identity header; every
// mode lets the browser's preflight through.
func TestT50ModeFollowsTheAnnotation(t *testing.T) {
	env := sandbox.Get(t)
	env.Run(t, "T-50", func(r *sandbox.Recorder) {
		f := newFixture(r, env, sandbox.TestRoute{
			Namespace: sandbox.GrantedNamespace, Name: "e2e-t50", Host: sandbox.WildcardHost(env.Cfg.Domain, "e2e-t50"),
			Backend: sandbox.EchoApp, BackendPort: sandbox.EchoServicePort,
		})
		bearer := sandbox.Bearer(f.token)
		apiKey := sandbox.APIKeyHeader(sandbox.APIKeyValid)

		f.await("without an annotation, a request without credentials", nil, http.StatusUnauthorized)
		resp := f.send(bearer)
		if echo, ok := resp.Echo(); resp.Status != http.StatusOK || !ok || echo.Header("x-user-id") != sandbox.UserID {
			r.Errorf("without an annotation, a valid token: status %d %s, want 200 with x-user-id %s", resp.Status, sandbox.Snippet(resp.Body), sandbox.UserID)
		}
		f.preflight(sandbox.RouteModeJWT)

		f.annotate(ptr(sandbox.RouteModePublic))
		f.await("public, a request without credentials", nil, http.StatusOK)
		sandbox.ExpectSpoofedHeadersDropped(r, "public", f.send(sandbox.SpoofHeaders(nil, identityHeaders...)), false, identityHeaders...)
		resp = f.send(bearer)
		if echo, ok := resp.Echo(); resp.Status != http.StatusOK || !ok || echo.Has("x-user-id") {
			r.Errorf("public, a valid token: status %d, x-user-id %q; want 200 without an identity", resp.Status, echo.Header("x-user-id"))
		}
		f.preflight(sandbox.RouteModePublic)

		// Each wait sends a request the previous mode answers differently, or it would pass before the change arrived.
		f.annotate(ptr(sandbox.RouteModeAPIKey))
		f.await("api-key, a request without credentials", nil, http.StatusUnauthorized)
		if resp := f.send(apiKey); resp.Status != http.StatusOK {
			r.Errorf("api-key, a valid API key: status %d %s, want 200", resp.Status, sandbox.Snippet(resp.Body))
		}
		f.preflight(sandbox.RouteModeAPIKey)

		f.annotate(ptr(sandbox.RouteModeBlocked))
		f.await("blocked, a valid API key", apiKey, http.StatusForbidden)
		f.refused("blocked, a valid token", bearer)
		f.refused("blocked, a request without credentials", nil)
		f.preflight(sandbox.RouteModeBlocked)

		f.annotate(nil)
		f.await("the annotation removed, a valid token", bearer, http.StatusOK)
		sandbox.ExpectRejected(r, "the annotation removed, a request without credentials", f.send(nil), "")
	})
}

// T-51: a value outside the known modes (another case, an old name, a typo, empty) is refused with 403 for every
// request, never treated as another mode.
func TestT51UnknownModeRefused(t *testing.T) {
	env := sandbox.Get(t)
	env.Run(t, "T-51", func(r *sandbox.Recorder) {
		f := newFixture(r, env, sandbox.TestRoute{
			Namespace: sandbox.GrantedNamespace, Name: "e2e-t51", Host: sandbox.WildcardHost(env.Cfg.Domain, "e2e-t51"),
			Backend: sandbox.EchoApp, BackendPort: sandbox.EchoServicePort,
			Annotations: map[string]string{env.Cfg.RouteModes.Annotation: sandbox.RouteModePublic},
		})
		for _, value := range []string{"Public", "none", "pubilc", "api_key", ""} {
			// Back to public first, so the refusal below shows this value and not the one before.
			f.annotate(ptr(sandbox.RouteModePublic))
			f.await("public, a request without credentials", nil, http.StatusOK)
			f.annotate(ptr(value))
			f.await("'"+value+"', a request without credentials", nil, http.StatusForbidden)
			f.refused("'"+value+"', a valid token", sandbox.Bearer(f.token))
			f.refused("'"+value+"', a valid API key", sandbox.APIKeyHeader(sandbox.APIKeyValid))
		}
	})
}

// T-52: a mode besides JWT is refused with 403 on a route whose namespace is not granted it, while JWT still works
// there.
func TestT52ModeNotGrantedRefused(t *testing.T) {
	env := sandbox.Get(t)
	env.Run(t, "T-52", func(r *sandbox.Recorder) {
		// The namespace has no backend of the sandbox, so the route redirects: a 301 shows the request passed.
		f := newFixture(r, env, sandbox.TestRoute{
			Namespace: sandbox.UngrantedNamespace, Name: "e2e-t52", Host: sandbox.WildcardHost(env.Cfg.Domain, "e2e-t52"),
			RedirectHost: env.Cfg.Hosts.Docs,
		})
		bearer := sandbox.Bearer(f.token)
		for _, mode := range []string{sandbox.RouteModePublic, sandbox.RouteModeAPIKey, sandbox.RouteModeBlocked} {
			f.annotate(nil)
			f.await("without an annotation, a valid token", bearer, http.StatusMovedPermanently)
			sandbox.ExpectRejected(r, "without an annotation, a request without credentials", f.send(nil), "")
			f.annotate(ptr(mode))
			f.await(mode+" not granted, a valid token", bearer, http.StatusForbidden)
			f.refused(mode+" not granted, a request without credentials", nil)
			f.refused(mode+" not granted, a valid API key", sandbox.APIKeyHeader(sandbox.APIKeyValid))
		}
		f.annotate(ptr(sandbox.RouteModeJWT))
		f.await("jwt, which needs no grant, a valid token", bearer, http.StatusMovedPermanently)
	})
}
