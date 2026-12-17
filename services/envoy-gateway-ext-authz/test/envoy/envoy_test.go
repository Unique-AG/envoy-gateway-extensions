// Package envoy runs the service in the test process behind one real Envoy, configured in the shape Envoy Gateway
// renders from the umbrella chart, and checks what a client and the backend see. The service's README describes how
// to run it.
package envoy

import (
	"cmp"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	golangjwt "github.com/golang-jwt/jwt/v5"

	"github.com/Unique-AG/envoy-gateway-extensions/services/envoy-gateway-ext-authz/internal/testutil"
	"github.com/Unique-AG/envoy-gateway-extensions/services/envoy-gateway-ext-authz/internal/testutil/fakes"
)

// vouchedHeaders are the headers only the service may set; a client copy never reaches the backend.
var vouchedHeaders = []string{"x-user-id", "x-company-id", "x-company-name", "x-company-domain", "x-user-roles", "x-service-id"}

// claims are valid claims for the tests' audience, with two roles.
func claims(change func(golangjwt.MapClaims)) golangjwt.MapClaims {
	c := fakes.Claims("user-1")
	c["aud"] = []string{audience}
	c[fakes.RolesClaim] = map[string]any{"user": map[string]any{}, "admin": map[string]any{}}
	if change != nil {
		change(c)
	}
	return c
}

// jwtIdentity is what the backend gets for the token of claims(nil).
var jwtIdentity = map[string]string{
	"x-user-id": "user-1", "x-company-id": "example-company", "x-company-name": "Example Company",
	"x-company-domain": "example.test", "x-user-roles": "admin,user",
}

// TestEnvoy runs every case against one Envoy container, in order: some change the shared fakes.
//
//nolint:paralleltest // One Envoy container and shared fakes; the cases run in order.
func TestEnvoy(t *testing.T) {
	g := startGateway(t, stripQueryKeyOf(t, ""))
	token := g.idp.Token(t, claims(nil))

	t.Run("JWT token allowed, the backend sees exactly the identity", func(t *testing.T) {
		expectBackend(t, g, g.do(t, http.MethodGet, "/jwt/echo", testutil.Bearer(token)), jwtIdentity)
		if paths := g.checks.paths(t.Name()); !slices.Equal(paths, []string{"/jwt/echo"}) {
			t.Errorf("the service saw Checks for %v, want one for /jwt/echo", paths)
		}
	})

	t.Run("JWT client copies of the identity headers are replaced or removed", func(t *testing.T) {
		expectBackend(t, g, g.do(t, http.MethodGet, "/jwt/echo", testutil.SpoofAll(testutil.Bearer(token))), jwtIdentity)
	})

	t.Run("JWT refusals answer the fixed status and body only", func(t *testing.T) {
		cases := []struct {
			name   string
			header map[string]string
		}{
			{"missing", nil},
			{"expired", testutil.Bearer(g.idp.Token(t, claims(func(c golangjwt.MapClaims) { c["exp"] = time.Now().Add(-time.Minute).Unix() })))},
			{"bad signature", testutil.Bearer(fakes.Sign(t, "RS256", fakes.NewSigner(t, "RS256"), "key-1", claims(nil)))},
			{"wrong audience", testutil.Bearer(g.idp.Token(t, claims(func(c golangjwt.MapClaims) { c["aud"] = []string{"another-api"} })))},
			{"not a token", testutil.Bearer(token[:len(token)/2])},
		}
		for _, c := range cases {
			t.Run(c.name, func(t *testing.T) {
				expectRefused(t, g, g.do(t, http.MethodGet, "/jwt/echo", testutil.SpoofAll(c.header)), http.StatusUnauthorized, unauthorized)
			})
		}
	})

	t.Run("the access log carries the reason of a refusal and none of an allowed request", func(t *testing.T) {
		cases := []struct {
			name, target string
			header       map[string]string
			status       float64
			reason       any
		}{
			{"missing token", "/jwt/echo", nil, http.StatusUnauthorized, "missing_credential"},
			{"blocked route", "/blocked/echo", testutil.Bearer(token), http.StatusForbidden, "route_blocked"},
			{"allowed", "/jwt/echo", testutil.Bearer(token), http.StatusOK, nil},
		}
		ids := make([]string, len(cases))
		for i, c := range cases {
			ids[i] = t.Name() + "/" + c.name
			g.doAs(t, ids[i], http.MethodGet, c.target, c.header)
		}
		entries := g.accessLog(t, ids)
		for i, c := range cases {
			if e := entries[ids[i]]; e["response_code"] != c.status || e["authz_reason"] != c.reason {
				t.Errorf("%s: access log %v, want response_code %v and authz_reason %v", c.name, e, c.status, c.reason)
			}
		}
	})

	apiKeyIdentity := map[string]string{"x-company-id": "example-company", "x-user-roles": "api.read,api.write"}
	t.Run("API key allowed from the header and the query", func(t *testing.T) {
		t.Run("header", func(t *testing.T) {
			expectBackend(t, g, g.do(t, http.MethodGet, "/api-key/echo", apiKeyHeaders("authorization", "Bearer valid-key")), apiKeyIdentity)
		})
		// With apiKey.stripQueryKey on, which is its default, the key does not go on to the backend.
		t.Run("query", func(t *testing.T) {
			expectBackend(t, g, g.do(t, http.MethodGet, "/api-key/echo?apiKey=valid-key", apiKeyHeaders()), apiKeyIdentity)
			if seen, _ := g.upstream.request(t.Name()); seen.target != "/api-key/echo" {
				t.Errorf("the backend got %s", seen.target)
			}
		})
		t.Run("with a user", func(t *testing.T) {
			header := apiKeyHeaders("authorization", "Bearer valid-key", "x-user-id", "user-2")
			expectBackend(t, g, g.do(t, http.MethodGet, "/api-key/echo", header), testutil.With(apiKeyIdentity, "x-user-id", "user-2"))
		})
	})

	t.Run("API key client copies of the identity headers are replaced or removed", func(t *testing.T) {
		header := apiKeyHeaders("authorization", "Bearer valid-key", "x-company-name", "spoofed", "x-company-domain", "spoofed",
			"x-user-roles", "spoofed", "x-service-id", "spoofed")
		expectBackend(t, g, g.do(t, http.MethodGet, "/api-key/echo", header), apiKeyIdentity)
	})

	t.Run("two different credentials are refused in each mode", func(t *testing.T) {
		other := g.idp.Token(t, claims(func(c golangjwt.MapClaims) { c["sub"] = "user-2" }))
		cases := []struct {
			name, target string
			header       map[string]string
		}{
			{"JWT", "/jwt/echo?token=" + other, testutil.Bearer(token)},
			{"API key", "/api-key/echo?apiKey=other-company-key", apiKeyHeaders("authorization", "Bearer valid-key")},
		}
		for _, c := range cases {
			t.Run(c.name, func(t *testing.T) {
				expectRefused(t, g, g.do(t, http.MethodGet, c.target, c.header), http.StatusUnauthorized, unauthorized)
			})
		}
	})

	t.Run("API key validator down answers 401 without reaching the backend", func(t *testing.T) {
		g.validator.SetStatus(http.StatusServiceUnavailable)
		t.Cleanup(func() { g.validator.SetStatus(0) })
		got := g.do(t, http.MethodGet, "/api-key/echo", apiKeyHeaders("authorization", "Bearer valid-key"))
		expectRefused(t, g, got, http.StatusUnauthorized, unauthorized)
	})

	t.Run("service stopped gives the proxy's fail-closed answer", func(t *testing.T) {
		if got := g.do(t, http.MethodGet, "/stopped/echo", testutil.Bearer(token)); got.status != http.StatusServiceUnavailable {
			t.Errorf("status %d, want the chart's statusOnError 503", got.status)
		}
		expectNotForwarded(t, g)
	})

	t.Run("service slower than the ext_authz timeout gives the proxy's timeout answer", func(t *testing.T) {
		start := time.Now()
		got := g.do(t, http.MethodGet, "/jwt/echo", testutil.With(testutil.Bearer(token), headerTestDelay, (envoyTimeout+2*time.Second).String()))
		if elapsed := time.Since(start); elapsed < envoyTimeout-timeoutTolerance || elapsed > envoyTimeout+time.Second {
			t.Errorf("answered after %s, want Envoy's ext_authz timeout of %s", elapsed, envoyTimeout)
		}
		if got.status != http.StatusServiceUnavailable {
			t.Errorf("status %d, want the chart's statusOnError 503", got.status)
		}
		expectNotForwarded(t, g)
	})

	t.Run("ticket mint and redeem upgrade a WebSocket once", func(t *testing.T) {
		minted := g.do(t, http.MethodPost, "/jwt/auth/ticket", testutil.With(testutil.Bearer(token), "origin", allowedOrigin))
		var answer struct {
			Ticket    string `json:"ticket"`
			ExpiresIn int    `json:"expires_in"`
		}
		if minted.status != http.StatusOK || json.Unmarshal([]byte(minted.body), &answer) != nil || answer.Ticket == "" || answer.ExpiresIn != 20 {
			t.Fatalf("mint answered %d %s", minted.status, minted.body)
		}
		expectNotForwarded(t, g)
		upgrade := map[string]string{
			"connection": "Upgrade", "upgrade": "websocket", "origin": allowedOrigin,
			"sec-websocket-key": "dGhlIHNhbXBsZSBub25jZQ==", "sec-websocket-version": "13",
		}
		t.Run("first redeem", func(t *testing.T) {
			got := g.do(t, http.MethodGet, "/jwt/graphql?ticket="+answer.Ticket, testutil.SpoofAll(upgrade))
			if got.status != http.StatusSwitchingProtocols {
				t.Fatalf("status %d %s, want 101", got.status, got.body)
			}
			seen, ok := g.upstream.request(t.Name())
			if !ok || seen.target != "/jwt/graphql" {
				t.Fatalf("the backend got %q, want the upgrade without the ticket", seen.target)
			}
			expectIdentity(t, seen.header, jwtIdentity)
		})
		t.Run("second redeem", func(t *testing.T) {
			expectRefused(t, g, g.do(t, http.MethodGet, "/jwt/graphql?ticket="+answer.Ticket, upgrade), http.StatusUnauthorized, unauthorized)
		})
		t.Run("redeem under an encoded name", func(t *testing.T) {
			again := g.do(t, http.MethodPost, "/jwt/auth/ticket", testutil.With(testutil.Bearer(token), "origin", allowedOrigin))
			if again.status != http.StatusOK || json.Unmarshal([]byte(again.body), &answer) != nil {
				t.Fatalf("mint answered %d %s", again.status, again.body)
			}
			got := g.do(t, http.MethodGet, "/jwt/graphql?q=1&%74icket="+answer.Ticket, upgrade)
			if got.status != http.StatusSwitchingProtocols {
				t.Fatalf("status %d %s, want 101", got.status, got.body)
			}
			if seen, ok := g.upstream.request(t.Name()); !ok || seen.target != "/jwt/graphql?q=1" {
				t.Fatalf("the backend got %q, want the upgrade without the ticket", seen.target)
			}
		})
	})

	t.Run("public route forwards without any identity", func(t *testing.T) {
		expectBackend(t, g, g.do(t, http.MethodGet, "/public/echo", testutil.SpoofAll(testutil.Bearer(token))), nil)
		if paths := g.checks.paths(t.Name()); !slices.Equal(paths, []string{"/public/echo"}) {
			t.Errorf("the service saw Checks for %v, want one for /public/echo", paths)
		}
	})

	// The service reads the mode from the route metadata the ext_authz filter sends, so each of these is its answer.
	for _, c := range []struct{ name, path string }{
		{"blocked route", "/blocked/echo"},
		{"misspelt mode", "/misspelt/echo"},
	} {
		t.Run(c.name+" is refused by the service", func(t *testing.T) {
			expectRefused(t, g, g.do(t, http.MethodGet, c.path, apiKeyHeaders("authorization", "Bearer "+token)), http.StatusForbidden, forbidden)
			if paths := g.checks.paths(t.Name()); !slices.Equal(paths, []string{c.path}) {
				t.Errorf("the service saw Checks for %v, want one for %s", paths, c.path)
			}
		})
	}

	// max_request_headers_kb counts every header, so the filler below the limit leaves room for the token and the rest.
	t.Run("headers up to the proxy limit reach the backend, larger ones are refused", func(t *testing.T) {
		t.Run("below", func(t *testing.T) {
			filler := strings.Repeat("f", 124<<10)
			expectBackend(t, g, g.do(t, http.MethodGet, "/jwt/echo", testutil.With(testutil.Bearer(token), "x-filler", filler)), jwtIdentity)
			if seen, _ := g.upstream.request(t.Name()); seen.header.Get("x-filler") != filler {
				t.Error("the backend did not get the large header intact")
			}
		})
		t.Run("above", func(t *testing.T) {
			got := g.do(t, http.MethodGet, "/jwt/echo", testutil.With(testutil.Bearer(token), "x-filler", strings.Repeat("f", 129<<10)))
			if got.status != http.StatusRequestHeaderFieldsTooLarge {
				t.Errorf("status %d, want 431", got.status)
			}
			expectNoCheck(t, g)
			expectNotForwarded(t, g)
		})
	})

	t.Run("methods and paths arrive at the service and the backend as Envoy normalises them", func(t *testing.T) {
		cases := []struct {
			name, method, target string
			status               int
			path                 string // what the service and the backend see; empty: neither is reached
		}{
			{"trailing slash", http.MethodGet, "/jwt/echo/", http.StatusOK, "/jwt/echo/"},
			{"dot segments", http.MethodGet, "/jwt/other/../echo", http.StatusOK, "/jwt/echo"},
			{"repeated slashes", http.MethodGet, "/jwt//echo", http.StatusOK, "/jwt/echo"},
			{"HEAD", http.MethodHead, "/jwt/echo", http.StatusOK, "/jwt/echo"},
			{"GET on the mint path goes to the backend", http.MethodGet, "/jwt/auth/ticket", http.StatusOK, "/jwt/auth/ticket"},
			{"encoded slash is redirected first", http.MethodGet, "/jwt/echo%2Fx", http.StatusTemporaryRedirect, ""},
			{"prefix without its separator matches no route", http.MethodGet, "/jwtx/echo", http.StatusNotFound, ""},
		}
		for _, c := range cases {
			t.Run(c.name, func(t *testing.T) {
				if got := g.do(t, c.method, c.target, testutil.Bearer(token)); got.status != c.status {
					t.Fatalf("status %d, want %d", got.status, c.status)
				}
				if c.path == "" {
					expectNoCheck(t, g)
					expectNotForwarded(t, g)
					return
				}
				paths := g.checks.paths(t.Name())
				seen, _ := g.upstream.request(t.Name())
				if !slices.Equal(paths, []string{c.path}) || seen.target != c.path || seen.method != c.method {
					t.Errorf("Checks %v, backend %s %s; want %s %s for both", paths, seen.method, seen.target, c.method, c.path)
				}
				expectIdentity(t, seen.header, jwtIdentity)
			})
		}
	})
}

const (
	unauthorized = `{"message":"Unauthorized"}`
	forbidden    = `{"message":"Forbidden"}`
)

// apiKeyHeaders are the headers of an API-key request for the example company, with the name and value pairs of kv.
func apiKeyHeaders(kv ...string) map[string]string {
	return testutil.With(map[string]string{"x-app-id": "example-app", "x-company-id": "example-company"}, kv...)
}

// expectBackend checks that the request went through and the backend got exactly the identity.
func expectBackend(t *testing.T, g *gateway, got answer, identity map[string]string) {
	t.Helper()
	if got.status != http.StatusOK {
		t.Fatalf("status %d %s, want 200", got.status, got.body)
	}
	seen, ok := g.upstream.request(t.Name())
	if !ok {
		t.Fatal("the request did not reach the backend")
	}
	expectIdentity(t, seen.header, identity)
}

// expectIdentity checks every vouched header: exactly one value as in identity, or absent.
func expectIdentity(t *testing.T, header http.Header, identity map[string]string) {
	t.Helper()
	for _, name := range vouchedHeaders {
		got := header.Values(name)
		want, set := identity[name]
		if (set && !slices.Equal(got, []string{want})) || (!set && len(got) > 0) {
			t.Errorf("the backend got %s %q, want %q", name, got, want)
		}
	}
}

// answerHeaders are the only headers a refusal may carry: the service's two, and what Envoy adds to every answer.
var answerHeaders = []string{"Content-Type", "Cache-Control", "Content-Length", "Date"}

// expectRefused checks a refusal: the fixed status and body, no other header, and nothing forwarded.
func expectRefused(t *testing.T, g *gateway, got answer, status int, body string) {
	t.Helper()
	if got.status != status || got.body != body {
		t.Errorf("answered %d %s, want %d %s", got.status, got.body, status, body)
	}
	if got.header.Get("Content-Type") != "application/json" || got.header.Get("Cache-Control") != "no-store" {
		t.Errorf("answer headers %v", got.header)
	}
	for name := range got.header {
		if !slices.Contains(answerHeaders, name) {
			t.Errorf("the refusal carries %s: %q", name, got.header.Values(name))
		}
	}
	expectNotForwarded(t, g)
}

func expectNoCheck(t *testing.T, g *gateway) {
	t.Helper()
	if paths := g.checks.paths(t.Name()); len(paths) > 0 {
		t.Errorf("the service saw Checks for %v, want none", paths)
	}
}

func expectNotForwarded(t *testing.T, g *gateway) {
	t.Helper()
	if seen, ok := g.upstream.request(t.Name()); ok {
		t.Errorf("the backend got %s %s", seen.method, seen.target)
	}
}

// TestEnvoyStripQueryKey runs the same requests against a gateway whose service has apiKey.stripQueryKey unset (so on),
// set to true and set to false, and checks the request target the backend gets: Envoy must apply the :path the service sets
// and the service must leave every other byte of the target as sent.
//
//nolint:paralleltest // One Envoy container each and shared fakes; the cases run in order.
func TestEnvoyStripQueryKey(t *testing.T) {
	for _, setting := range []string{"", "true", "false"} {
		t.Run("stripQueryKey "+cmp.Or(setting, "unset"), func(t *testing.T) {
			strip := stripQueryKeyOf(t, setting)
			if want := setting != "false"; strip != want {
				t.Fatalf("the service reads apiKey.stripQueryKey %t from %q, want %t", strip, setting, want)
			}
			g := startGateway(t, strip)
			token := g.idp.Token(t, claims(nil))
			apiKeyIdentity := map[string]string{"x-company-id": "example-company", "x-user-roles": "api.read,api.write"}
			cases := []struct {
				name, target string
				header       map[string]string
				stripped     string // the target the backend gets with the switch on
			}{
				{"key in the query", "/api-key/echo?apiKey=valid-key", apiKeyHeaders(), "/api-key/echo"},
				{
					"other parameters stay as sent", "/api-key/echo?q=a%20b+c&apiKey=valid-key&r=%2B%zz&apiKey=valid-key&s=",
					apiKeyHeaders(), "/api-key/echo?q=a%20b+c&r=%2B%zz&s=",
				},
				{"encoded name", "/api-key/echo?%61pi%4Bey=valid-key&q=1", apiKeyHeaders(), "/api-key/echo?q=1"},
				{
					"same key in the header and the query", "/api-key/echo?x=1&apiKey=valid-key",
					apiKeyHeaders("authorization", "Bearer valid-key"), "/api-key/echo?x=1",
				},
				{"key in the header leaves the target alone", "/api-key/echo?x=1&apikey=1", apiKeyHeaders("authorization", "Bearer valid-key"), ""},
			}
			for _, c := range cases {
				t.Run(c.name, func(t *testing.T) {
					expectBackend(t, g, g.do(t, http.MethodGet, c.target, c.header), apiKeyIdentity)
					want := c.target
					if strip && c.stripped != "" {
						want = c.stripped
					}
					if seen, _ := g.upstream.request(t.Name()); seen.target != want {
						t.Errorf("the backend got %s, want %s", seen.target, want)
					}
					if paths := g.checks.paths(t.Name()); !slices.Equal(paths, []string{c.target}) {
						t.Errorf("the service saw Checks for %v, want one for %s", paths, c.target)
					}
				})
			}
			t.Run("a refused key is answered as before", func(t *testing.T) {
				expectRefused(t, g, g.do(t, http.MethodGet, "/api-key/echo?apiKey=other-company-key", apiKeyHeaders()), http.StatusUnauthorized, unauthorized)
			})
			t.Run("JWT and public routes keep the parameter", func(t *testing.T) {
				for target, identity := range map[string]map[string]string{"/jwt/echo?apiKey=x&q=1": jwtIdentity, "/public/echo?apiKey=x&q=1": nil} {
					t.Run(target, func(t *testing.T) {
						expectBackend(t, g, g.do(t, http.MethodGet, target, testutil.Bearer(token)), identity)
						if seen, _ := g.upstream.request(t.Name()); seen.target != target {
							t.Errorf("the backend got %s, want %s", seen.target, target)
						}
					})
				}
			})
		})
	}
}
