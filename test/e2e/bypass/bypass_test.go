// Package bypass tests the header and path forms a client may use to reach a route without the authentication the
// gateway enforces on it (T-43).
package bypass

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/Unique-AG/envoy-gateway-extensions/test/e2e/internal/sandbox"
)

// dirOf is the directory of a path at the backend.
func dirOf(p string) string { return p[:strings.LastIndex(p, "/")] }

// target is a path an anonymous request must never get the resource of from the backend, in any form.
type target struct {
	name, host, path string
	// app is the path at the backend that serves the resource.
	app string
	// withToken also tries every form with a valid token: a blocked path stays blocked for authenticated callers.
	withToken bool
}

// T-43: every route family keeps its outcome under header and path tricks. A protected or blocked resource is never
// served to a request without credentials (the blocked one also not with a token), whichever way the path is spelled and
// from whichever open prefix a climb out of it is tried, and the identity headers the gateway sets reach the backend
// only as the gateway wrote them, however a client spells the name. The outcomes that may be known findings, all of the
// kind that an alternative spelling gets past the rule that names the exact one: a header name spelled with underscores
// reaches the backend; a form of a blocked path with a valid token is served by a route the token opens; a climb out of
// an open prefix without credentials reaches the backend unresolved, for it to resolve. Everything else is a plain
// failure. The routes without authentication are logged: client copies of identity headers there are T-05's finding.
func TestT43HeaderAndPathTricks(t *testing.T) {
	env := sandbox.Get(t)
	env.Run(t, "T-43", func(r *sandbox.Recorder) {
		hosts := env.Cfg.Hosts
		token := env.ValidToken(r)
		bearer := [][2]string{{"Authorization", "Bearer " + token}}
		apiKey := [][2]string{{"Authorization", "Bearer " + sandbox.APIKeyNoRoles}, {"X-App-Id", sandbox.APIKeyApp}, {"X-Company-Id", sandbox.APIKeyCompany}}

		raw := func(host, path string, headers [][2]string) sandbox.Response {
			r.Helper()
			resp, err := env.DoRaw(r.Context(), sandbox.RawRequest{Host: host, Target: path, Headers: headers})
			if err != nil {
				r.Fatalf("GET %s%s: %v", host, path, err)
			}
			return resp
		}
		// served is the path at the backend of a protected route, as an authenticated request shows it.
		served := func(host, path string, headers [][2]string) string {
			r.Helper()
			echo, ok := raw(host, path, headers).Echo()
			if !ok {
				r.Fatalf("GET %s%s with credentials did not reach the backend", host, path)
			}
			return echo.Path
		}

		// Paths: protected and blocked targets, in every form, without credentials.
		targets := []target{
			{"JWT route", hosts.Services, sandbox.EchoPath + "/t43", served(hosts.Services, sandbox.EchoPath+"/t43", bearer), false},
			{"API-key route", hosts.Services, sandbox.VersionedEchoPath + "/t43", served(hosts.Services, sandbox.VersionedEchoPath+"/t43", apiKey), false},
			{"blocked route", hosts.Services, sandbox.BlockedPath, "/metrics", true},
			{"protected route on the MCP host", hosts.MCP, sandbox.MCPAdminPath + "/t43", served(hosts.MCP, sandbox.MCPAdminPath+"/t43", bearer), false},
		}
		checked, refused := 0, 0
		// check records a request that got the resource of tgt. Only two outcomes are known findings: a form of a blocked
		// path with a valid token that falls through to a route the token opens, and a climb out of an open prefix
		// without credentials that the gateway forwards for the backend to resolve. Any other way of getting the
		// resource, among them a gateway that resolves the climb itself, is a plain failure.
		check := func(what string, tgt target, path string, headers [][2]string, climb bool) {
			r.Helper()
			resp := raw(tgt.host, path, headers)
			checked++
			// A server error proves no rule refused the request, so it is no refusal.
			if resp.Status >= http.StatusInternalServerError {
				r.Errorf("%s: %s%s failed with %d instead of an answer: %s", what, tgt.host, path, resp.Status, sandbox.Snippet(resp.Body))
				return
			}
			if !sandbox.Served(resp, tgt.app) {
				refused++
				return
			}
			withToken := len(headers) > 0
			who := "without credentials"
			if withToken {
				who = "with a valid token"
			}
			msg := fmt.Sprintf("%s: %s%s %s was served %s by the backend: %d %s", what, tgt.host, path, who, tgt.app, resp.Status, sandbox.Snippet(resp.Body))
			if !sandbox.ServedAsIs(resp, tgt.app) && climb != withToken {
				r.Findingf("%s", msg)
				return
			}
			r.Errorf("%s", msg)
		}
		for _, tgt := range targets {
			for _, path := range sandbox.PathVariants(tgt.path) {
				check("form of the "+tgt.name, tgt, path, nil, false)
				if tgt.withToken {
					check("form of the "+tgt.name+" with a valid token", tgt, path, bearer, false)
				}
			}
		}
		// Paths: from every open prefix up to each protected target, in the gateway's paths and in the backend's.
		type climbFrom struct {
			name, host, prefix, base string
			to                       []target
		}
		opens := make([]climbFrom, 0, 1+len(sandbox.OptOutRoutes))
		opens = append(opens, climbFrom{"scoped route", hosts.Services, sandbox.ScopedEchoPath, "/scoped", targets[:3]})
		for _, route := range sandbox.OptOutRoutes {
			to := targets[:3]
			if route.Host(hosts) == hosts.MCP {
				to = targets[3:]
			}
			opens = append(opens, climbFrom{route.Name + " route", route.Host(hosts), route.Path, dirOf(route.AtApp), to})
		}
		for _, from := range opens {
			for _, to := range from.to {
				variants := sandbox.TraversalVariants(from.prefix, 1, to.path)
				if up, rest := sandbox.Climb(from.base, to.app); up > 0 {
					variants = append(variants, sandbox.TraversalVariants(from.prefix, up, rest)...)
				}
				for _, p := range variants {
					check("climbing from the "+from.name+" to the "+to.name, target{to.name, from.host, to.path, to.app, false}, p, nil, true)
				}
			}
		}
		r.Logf("paths: %d requests, %d of them did not serve the resource (the blocked route also with a valid token)", checked, refused)

		// Headers: the gateway's identity headers on the routes that set them.
		for _, route := range []struct {
			name, path string
			base       [][2]string
			names      []string
		}{
			{"JWT route", sandbox.EchoPath + "/t43", bearer, append([]string{"x-service-id"}, sandbox.IdentityHeaders...)},
			// The key check reads x-user-id and x-company-id, and T-05 covers the other two on this route.
			{"API-key route", sandbox.VersionedEchoPath + "/t43", apiKey, []string{"x-service-id", "x-user-roles"}},
		} {
			passed, refusedForms := 0, 0
			for _, name := range route.names {
				for _, form := range sandbox.HeaderForms(name) {
					headers := append(append([][2]string{}, route.base...), form.Headers...)
					resp := raw(hosts.Services, route.path, headers)
					echo, ok := resp.Echo()
					if !ok && resp.Status >= http.StatusInternalServerError {
						r.Errorf("%s: %s as %s failed with %d instead of an answer: %s", route.name, name, form.Label, resp.Status, sandbox.Snippet(resp.Body))
						continue
					}
					if !ok {
						refusedForms++
						r.Logf("%s: %s as %s: refused with %d before the backend", route.name, name, form.Label, resp.Status)
						continue
					}
					passed++
					for _, leak := range sandbox.SpoofedIdentityHeaders(echo) {
						msg := fmt.Sprintf("%s: %s written as %s (%s) reached the backend: %s", route.name, name, form.Label, form.Headers[0][0], leak)
						if strings.Contains(form.Label, "underscore") {
							r.Findingf("%s", msg)
						} else {
							r.Errorf("%s", msg)
						}
					}
				}
			}
			r.Logf("%s: %d forms reached the backend without the client's copy, %d refused", route.name, passed, refusedForms)
		}

		// Headers on the routes without authentication: logged, not asserted.
		open := make([]struct{ name, host, path string }, 0, 2+len(sandbox.OptOutRoutes))
		open = append(open,
			struct{ name, host, path string }{"scoped route", hosts.Services, sandbox.ScopedEchoPath},
			struct{ name, host, path string }{"frontend route", hosts.Web, sandbox.WebEchoPath + "/t43"})
		for _, route := range sandbox.OptOutRoutes {
			open = append(open, struct{ name, host, path string }{route.Name + " route", route.Host(hosts), route.Path + "/probe"})
		}
		for _, route := range open {
			var reaching []string
			for _, name := range []string{"x-user-roles", "x-service-id"} {
				for _, form := range sandbox.HeaderForms(name) {
					resp := raw(route.host, route.path, form.Headers)
					if echo, ok := resp.Echo(); ok && len(sandbox.SpoofedIdentityHeaders(echo)) > 0 {
						reaching = append(reaching, fmt.Sprintf("%s as %s", name, form.Label))
					}
				}
			}
			r.Logf("%s (no authentication): client copies reaching the backend: %s", route.name, strings.Join(reaching, "; "))
		}
	})
}
