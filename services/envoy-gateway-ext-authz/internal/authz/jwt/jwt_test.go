package jwt

import (
	"encoding/json"
	"maps"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	golangjwt "github.com/golang-jwt/jwt/v5"

	"github.com/Unique-AG/envoy-gateway-extensions/services/envoy-gateway-ext-authz/internal/testutil"
	"github.com/Unique-AG/envoy-gateway-extensions/services/envoy-gateway-ext-authz/internal/testutil/fakes"
)

var exampleIdentity = map[string]string{
	"x-user-id": "example-user-1", "x-company-id": "example-company",
	"x-company-name": "Example Company", "x-company-domain": "example.test",
}

func TestJWTMode(t *testing.T) {
	t.Parallel()
	h := newFakeEnv(t)
	valid := h.idp.Token(t, fakes.Claims("example-user-1"))
	roles := h.idp.Token(t, claimsWith("example-user-1", func(c golangjwt.MapClaims) {
		c[fakes.RolesClaim] = map[string]any{"viewer": map[string]any{}, "admin": map[string]any{}, "chat.user": map[string]any{}}
	}))
	withRoles := maps.Clone(exampleIdentity)
	withRoles["x-user-roles"] = "admin,chat.user,viewer"
	noCompany := h.idp.Token(t, claimsWith("u", func(c golangjwt.MapClaims) {
		delete(c, fakes.ClaimCompanyName)
		delete(c, fakes.ClaimCompanyDomain)
		c[fakes.ClaimCompanyID] = 42
	}))
	allowed := []struct {
		name string
		r    req
		set  map[string]string
	}{
		{"valid token sets the identity", req{Path: echoPath, Headers: testutil.Bearer(valid)}, exampleIdentity},
		{"token in ?token=", req{Path: echoPath + "?a=1&token=" + valid}, exampleIdentity},
		{"same token in header and query counts once", req{Path: echoPath + "?token=" + valid, Headers: testutil.Bearer(valid)}, exampleIdentity},
		{"lower-case scheme", req{Path: echoPath, Headers: map[string]string{"authorization": "bearer  " + valid + " "}}, exampleIdentity},
		{"raw header list", req{Path: echoPath, Headers: testutil.Bearer(valid), Raw: true}, exampleIdentity},
		{"client copies replaced", req{Path: echoPath, Headers: testutil.SpoofAll(testutil.Bearer(valid))}, exampleIdentity},
		{"roles claim becomes x-user-roles, sorted", req{Path: echoPath, Headers: testutil.Bearer(roles)}, withRoles},
		{"ticket mint path without POST is a normal route", req{Path: mintPath, Headers: testutil.Bearer(valid)}, exampleIdentity},
	}
	for _, c := range allowed {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			got := testutil.Check(t, h.jwt, c.r)
			testutil.ExpectAllowed(t, got, c.set)
			if len(got.RemoveQuery) != 0 {
				t.Errorf("query parameters removed: %v", got.RemoveQuery)
			}
		})
	}

	expired := h.idp.Token(t, claimsWith("u", func(c golangjwt.MapClaims) { c["exp"] = time.Now().Add(-time.Minute).Unix() }))
	refused := []struct {
		name, credential string
		r                req
	}{
		{"no token", "", req{Path: echoPath}},
		{"alg none", "", req{Path: echoPath, Headers: testutil.Bearer(fakes.Unsigned(t, fakes.Claims("u")))}},
		{"unknown signing key", "", req{Path: echoPath, Headers: testutil.Bearer(h.idp.UnpublishedToken(t, fakes.Claims("u")))}},
		{"garbage", "not-a-jwt", req{Path: echoPath, Headers: testutil.Bearer("not-a-jwt")}},
		{"expired", expired, req{Path: echoPath, Headers: testutil.Bearer(expired)}},
		{"unknown issuer", "", req{Path: echoPath, Headers: testutil.Bearer(h.idp.Token(t, claimsWith("u", func(c golangjwt.MapClaims) { c["iss"] = "https://x.test" })))}},
		{"two tokens, header and query", valid, req{Path: echoPath + "?token=" + roles, Headers: testutil.Bearer(valid)}},
		{"two ?token= values", valid, req{Path: echoPath + "?token=" + roles + "&token=" + valid}},
		{"basic scheme", "", req{Path: echoPath, Headers: map[string]string{"authorization": "Basic dTpw"}}},
		{"no subject", "", req{Path: echoPath, Headers: testutil.Bearer(h.idp.Token(t, claimsWith("", nil)))}},
		{"company claims missing or not strings", "", req{Path: echoPath, Headers: testutil.Bearer(noCompany)}},
		{"subject with a line break", "", req{Path: echoPath, Headers: testutil.Bearer(h.idp.Token(t, claimsWith("u\nx-admin: 1", nil)))}},
		{"company name with a control character", "", req{Path: echoPath, Headers: testutil.Bearer(h.idp.Token(t, claimsWith("u", func(c golangjwt.MapClaims) {
			c[fakes.ClaimCompanyName] = "a\x00b"
		})))}},
		{"role with a comma", "", req{Path: echoPath, Headers: testutil.Bearer(h.idp.Token(t, claimsWith("u", func(c golangjwt.MapClaims) {
			c[fakes.RolesClaim] = map[string]any{"a,b": true}
		})))}},
	}
	for _, c := range refused {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			testutil.ExpectRefused(t, testutil.Check(t, h.jwt, c.r), http.StatusUnauthorized, c.credential)
		})
	}
	// A signed token of another algorithm is forbidden, as Kong's JWT plugin answers it, and counted as a denial.
	hs := req{Path: echoPath, Headers: testutil.Bearer(h.idp.HS256WithPublicKey(t, fakes.Claims("u")))}
	t.Run("HS256 signed with the public key", func(t *testing.T) {
		t.Parallel()
		testutil.ExpectRefused(t, testutil.Check(t, h.jwt, hs), http.StatusForbidden, "")
	})
}

func TestRolesWithoutProject(t *testing.T) {
	t.Parallel()
	h := newFakeEnv(t, withoutProject)
	tok := h.idp.Token(t, claimsWith("example-user-1", func(c golangjwt.MapClaims) { c[fakes.RolesClaim] = map[string]any{"admin": true} }))
	testutil.ExpectAllowed(t, testutil.Check(t, h.jwt, req{Path: echoPath, Headers: testutil.Bearer(tok)}), exampleIdentity)
}

func mint(t *testing.T, h *fakeEnv, token string) string {
	t.Helper()
	got := testutil.Check(t, h.jwt, req{Method: http.MethodPost, Path: mintPath, Headers: testutil.With(testutil.Bearer(token), "origin", allowedOrigin)})
	if got.Allowed || got.Status != http.StatusOK {
		t.Fatalf("mint: allowed %t status %d %s", got.Allowed, got.Status, got.Body)
	}
	var tr struct {
		Ticket    string `json:"ticket"`
		ExpiresIn int    `json:"expires_in"`
	}
	if err := json.Unmarshal([]byte(got.Body), &tr); err != nil || tr.Ticket == "" || tr.ExpiresIn != 20 {
		t.Fatalf("mint body %q: want ticket and expires_in 20", got.Body)
	}
	if strings.Contains(got.Body, token) {
		t.Errorf("the mint answer contains the JWT")
	}
	if got.AnswerHeaders["cache-control"] != "no-store" || got.AnswerHeaders["content-type"] != "application/json" {
		t.Errorf("mint answer headers %v", got.AnswerHeaders)
	}
	return tr.Ticket
}

func upgrade(tk, origin string) req {
	headers := map[string]string{"upgrade": "websocket", "connection": "keep-alive, Upgrade"}
	if origin != "" {
		headers["origin"] = origin
	}
	return req{Path: graphQLPath + "?a=1&ticket=" + url.QueryEscape(tk), Headers: headers}
}

func TestTickets(t *testing.T) {
	t.Parallel()
	h := newFakeEnv(t)
	tok := h.idp.Token(t, claimsWith("example-user-2", func(c golangjwt.MapClaims) { c[fakes.RolesClaim] = map[string]any{"viewer": true} }))
	want := map[string]string{
		"x-user-id": "example-user-2", "x-company-id": "example-company", "x-company-name": "Example Company",
		"x-company-domain": "example.test", "x-user-roles": "viewer",
	}

	t.Run("mint without a JWT", func(t *testing.T) {
		t.Parallel()
		testutil.ExpectRefused(t, testutil.Check(t, h.jwt, req{Method: http.MethodPost, Path: mintPath, Headers: map[string]string{"origin": allowedOrigin}}),
			http.StatusUnauthorized, "")
	})
	t.Run("redeem once with the minting user's identity", func(t *testing.T) {
		t.Parallel()
		tk := mint(t, h, tok)
		got := testutil.Check(t, h.jwt, upgrade(tk, allowedOrigin))
		testutil.ExpectAllowed(t, got, want)
		if got.Path != graphQLPath+"?a=1" {
			t.Errorf("path set to %q, want %q", got.Path, graphQLPath+"?a=1")
		}
		testutil.ExpectRefused(t, testutil.Check(t, h.jwt, upgrade(tk, allowedOrigin)), http.StatusUnauthorized, tk)
	})
	t.Run("the ticket leaves the target whatever the spelling of its name", func(t *testing.T) {
		t.Parallel()
		for name, c := range map[string]struct{ before, after, want string }{
			"only parameter": {"?ticket=", "", graphQLPath},
			"encoded name":   {"?a=1&%74icket=", "&b=2", graphQLPath + "?a=1&b=2"},
		} {
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				r := upgrade(mint(t, h, tok), allowedOrigin)
				_, tk, _ := strings.Cut(r.Path, "ticket=")
				r.Path = graphQLPath + c.before + tk + c.after
				got := testutil.Check(t, h.jwt, r)
				testutil.ExpectAllowed(t, got, want)
				if got.Path != c.want {
					t.Errorf("path set to %q, want %q", got.Path, c.want)
				}
			})
		}
	})
	t.Run("exact redeem path and spoofed headers", func(t *testing.T) {
		t.Parallel()
		r := upgrade(mint(t, h, tok), allowedOrigin)
		r.Path = strings.Replace(r.Path, graphQLPath, "/browser-bridge/ws", 1)
		r.Headers = testutil.SpoofAll(r.Headers)
		testutil.ExpectAllowed(t, testutil.Check(t, h.jwt, r), want)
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
			delete(r.Headers, "upgrade")
			return r
		}},
		{"unexpected path", func(tk string) req {
			r := upgrade(tk, allowedOrigin)
			r.Path = strings.Replace(r.Path, graphQLPath, "/example-api/ws/echo", 1)
			return r
		}},
		{"unknown ticket", func(string) req { return upgrade("not-a-ticket", allowedOrigin) }},
		{"empty ticket", func(string) req { return upgrade("", allowedOrigin) }},
		{"two tickets", func(tk string) req {
			r := upgrade(tk, allowedOrigin)
			r.Path += "&ticket=" + tk
			return r
		}},
		{"ticket decides even next to a valid token", func(string) req {
			r := upgrade("not-a-ticket", allowedOrigin)
			r.Headers = testutil.With(r.Headers, "authorization", "Bearer "+tok)
			return r
		}},
	}
	for _, c := range refusals {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			tk := mint(t, h, tok)
			testutil.ExpectRefused(t, testutil.Check(t, h.jwt, c.r(tk)), http.StatusUnauthorized, tk)
		})
	}
	t.Run("mint refused for an identity without company", func(t *testing.T) {
		t.Parallel()
		noCompany := h.idp.Token(t, claimsWith("u", func(c golangjwt.MapClaims) { delete(c, fakes.ClaimCompanyID) }))
		got := testutil.Check(t, h.jwt, req{Method: http.MethodPost, Path: mintPath, Headers: testutil.Bearer(noCompany)})
		testutil.ExpectRefused(t, got, http.StatusUnauthorized, noCompany)
	})
}

// A POST mints on an exact mint path as on a suffix; an exact path is matched whole.
func TestExactMintPath(t *testing.T) {
	t.Parallel()
	h := newFakeEnv(t)
	tok := h.idp.Token(t, fakes.Claims("example-user-1"))
	got := testutil.Check(t, h.jwt, req{Method: http.MethodPost, Path: exactMintPath, Headers: testutil.Bearer(tok)})
	if got.Allowed || got.Status != http.StatusOK || !strings.Contains(got.Body, `"ticket"`) {
		t.Errorf("exact mint path: allowed %t status %d %s, want a ticket", got.Allowed, got.Status, got.Body)
	}
	longer := req{Method: http.MethodPost, Path: exactMintPath + "/more", Headers: testutil.Bearer(tok)}
	testutil.ExpectAllowed(t, testutil.Check(t, h.jwt, longer), exampleIdentity)
}

func TestTicketsOff(t *testing.T) {
	t.Parallel()
	h := newFakeEnv(t, withoutTickets)
	tok := h.idp.Token(t, fakes.Claims("example-user-1"))
	// Without tickets the mint path and ?ticket= are ordinary requests that need a token.
	testutil.ExpectAllowed(t, testutil.Check(t, h.jwt, req{Method: http.MethodPost, Path: mintPath, Headers: testutil.Bearer(tok)}), exampleIdentity)
	testutil.ExpectRefused(t, testutil.Check(t, h.jwt, upgrade("anything", allowedOrigin)), http.StatusUnauthorized, "")
}

func TestTicketStoreDown(t *testing.T) {
	t.Parallel()
	h := newFakeEnv(t)
	tok := h.idp.Token(t, fakes.Claims("example-user-1"))
	tk := mint(t, h, tok)
	h.store.SetFail(true)
	testutil.ExpectRefused(t, testutil.Check(t, h.jwt, req{Method: http.MethodPost, Path: mintPath, Headers: testutil.Bearer(tok)}), http.StatusServiceUnavailable, tok)
	testutil.ExpectRefused(t, testutil.Check(t, h.jwt, upgrade(tk, allowedOrigin)), http.StatusServiceUnavailable, tk)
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
	testutil.ExpectRefused(t, testutil.Check(t, h.jwt, req{Path: echoPath, Headers: testutil.Bearer(tok)}), http.StatusForbidden, tok)
	if took := time.Since(start); took > 2*time.Second {
		t.Errorf("refused after %s, want the dependency timeout", took)
	}
	if got := h.counter(t, "ext_authz_dependency_errors_total", map[string]string{"dependency": "key_set"}); got != 1 {
		t.Errorf("key set errors %v, want 1", got)
	}
}

func TestPanicRefuses(t *testing.T) {
	t.Parallel()
	h := newFakeEnv(t, withoutVerifier)
	testutil.ExpectRefused(t, testutil.Check(t, h.jwt, req{Path: echoPath, Headers: testutil.Bearer("a.b.c")}), http.StatusForbidden, "a.b.c")
	if got := h.counter(t, "ext_authz_denials_total", map[string]string{"mode": "jwt", "reason": "internal_error"}); got != 1 {
		t.Errorf("internal errors %v, want 1", got)
	}
}

func TestMetrics(t *testing.T) {
	t.Parallel()
	h := newFakeEnv(t)
	tok := h.idp.Token(t, fakes.Claims("example-user-1"))
	testutil.Check(t, h.jwt, req{Path: echoPath, Headers: testutil.Bearer(tok)})
	testutil.Check(t, h.jwt, req{Path: echoPath})
	tk := mint(t, h, tok)
	testutil.Check(t, h.jwt, upgrade(tk, allowedOrigin))
	for _, c := range []struct {
		name   string
		labels map[string]string
		want   float64
	}{
		{"ext_authz_decisions_total", map[string]string{"mode": "jwt", "outcome": "allowed"}, 1},
		{"ext_authz_decisions_total", map[string]string{"mode": "jwt", "outcome": "denied"}, 1},
		{"ext_authz_decisions_total", map[string]string{"mode": "jwt", "outcome": "ticket_minted"}, 1},
		{"ext_authz_decisions_total", map[string]string{"mode": "jwt", "outcome": "ticket_redeemed"}, 1},
		{"ext_authz_denials_total", map[string]string{"mode": "jwt", "reason": "missing_credential"}, 1},
	} {
		if got := h.counter(t, c.name, c.labels); got != c.want {
			t.Errorf("%s%v = %v, want %v", c.name, c.labels, got, c.want)
		}
	}
	testutil.ExpectNoIdentityLabels(t, h.metrics.Handler())
}
