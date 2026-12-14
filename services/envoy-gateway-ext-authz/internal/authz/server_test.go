package authz

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	authv3 "github.com/envoyproxy/go-control-plane/envoy/service/auth/v3"
	"github.com/golang-jwt/jwt/v5"

	"github.com/Unique-AG/envoy-gateway-extensions/services/envoy-gateway-ext-authz/internal/metrics"
	"github.com/Unique-AG/envoy-gateway-extensions/services/envoy-gateway-ext-authz/internal/testutil"
	"github.com/Unique-AG/envoy-gateway-extensions/services/envoy-gateway-ext-authz/internal/testutil/fakes"
)

var exampleIdentity = map[string]string{
	"x-user-id": "example-user-1", "x-company-id": "example-company",
	"x-company-name": "Example Company", "x-company-domain": "example.test",
}

// expectAllowed checks the identity the backend gets: exactly set, and every other vouched header removed.
func expectAllowed(t *testing.T, got result, set map[string]string) {
	t.Helper()
	if !got.allowed {
		t.Fatalf("refused with %d %s, want allowed", got.status, got.body)
	}
	if !maps.Equal(got.set, set) {
		t.Errorf("headers set %v, want %v", got.set, set)
	}
	for _, h := range slices.Concat(vouchedHeaders, alwaysRemoved) {
		if _, ok := set[h]; !ok && !slices.Contains(got.removed, h) {
			t.Errorf("%s is neither set nor removed, so a client copy would reach the backend", h)
		}
	}
}

// expectRefused checks a refusal: the status, a generic JSON body without the credential, and no caching.
func expectRefused(t *testing.T, got result, status int, credential string) {
	t.Helper()
	if got.allowed || got.status != status {
		t.Fatalf("allowed %t status %d, want refused with %d", got.allowed, got.status, status)
	}
	if len(got.body) > 64 || (credential != "" && strings.Contains(got.body, credential)) {
		t.Errorf("body %q is not a short generic message", got.body)
	}
	lower := strings.ToLower(got.body)
	for _, detail := range []string{"expired", "signature", "issuer", "algorithm", "revoked", "kid"} {
		if strings.Contains(lower, detail) {
			t.Errorf("body %q names the reason", got.body)
		}
	}
	if got.answerHdrs["content-type"] != "application/json" || got.answerHdrs["cache-control"] != "no-store" {
		t.Errorf("answer headers %v", got.answerHdrs)
	}
}

func TestJWTMode(t *testing.T) {
	t.Parallel()
	h := newFakeEnv(t)
	valid := h.idp.Token(t, fakes.Claims("example-user-1"))
	roles := h.idp.Token(t, claimsWith("example-user-1", func(c jwt.MapClaims) {
		c[fakes.RolesClaim] = map[string]any{"viewer": map[string]any{}, "admin": map[string]any{}, "chat.user": map[string]any{}}
	}))
	withRoles := maps.Clone(exampleIdentity)
	withRoles["x-user-roles"] = "admin,chat.user,viewer"
	noCompany := h.idp.Token(t, claimsWith("u", func(c jwt.MapClaims) {
		delete(c, fakes.ClaimCompanyName)
		delete(c, fakes.ClaimCompanyDomain)
		c[fakes.ClaimCompanyID] = 42
	}))
	allowed := []struct {
		name string
		r    req
		set  map[string]string
	}{
		{"valid token sets the identity", req{path: echoPath, headers: bearer(valid)}, exampleIdentity},
		{"token in ?token=", req{path: echoPath + "?a=1&token=" + valid}, exampleIdentity},
		{"same token in header and query counts once", req{path: echoPath + "?token=" + valid, headers: bearer(valid)}, exampleIdentity},
		{"lower-case scheme", req{path: echoPath, headers: map[string]string{"authorization": "bearer  " + valid + " "}}, exampleIdentity},
		{"raw header list", req{path: echoPath, headers: bearer(valid), raw: true}, exampleIdentity},
		{"client copies replaced", req{path: echoPath, headers: spoofAll(bearer(valid))}, exampleIdentity},
		{"roles claim becomes x-user-roles, sorted", req{path: echoPath, headers: bearer(roles)}, withRoles},
		{"claims that are not strings are left out", req{path: echoPath, headers: bearer(noCompany)}, map[string]string{"x-user-id": "u"}},
		{"ticket mint path without POST is a normal route", req{path: mintPath, headers: bearer(valid)}, exampleIdentity},
	}
	for _, c := range allowed {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			got := check(t, h.jwt, c.r)
			expectAllowed(t, got, c.set)
			if len(got.removeQuery) != 0 {
				t.Errorf("query parameters removed: %v", got.removeQuery)
			}
		})
	}

	expired := h.idp.Token(t, claimsWith("u", func(c jwt.MapClaims) { c["exp"] = time.Now().Add(-time.Minute).Unix() }))
	refused := []struct {
		name, credential string
		r                req
	}{
		{"no token", "", req{path: echoPath}},
		{"alg none", "", req{path: echoPath, headers: bearer(fakes.Unsigned(t, fakes.Claims("u")))}},
		{"HS256 signed with the public key", "", req{path: echoPath, headers: bearer(h.idp.HS256WithPublicKey(t, fakes.Claims("u")))}},
		{"unknown signing key", "", req{path: echoPath, headers: bearer(h.idp.UnpublishedToken(t, fakes.Claims("u")))}},
		{"garbage", "not-a-jwt", req{path: echoPath, headers: bearer("not-a-jwt")}},
		{"expired", expired, req{path: echoPath, headers: bearer(expired)}},
		{"unknown issuer", "", req{path: echoPath, headers: bearer(h.idp.Token(t, claimsWith("u", func(c jwt.MapClaims) { c["iss"] = "https://x.test" })))}},
		{"two tokens, header and query", valid, req{path: echoPath + "?token=" + roles, headers: bearer(valid)}},
		{"two ?token= values", valid, req{path: echoPath + "?token=" + roles + "&token=" + valid}},
		{"basic scheme", "", req{path: echoPath, headers: map[string]string{"authorization": "Basic dTpw"}}},
		{"no subject", "", req{path: echoPath, headers: bearer(h.idp.Token(t, claimsWith("", nil)))}},
		{"subject with a line break", "", req{path: echoPath, headers: bearer(h.idp.Token(t, claimsWith("u\nx-admin: 1", nil)))}},
		{"company name with a control character", "", req{path: echoPath, headers: bearer(h.idp.Token(t, claimsWith("u", func(c jwt.MapClaims) {
			c[fakes.ClaimCompanyName] = "a\x00b"
		})))}},
		{"role with a comma", "", req{path: echoPath, headers: bearer(h.idp.Token(t, claimsWith("u", func(c jwt.MapClaims) {
			c[fakes.RolesClaim] = map[string]any{"a,b": true}
		})))}},
	}
	for _, c := range refused {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			expectRefused(t, check(t, h.jwt, c.r), http.StatusUnauthorized, c.credential)
		})
	}
}

func TestRolesWithoutProject(t *testing.T) {
	t.Parallel()
	h := newFakeEnv(t, withoutProject)
	tok := h.idp.Token(t, claimsWith("example-user-1", func(c jwt.MapClaims) { c[fakes.RolesClaim] = map[string]any{"admin": true} }))
	expectAllowed(t, check(t, h.jwt, req{path: echoPath, headers: bearer(tok)}), exampleIdentity)
}

func mint(t *testing.T, h *fakeEnv, token string) string {
	t.Helper()
	got := check(t, h.jwt, req{method: http.MethodPost, path: mintPath, headers: with(bearer(token), "origin", allowedOrigin)})
	if got.allowed || got.status != http.StatusOK {
		t.Fatalf("mint: allowed %t status %d %s", got.allowed, got.status, got.body)
	}
	var tr struct {
		Ticket    string `json:"ticket"`
		ExpiresIn int    `json:"expires_in"`
	}
	if err := json.Unmarshal([]byte(got.body), &tr); err != nil || tr.Ticket == "" || tr.ExpiresIn != 20 {
		t.Fatalf("mint body %q: want ticket and expires_in 20", got.body)
	}
	if strings.Contains(got.body, token) {
		t.Errorf("the mint answer contains the JWT")
	}
	if got.answerHdrs["cache-control"] != "no-store" || got.answerHdrs["content-type"] != "application/json" {
		t.Errorf("mint answer headers %v", got.answerHdrs)
	}
	return tr.Ticket
}

func upgrade(tk, origin string) req {
	headers := map[string]string{"upgrade": "websocket", "connection": "keep-alive, Upgrade"}
	if origin != "" {
		headers["origin"] = origin
	}
	return req{path: graphQLPath + "?a=1&ticket=" + url.QueryEscape(tk), headers: headers}
}

func TestTickets(t *testing.T) {
	t.Parallel()
	h := newFakeEnv(t)
	tok := h.idp.Token(t, claimsWith("example-user-2", func(c jwt.MapClaims) { c[fakes.RolesClaim] = map[string]any{"viewer": true} }))
	want := map[string]string{
		"x-user-id": "example-user-2", "x-company-id": "example-company", "x-company-name": "Example Company",
		"x-company-domain": "example.test", "x-user-roles": "viewer",
	}

	t.Run("mint without a JWT", func(t *testing.T) {
		t.Parallel()
		expectRefused(t, check(t, h.jwt, req{method: http.MethodPost, path: mintPath, headers: map[string]string{"origin": allowedOrigin}}),
			http.StatusUnauthorized, "")
	})
	t.Run("redeem once with the minting user's identity", func(t *testing.T) {
		t.Parallel()
		tk := mint(t, h, tok)
		got := check(t, h.jwt, upgrade(tk, allowedOrigin))
		expectAllowed(t, got, want)
		if !slices.Equal(got.removeQuery, []string{"ticket"}) {
			t.Errorf("query parameters removed %v, want [ticket]", got.removeQuery)
		}
		expectRefused(t, check(t, h.jwt, upgrade(tk, allowedOrigin)), http.StatusUnauthorized, tk)
	})
	t.Run("exact redeem path and spoofed headers", func(t *testing.T) {
		t.Parallel()
		r := upgrade(mint(t, h, tok), allowedOrigin)
		r.path = strings.Replace(r.path, graphQLPath, "/browser-bridge/ws", 1)
		r.headers = spoofAll(r.headers)
		expectAllowed(t, check(t, h.jwt, r), want)
	})
	refusals := []struct {
		name string
		r    func(tk string) req
	}{
		{"disallowed Origin", func(tk string) req { return upgrade(tk, "https://evil.example") }},
		{"missing Origin", func(tk string) req { return upgrade(tk, "") }},
		{"two Origins", func(tk string) req { return upgrade(tk, allowedOrigin+", "+allowedOrigin) }},
		{"not an upgrade", func(tk string) req {
			r := upgrade(tk, allowedOrigin)
			delete(r.headers, "upgrade")
			return r
		}},
		{"unexpected path", func(tk string) req {
			r := upgrade(tk, allowedOrigin)
			r.path = strings.Replace(r.path, graphQLPath, "/example-api/ws/echo", 1)
			return r
		}},
		{"unknown ticket", func(string) req { return upgrade("not-a-ticket", allowedOrigin) }},
		{"empty ticket", func(string) req { return upgrade("", allowedOrigin) }},
		{"two tickets", func(tk string) req {
			r := upgrade(tk, allowedOrigin)
			r.path += "&ticket=" + tk
			return r
		}},
		{"ticket decides even next to a valid token", func(string) req {
			r := upgrade("not-a-ticket", allowedOrigin)
			r.headers = with(r.headers, "authorization", "Bearer "+tok)
			return r
		}},
	}
	for _, c := range refusals {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			tk := mint(t, h, tok)
			expectRefused(t, check(t, h.jwt, c.r(tk)), http.StatusUnauthorized, tk)
		})
	}
	t.Run("mint refused for an identity without company", func(t *testing.T) {
		t.Parallel()
		noCompany := h.idp.Token(t, claimsWith("u", func(c jwt.MapClaims) { delete(c, fakes.ClaimCompanyID) }))
		got := check(t, h.jwt, req{method: http.MethodPost, path: mintPath, headers: bearer(noCompany)})
		expectRefused(t, got, http.StatusUnauthorized, noCompany)
	})
}

func TestTicketsOff(t *testing.T) {
	t.Parallel()
	h := newFakeEnv(t, withoutTickets)
	tok := h.idp.Token(t, fakes.Claims("example-user-1"))
	// Without tickets the mint path and ?ticket= are ordinary requests that need a token.
	expectAllowed(t, check(t, h.jwt, req{method: http.MethodPost, path: mintPath, headers: bearer(tok)}), exampleIdentity)
	expectRefused(t, check(t, h.jwt, upgrade("anything", allowedOrigin)), http.StatusUnauthorized, "")
}

func TestTicketStoreDown(t *testing.T) {
	t.Parallel()
	h := newFakeEnv(t)
	tok := h.idp.Token(t, fakes.Claims("example-user-1"))
	tk := mint(t, h, tok)
	h.store.SetFail(true)
	expectRefused(t, check(t, h.jwt, req{method: http.MethodPost, path: mintPath, headers: bearer(tok)}), http.StatusServiceUnavailable, tok)
	expectRefused(t, check(t, h.jwt, upgrade(tk, allowedOrigin)), http.StatusServiceUnavailable, tk)
	if got := h.counter(t, "ext_authz_dependency_errors_total", map[string]string{"dependency": "ticket_store"}); got != 2 {
		t.Errorf("ticket store errors %v, want 2", got)
	}
}

func TestKeySetDown(t *testing.T) {
	t.Parallel()
	h := newFakeEnv(t)
	h.idp.SetDelay(5 * time.Second)
	tok := h.idp.Token(t, fakes.Claims("example-user-1"))
	start := time.Now()
	expectRefused(t, check(t, h.jwt, req{path: echoPath, headers: bearer(tok)}), http.StatusForbidden, tok)
	if took := time.Since(start); took > 2*time.Second {
		t.Errorf("refused after %s, want the dependency timeout", took)
	}
	if got := h.counter(t, "ext_authz_dependency_errors_total", map[string]string{"dependency": "key_set"}); got != 1 {
		t.Errorf("key set errors %v, want 1", got)
	}
}

func apiKeyRequest(key string) req {
	return req{path: versionedPath, headers: map[string]string{
		"authorization": "Bearer " + key, "x-app-id": "example-app", "x-company-id": "example-company",
	}}
}

func TestAPIKeyMode(t *testing.T) {
	t.Parallel()
	h := newFakeEnv(t)
	allowed := []struct {
		name string
		r    req
		set  map[string]string
	}{
		{
			"valid key in the header", apiKeyRequest("valid-key"),
			map[string]string{"x-company-id": "example-company", "x-user-roles": "api.read,api.write"},
		},
		{"valid key in ?apiKey=", req{path: versionedPath + "?apiKey=valid-key", headers: map[string]string{
			"x-app-id": "example-app", "x-company-id": "example-company",
		}}, map[string]string{"x-company-id": "example-company", "x-user-roles": "api.read,api.write"}},
		{
			"user passed through",
			req{path: versionedPath, headers: with(apiKeyRequest("valid-key").headers, "x-user-id", "user-7")},
			map[string]string{"x-company-id": "example-company", "x-user-id": "user-7", "x-user-roles": "api.read,api.write"},
		},
		{"spoofed headers dropped for a key without roles", req{path: versionedPath, headers: with(spoofAll(apiKeyRequest("no-roles-key").headers),
			"x-company-id", "example-company")}, map[string]string{"x-company-id": "example-company", "x-user-id": "spoofed"}},
		{
			"spoofed roles dropped for unusable roles",
			req{path: versionedPath, headers: with(apiKeyRequest("unusable-roles-key").headers, "x-user-roles", "spoofed")},
			map[string]string{"x-company-id": "example-company"},
		},
	}
	for _, c := range allowed {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			expectAllowed(t, check(t, h.apiKey, c.r), c.set)
		})
	}
	noApp := apiKeyRequest("valid-key")
	delete(noApp.headers, "x-app-id")
	refused := []struct {
		name, key string
		r         req
	}{
		{"unknown key", "unknown-key", apiKeyRequest("unknown-key")},
		{"revoked key", "revoked-key", apiKeyRequest("revoked-key")},
		{"key of another company", "other-company-key", apiKeyRequest("other-company-key")},
		{"valid key without x-app-id", "valid-key", noApp},
		{"no key", "", req{path: versionedPath, headers: map[string]string{"x-app-id": "a", "x-company-id": "c"}}},
		{"two keys", "valid-key", req{path: versionedPath + "?apiKey=other", headers: apiKeyRequest("valid-key").headers}},
		{"two companies", "valid-key", req{path: versionedPath, headers: with(apiKeyRequest("valid-key").headers, "x-company-id", "a,b")}},
		{"empty user", "valid-key", req{path: versionedPath, headers: with(apiKeyRequest("valid-key").headers, "x-user-id", "")}},
	}
	for _, c := range refused {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			expectRefused(t, check(t, h.apiKey, c.r), http.StatusUnauthorized, c.key)
		})
	}
}

func TestAPIKeyOutages(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name  string
		setup func(*fakeEnv)
	}{
		{"app repository stopped", func(h *fakeEnv) { h.repo.Close() }},
		{"app repository black-holed", func(h *fakeEnv) { h.repo.SetDelay(5 * time.Second) }},
		{"app repository failing", func(h *fakeEnv) { h.repo.SetStatus(http.StatusServiceUnavailable) }},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			h := newFakeEnv(t)
			c.setup(h)
			start := time.Now()
			expectRefused(t, check(t, h.apiKey, apiKeyRequest("outage-key")), http.StatusForbidden, "outage-key")
			if took := time.Since(start); took > 2*time.Second {
				t.Errorf("refused after %s, want the dependency timeout", took)
			}
			if got := h.counter(t, "ext_authz_dependency_errors_total", map[string]string{"dependency": "app_repository"}); got != 1 {
				t.Errorf("app repository errors %v, want 1", got)
			}
		})
	}
	t.Run("app repository not configured", func(t *testing.T) {
		t.Parallel()
		h := newFakeEnv(t, withoutAppRepository)
		expectRefused(t, check(t, h.apiKey, apiKeyRequest("valid-key")), http.StatusForbidden, "valid-key")
	})
}

// deciderFunc decides with a function.
type deciderFunc func(context.Context, Request) Decision

func (f deciderFunc) Decide(ctx context.Context, r Request) Decision { return f(ctx, r) }

func TestCheckBudget(t *testing.T) {
	t.Parallel()
	const budget = 50 * time.Millisecond
	var left time.Duration
	srv := NewServer(ModeJWT, Common{Metrics: metrics.New(), Log: slog.New(slog.NewTextHandler(io.Discard, nil)), DependencyTimeout: budget},
		deciderFunc(func(ctx context.Context, _ Request) Decision {
			deadline, _ := ctx.Deadline()
			left = time.Until(deadline)
			return Forbidden(reasonInternal)
		}))
	if _, err := srv.Check(t.Context(), &authv3.CheckRequest{}); err != nil {
		t.Fatal(err)
	}
	if left <= 0 || left > budget {
		t.Errorf("a Check has %s left, want at most the dependency timeout %s", left, budget)
	}
}

func TestPanicRefuses(t *testing.T) {
	t.Parallel()
	h := newFakeEnv(t, withoutVerifier)
	expectRefused(t, check(t, h.jwt, req{path: echoPath, headers: bearer("a.b.c")}), http.StatusForbidden, "a.b.c")
	if got := h.counter(t, "ext_authz_denials_total", map[string]string{"mode": "jwt", "reason": "internal_error"}); got != 1 {
		t.Errorf("internal errors %v, want 1", got)
	}
}

func TestMetrics(t *testing.T) {
	t.Parallel()
	h := newFakeEnv(t)
	tok := h.idp.Token(t, fakes.Claims("example-user-1"))
	check(t, h.jwt, req{path: echoPath, headers: bearer(tok)})
	check(t, h.jwt, req{path: echoPath})
	tk := mint(t, h, tok)
	check(t, h.jwt, upgrade(tk, allowedOrigin))
	check(t, h.apiKey, apiKeyRequest("valid-key"))
	for _, c := range []struct {
		name   string
		labels map[string]string
		want   float64
	}{
		{"ext_authz_decisions_total", map[string]string{"mode": "jwt", "outcome": "allowed"}, 1},
		{"ext_authz_decisions_total", map[string]string{"mode": "jwt", "outcome": "denied"}, 1},
		{"ext_authz_decisions_total", map[string]string{"mode": "jwt", "outcome": "ticket_minted"}, 1},
		{"ext_authz_decisions_total", map[string]string{"mode": "jwt", "outcome": "ticket_redeemed"}, 1},
		{"ext_authz_decisions_total", map[string]string{"mode": "api_key", "outcome": "allowed"}, 1},
		{"ext_authz_denials_total", map[string]string{"mode": "jwt", "reason": "missing_credential"}, 1},
	} {
		if got := h.counter(t, c.name, c.labels); got != c.want {
			t.Errorf("%s%v = %v, want %v", c.name, c.labels, got, c.want)
		}
	}
	for _, f := range testutil.Scrape(t, h.metrics.Handler()) {
		if !strings.HasPrefix(f.GetName(), "ext_authz_") {
			continue
		}
		for _, m := range f.GetMetric() {
			for _, l := range m.GetLabel() {
				if v := l.GetValue(); strings.Contains(v, "example") || strings.Contains(v, "-key") || strings.Contains(v, ".") {
					t.Errorf("%s has label %s=%q, which looks like a user, company or credential", f.GetName(), l.GetName(), l.GetValue())
				}
			}
		}
	}
}
