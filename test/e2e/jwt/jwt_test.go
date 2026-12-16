// Package jwt tests the identity headers the gateway derives from a JWT on
// the default routes (T-01 to T-06, T-54).
package jwt

import (
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/Unique-AG/envoy-gateway-extensions/test/e2e/internal/sandbox"
)

// T-01: a valid token reaches the backend with the identity of its claims.
func TestT01JWTAccepted(t *testing.T) {
	env := sandbox.Get(t)
	env.Run(t, "T-01", func(r *sandbox.Recorder) {
		token := env.ValidToken(r)
		echo := env.MustEcho(r, sandbox.Request{Host: env.Cfg.Hosts.Services, Path: sandbox.EchoPath + "/t01", Header: sandbox.Bearer(token)})
		want := map[string]string{
			"x-user-id":        sandbox.UserID,
			"x-company-id":     sandbox.CompanyID,
			"x-company-name":   sandbox.CompanyName,
			"x-company-domain": sandbox.CompanyDomain,
		}
		for header, value := range want {
			if got := echo.Values(header); len(got) != 1 || got[0] != value {
				r.Errorf("%s: backend got %q, want exactly %q", header, got, value)
			}
		}
		if echo.Path != "/echo/t01" {
			r.Errorf("backend path %q, want /echo/t01 (route prefix stripped)", echo.Path)
		}
	})
}

// T-02: forged, stale or ambiguous tokens are refused at the gateway with a generic body. The suite forges the tokens a
// real identity provider never mints from a valid one; expired, not-yet-valid and foreign-issuer tokens take the
// identity provider's private key, so only the mock mints them.
func TestT02JWTRejected(t *testing.T) {
	env := sandbox.Get(t)
	env.Run(t, "T-02", func(r *sandbox.Recorder) {
		host := env.Cfg.Hosts.Services
		path := sandbox.EchoPath + "/t02"
		valid := env.ValidToken(r)
		type rejection struct {
			name   string
			secret string
			status int // 0: 401
		}
		// A signed token of an unexpected algorithm is forbidden; every other refused token is unauthorized.
		cases := []rejection{
			{name: "no token"},
			{name: "alg none", secret: env.UnsignedToken()},
			{name: "HS256 signed with the public key", secret: env.HS256WithPublicKey(r, valid), status: http.StatusForbidden},
			{name: "unknown signing key", secret: env.UnknownKeyToken(r, valid)},
			{name: "garbage", secret: "not-a-jwt"},
		}
		for _, mock := range []struct{ name, kase, variant string }{
			{"expired", "T-02 expired token", sandbox.VariantExpired},
			{"not yet valid", "T-02 not-yet-valid token", sandbox.VariantNotYetValid},
			{"unknown issuer", "T-02 unknown issuer", sandbox.VariantUnknownIss},
		} {
			if env.MockIdP(r, mock.kase) {
				tr := sandbox.DefaultTokenRequest()
				tr.Variant = mock.variant
				cases = append(cases, rejection{name: mock.name, secret: env.Token(r, tr)})
			}
		}
		for _, c := range cases {
			req := sandbox.Request{Host: host, Path: path}
			if c.secret != "" {
				req.Header = sandbox.Bearer(c.secret)
			}
			status := c.status
			if status == 0 {
				status = http.StatusUnauthorized
			}
			sandbox.ExpectRejected(r, c.name, env.MustDo(r, req), c.secret, status)
		}
		// Two different valid tokens in one request: header and query.
		first, second := valid, env.ValidToken(r, "admin")
		if first == second {
			r.Fatalf("the identity provider issued the same token twice; cannot test two tokens")
		}
		resp := env.MustDo(r, sandbox.Request{Host: host, Path: path + "?token=" + second, Header: sandbox.Bearer(first)})
		sandbox.ExpectRejected(r, "two tokens (header and ?token=)", resp, first, http.StatusUnauthorized)
	})
}

// T-03: ?token= works on JWT routes for clients that cannot set headers.
func TestT03TokenInQuery(t *testing.T) {
	env := sandbox.Get(t)
	env.Run(t, "T-03", func(r *sandbox.Recorder) {
		token := env.ValidToken(r)
		echo := env.MustEcho(r, sandbox.Request{Host: env.Cfg.Hosts.Services, Path: sandbox.EchoPath + "/t03?token=" + token})
		if got := echo.Header("x-user-id"); got != sandbox.UserID {
			r.Errorf("x-user-id %q, want %q", got, sandbox.UserID)
		}
		if got := echo.Header("x-company-id"); got != sandbox.CompanyID {
			r.Errorf("x-company-id %q, want %q", got, sandbox.CompanyID)
		}
		// Logged, not asserted: whether backends may receive the token is not part of the contract yet.
		r.Logf("backend saw the token in the query: %t", strings.Contains(echo.RawQuery, token))
	})
}

// T-04: a client-sent x-service-id never reaches a backend, on any route type.
func TestT04SpoofedServiceID(t *testing.T) {
	env := sandbox.Get(t)
	env.Run(t, "T-04", func(r *sandbox.Recorder) {
		const spoof = "spoofed-service"
		token := env.ValidToken(r)
		routes := []struct {
			name string
			req  sandbox.Request
		}{
			{"JWT route", sandbox.Request{Host: env.Cfg.Hosts.Services, Path: sandbox.EchoPath + "/t04", Header: sandbox.Bearer(token)}},
			{"API-key route", sandbox.Request{Host: env.Cfg.Hosts.Services, Path: sandbox.VersionedEchoPath + "/t04", Header: sandbox.APIKeyHeader(sandbox.APIKeyValid)}},
			{"scoped route", sandbox.Request{Host: env.Cfg.Hosts.Services, Path: sandbox.ScopedEchoPath}},
			{"frontend route", sandbox.Request{Host: env.Cfg.Hosts.Web, Path: sandbox.WebEchoPath + "/t04"}},
		}
		for _, route := range routes {
			if route.req.Header == nil {
				route.req.Header = http.Header{}
			}
			route.req.Header.Set("X-Service-Id", spoof)
			resp := env.MustDo(r, route.req)
			echo, ok := resp.Echo()
			if resp.Status != http.StatusOK || !ok {
				r.Errorf("%s: want 200 from the backend, got %d %s", route.name, resp.Status, sandbox.Snippet(resp.Body))
				continue
			}
			if echo.Has("x-service-id") {
				r.Errorf("%s: backend received x-service-id %q", route.name, echo.Values("x-service-id"))
			}
		}
	})
}

// T-05: client copies of the identity headers never reach a backend. A leak on the JWT route, and of x-user-roles on the
// API-key route, is never a known finding.
func TestT05SpoofedIdentityHeaders(t *testing.T) {
	env := sandbox.Get(t)
	env.Run(t, "T-05", func(r *sandbox.Recorder) {
		check := func(route string, req sandbox.Request, leakIsKnown bool, names ...string) {
			sandbox.ExpectSpoofedHeadersDropped(r, route, env.MustDo(r, req), leakIsKnown, names...)
		}
		all := sandbox.IdentityHeaders
		// The token has no roles claim, so x-user-roles must be absent on the JWT route.
		check("JWT route", sandbox.Request{
			Host: env.Cfg.Hosts.Services, Path: sandbox.EchoPath + "/t05",
			Header: sandbox.SpoofHeaders(sandbox.Bearer(env.ValidToken(r)), all...),
		}, false, all...)
		// x-user-id and x-company-id are validated inputs of the API-key check. x-user-roles comes from the key only, so a
		// client copy there is never a known finding.
		apiKey := env.MustDo(r, sandbox.Request{
			Host: env.Cfg.Hosts.Services, Path: sandbox.VersionedEchoPath + "/t05",
			Header: sandbox.SpoofHeaders(sandbox.APIKeyHeader(sandbox.APIKeyValid), "x-company-name", "x-company-domain", "x-user-roles"),
		})
		sandbox.ExpectSpoofedHeadersDropped(r, "API-key route", apiKey, false, "x-user-roles")
		sandbox.ExpectSpoofedHeadersDropped(r, "API-key route", apiKey, true, "x-company-name", "x-company-domain")
		check("scoped route", sandbox.Request{
			Host: env.Cfg.Hosts.Services, Path: sandbox.ScopedEchoPath,
			Header: sandbox.SpoofHeaders(nil, all...),
		}, true, all...)
		check("frontend route", sandbox.Request{
			Host: env.Cfg.Hosts.Web, Path: sandbox.WebEchoPath + "/t05",
			Header: sandbox.SpoofHeaders(nil, all...),
		}, true, all...)
	})
}

// T-06: x-user-roles carries the role keys of the project roles claim.
func TestT06RoleHeader(t *testing.T) {
	env := sandbox.Get(t)
	env.Run(t, "T-06", func(r *sandbox.Recorder) {
		host, path := env.Cfg.Hosts.Services, sandbox.EchoPath+"/t06"
		roles := []string{"admin", "chat.user", "viewer"}
		echo := env.MustEcho(r, sandbox.Request{Host: host, Path: path, Header: sandbox.Bearer(env.ValidToken(r, roles...))})
		values := echo.Values("x-user-roles")
		if len(values) != 1 {
			r.Errorf("x-user-roles: want one header, got %q", values)
		} else {
			got := strings.Split(values[0], ",")
			slices.Sort(got)
			if !slices.Equal(got, roles) {
				r.Errorf("x-user-roles %q, want the comma-joined keys %v (any order)", values[0], roles)
			}
		}
		echo = env.MustEcho(r, sandbox.Request{Host: host, Path: path, Header: sandbox.Bearer(env.ValidToken(r))})
		if echo.Has("x-user-roles") {
			r.Errorf("token without roles claim: backend got x-user-roles %q, want none", echo.Values("x-user-roles"))
		}
	})
}

// T-54: a verified token without the company claims, such as a machine user's, is refused: no backend gets a user
// without a company.
func TestT54JWTWithoutCompanyRejected(t *testing.T) {
	env := sandbox.Get(t)
	env.Run(t, "T-54", func(r *sandbox.Recorder) {
		if !env.Cfg.StrictIdentity {
			r.Skipf("GATEWAY_STRICT_IDENTITY is not true: this gateway passes or fails a token without the company claims")
		}
		env.RequireMockIdP(r, "T-54")
		tr := sandbox.DefaultTokenRequest()
		tr.Variant = sandbox.VariantNoCompany
		token := env.Token(r, tr)
		resp := env.MustDo(r, sandbox.Request{Host: env.Cfg.Hosts.Services, Path: sandbox.EchoPath + "/t54", Header: sandbox.Bearer(token)})
		sandbox.ExpectRejected(r, "token without company claims", resp, token, http.StatusUnauthorized)
	})
}
