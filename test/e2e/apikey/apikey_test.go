// Package apikey tests API-key authentication on the versioned routes
// (T-11 to T-13, T-55) and what the backend sees of the key in the query (T-53).
package apikey

import (
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"github.com/Unique-AG/envoy-gateway-extensions/test/e2e/internal/sandbox"
)

// keyCases runs the fixture keys through send, which places the key in the
// header or the query.
func keyCases(env *sandbox.Env, r *sandbox.Recorder, send func(key string, h http.Header) sandbox.Response) {
	resp := send(sandbox.APIKeyValid, sandbox.APIKeyHeader(""))
	echo, ok := resp.Echo()
	if resp.Status != http.StatusOK || !ok {
		r.Errorf("valid key: want 200 from the backend, got %d %s", resp.Status, sandbox.Snippet(resp.Body))
	} else {
		if got := echo.Values("x-user-roles"); len(got) != 1 || got[0] != sandbox.APIKeyRolesHeader {
			r.Errorf("valid key: x-user-roles %q, want %q", got, sandbox.APIKeyRolesHeader)
		}
		if got := echo.Header("x-company-id"); got != sandbox.APIKeyCompany {
			r.Errorf("valid key: x-company-id %q, want %q", got, sandbox.APIKeyCompany)
		}
		// Logged, not asserted: whether backends may receive the key is not part of the contract yet.
		r.Logf("valid key: backend saw the key in Authorization %t, in the query %t",
			strings.Contains(echo.Header("Authorization"), sandbox.APIKeyValid), strings.Contains(echo.RawQuery, sandbox.APIKeyValid))
	}
	// Only the key's roles may set x-user-roles: a key without usable roles must not leave the client's copy in place.
	for _, c := range []struct{ name, key string }{
		{"key without roles", sandbox.APIKeyNoRoles},
		{"key with unusable roles", sandbox.APIKeyUnusableRoles},
	} {
		resp := send(c.key, sandbox.SpoofHeaders(sandbox.APIKeyHeader(""), "x-user-roles"))
		echo, ok := resp.Echo()
		switch {
		case resp.Status != http.StatusOK || !ok:
			r.Errorf("%s: want 200 from the backend, got %d %s", c.name, resp.Status, sandbox.Snippet(resp.Body))
		case echo.Has("x-user-roles"):
			r.Errorf("%s: backend got x-user-roles %q, want none", c.name, echo.Values("x-user-roles"))
		}
	}
	// The validator answers 422 for a wrong key and 404 for an app without one; the gateway answers 401 for each.
	noKeyApp := sandbox.APIKeyHeader("")
	noKeyApp.Set("X-App-Id", sandbox.APIKeyAppWithoutKey)
	for _, c := range []struct {
		name, key string
		header    http.Header
	}{
		{"unknown key", sandbox.APIKeyUnknown, sandbox.APIKeyHeader("")},
		{"revoked key", sandbox.APIKeyRevoked, sandbox.APIKeyHeader("")},
		{"key of another company", sandbox.APIKeyOtherCompany, sandbox.APIKeyHeader("")},
		{"app without a key", sandbox.APIKeyValid, noKeyApp},
	} {
		sandbox.ExpectRejected(r, c.name, send(c.key, c.header), c.key, http.StatusUnauthorized)
	}
	noApp := sandbox.APIKeyHeader("")
	noApp.Del("X-App-Id")
	sandbox.ExpectRejected(r, "valid key without x-app-id", send(sandbox.APIKeyValid, noApp), sandbox.APIKeyValid, http.StatusUnauthorized)
	sandbox.ExpectRejected(r, "no key", env.MustDo(r, sandbox.Request{
		Host: env.Cfg.Hosts.Services, Path: sandbox.VersionedEchoPath + "/nokey", Header: sandbox.APIKeyHeader(""),
	}), "", http.StatusUnauthorized)
}

// T-11: Authorization: Bearer <api key> with x-app-id and x-company-id.
func TestT11APIKeyHeader(t *testing.T) {
	env := sandbox.Get(t)
	env.Run(t, "T-11", func(r *sandbox.Recorder) {
		keyCases(env, r, func(key string, h http.Header) sandbox.Response {
			h.Set("Authorization", "Bearer "+key)
			return env.MustDo(r, sandbox.Request{Host: env.Cfg.Hosts.Services, Path: sandbox.VersionedEchoPath + "/t11", Header: h})
		})
	})
}

// T-12: ?apiKey= works like the header.
func TestT12APIKeyQuery(t *testing.T) {
	env := sandbox.Get(t)
	env.Run(t, "T-12", func(r *sandbox.Recorder) {
		keyCases(env, r, func(key string, h http.Header) sandbox.Response {
			return env.MustDo(r, sandbox.Request{
				Host: env.Cfg.Hosts.Services,
				Path: sandbox.VersionedEchoPath + "/t12?apiKey=" + url.QueryEscape(key), Header: h,
			})
		})
	})
}

// T-13: the versioned route rewrites the path and x-api-version selects the
// second backend instance.
func TestT13VersionedRoutes(t *testing.T) {
	env := sandbox.Get(t)
	env.Run(t, "T-13", func(r *sandbox.Recorder) {
		req := func(version string) sandbox.Request {
			h := sandbox.APIKeyHeader(sandbox.APIKeyValid)
			if version != "" {
				h.Set(sandbox.APIVersionHeader, version)
			}
			return sandbox.Request{Host: env.Cfg.Hosts.Services, Path: sandbox.VersionedEchoPath + "/t13?q=1", Header: h}
		}
		v1 := env.MustEcho(r, req(""))
		if !strings.HasPrefix(v1.Instance, sandbox.EchoApp+"-") || strings.HasPrefix(v1.Instance, sandbox.EchoV2App+"-") {
			r.Errorf("without %s: served by %q, want %s", sandbox.APIVersionHeader, v1.Instance, sandbox.EchoApp)
		}
		if v1.Path != sandbox.VersionedPathAtApp+"/t13" || v1.RawQuery != "q=1" {
			r.Errorf("without %s: backend path %q query %q, want %s/t13 and q=1", sandbox.APIVersionHeader, v1.Path, v1.RawQuery, sandbox.VersionedPathAtApp)
		}
		v2 := env.MustEcho(r, req(sandbox.APIVersionV2))
		if !strings.HasPrefix(v2.Instance, sandbox.EchoV2App+"-") {
			r.Errorf("with %s: %s: served by %q, want %s", sandbox.APIVersionHeader, sandbox.APIVersionV2, v2.Instance, sandbox.EchoV2App)
		}
		if got := v2.Header(sandbox.APIVersionHeader); got != sandbox.APIVersionV2 {
			r.Errorf("%s at the backend %q, want %q", sandbox.APIVersionHeader, got, sandbox.APIVersionV2)
		}
		if v2.Path != sandbox.VersionedPathAtApp+"/t13" {
			r.Errorf("with %s: backend path %q, want %s/t13", sandbox.APIVersionHeader, v2.Path, sandbox.VersionedPathAtApp)
		}
	})
}

// T-53: the backend gets the apiKey query parameter exactly when the gateway is not set to remove it, and every other
// parameter as the client wrote it; a key in the header leaves the query alone. The sandbox starts with the key
// removed, so the removing variant runs by default and the forwarding one only when the sandbox was started with
// API_KEY_STRIP_QUERY=false.
func TestT53APIKeyQueryAtBackend(t *testing.T) {
	env := sandbox.Get(t)
	env.Run(t, "T-53", func(r *sandbox.Recorder) {
		if env.Cfg.APIKeyQueryStripped == "" {
			r.Skipf("GATEWAY_API_KEY_QUERY_STRIPPED is not set: this gateway cannot remove the key from the query and forwards it")
		}
		stripped := env.Cfg.APIKeyQueryStripped == "true"
		if stripped {
			r.Logf("the variant without the removal is not run: the gateway is set to remove the key (API_KEY_STRIP_QUERY=true)")
		} else {
			r.Logf("the variant with the removal is not run: the gateway is set to forward the key (API_KEY_STRIP_QUERY=false)")
		}
		// A combined module's default path reaches the primary, which cannot remove the key; the secondary is the
		// Envoy Gateway side that reads the setting.
		gw := env
		if env.Cfg.HasCapability(sandbox.CapabilityCoexistence) {
			if env.Cfg.Coexistence.SecondaryAddr == "" {
				r.Fatalf("E2E_CAPABILITIES %s needs GATEWAY_SECONDARY_ADDR", sandbox.CapabilityCoexistence)
			}
			gw = env.Direct(env.Cfg.Coexistence.SecondaryAddr)
		}
		others := "q=a%20b+c&r=%2B%zz&s="
		inQuery := "q=a%20b+c&apiKey=" + url.QueryEscape(sandbox.APIKeyValid) + "&r=%2B%zz&apiKey=" + url.QueryEscape(sandbox.APIKeyValid) + "&s="
		cases := []struct {
			name, query string
			header      http.Header
			want        string // the query at the backend with the key removed
		}{
			{"key in the query", inQuery, sandbox.APIKeyHeader(""), others},
			{"same key in the header and the query", inQuery, sandbox.APIKeyHeader(sandbox.APIKeyValid), others},
			{"key in the header", others, sandbox.APIKeyHeader(sandbox.APIKeyValid), others},
		}
		for i, c := range cases {
			echo := gw.MustEcho(r, sandbox.Request{
				Host: env.Cfg.Hosts.Services, Path: sandbox.VersionedEchoPath + "/t53-" + strconv.Itoa(i) + "?" + c.query, Header: c.header,
			})
			want := c.query
			if stripped {
				want = c.want
			}
			if echo.RawQuery != want {
				r.Errorf("%s: backend query %q, want %q (key removed: %t)", c.name, echo.RawQuery, want, stripped)
			}
		}
	})
}

// T-55: a valid key with an empty x-user-id, or with an identity header sent twice, is refused before the validator
// decides: the gateway forwards no identity it cannot name exactly.
func TestT55APIKeyAmbiguousIdentityRejected(t *testing.T) {
	env := sandbox.Get(t)
	env.Run(t, "T-55", func(r *sandbox.Recorder) {
		if !env.Cfg.StrictIdentity {
			r.Skipf("GATEWAY_STRICT_IDENTITY is not true: this gateway passes or fails an empty or repeated identity header")
		}
		emptyUser := sandbox.APIKeyHeader(sandbox.APIKeyValid)
		emptyUser.Set("X-User-Id", "")
		twoApps := sandbox.APIKeyHeader(sandbox.APIKeyValid)
		twoApps.Add("X-App-Id", sandbox.APIKeyApp)
		twoCompanies := sandbox.APIKeyHeader(sandbox.APIKeyValid)
		twoCompanies.Add("X-Company-Id", sandbox.APIKeyCompany)
		for _, c := range []struct {
			name   string
			header http.Header
		}{
			{"empty x-user-id", emptyUser},
			{"x-app-id twice", twoApps},
			{"x-company-id twice", twoCompanies},
		} {
			resp := env.MustDo(r, sandbox.Request{Host: env.Cfg.Hosts.Services, Path: sandbox.VersionedEchoPath + "/t55", Header: c.header})
			sandbox.ExpectRejected(r, c.name, resp, sandbox.APIKeyValid, http.StatusUnauthorized)
		}
	})
}
