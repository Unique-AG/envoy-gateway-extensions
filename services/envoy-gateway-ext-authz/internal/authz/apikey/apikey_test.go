package apikey

import (
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"testing"
	"time"

	authv3 "github.com/envoyproxy/go-control-plane/envoy/service/auth/v3"

	"github.com/Unique-AG/envoy-gateway-extensions/services/envoy-gateway-ext-authz/internal/authz"
	"github.com/Unique-AG/envoy-gateway-extensions/services/envoy-gateway-ext-authz/internal/metrics"
	"github.com/Unique-AG/envoy-gateway-extensions/services/envoy-gateway-ext-authz/internal/testutil"
	"github.com/Unique-AG/envoy-gateway-extensions/services/envoy-gateway-ext-authz/internal/testutil/fakes"
)

const versionedPath = "/public/example-api/echo/t"

type req = testutil.HTTPRequest

// fakeEnv runs the real API-key server behind in-memory gRPC, with a fake API key validator.
type fakeEnv struct {
	validator *fakes.APIKeyValidator
	metrics   *metrics.Metrics
	apiKey    authv3.AuthorizationClient
}

func newFakeEnv(t *testing.T) *fakeEnv {
	t.Helper()
	return newFakeEnvWith(t, Options{})
}

// newFakeEnvWith is newFakeEnv with the options o, to which it adds the common settings and the validator client.
func newFakeEnvWith(t *testing.T, o Options) *fakeEnv {
	t.Helper()
	h := &fakeEnv{validator: fakes.NewAPIKeyValidator(t), metrics: metrics.New()}
	common := authz.Common{Metrics: h.metrics, Log: slog.New(slog.NewTextHandler(io.Discard, nil)), DependencyTimeout: 300 * time.Millisecond}
	o.Common = common
	c, err := NewClient(h.validator.URL(), common.DependencyTimeout, &http.Client{}, true)
	if err != nil {
		t.Fatal(err)
	}
	o.Client = c
	h.apiKey = testutil.ServeInMemory(t, authz.NewServer(authz.ModeAPIKey, common, New(o)))
	return h
}

func (h *fakeEnv) counter(t *testing.T, name string, labels map[string]string) float64 {
	t.Helper()
	return testutil.Counter(t, h.metrics.Handler(), name, labels)
}

func apiKeyRequest(key string) req {
	return req{Path: versionedPath, Headers: map[string]string{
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
		{"valid key in ?apiKey=", req{Path: versionedPath + "?apiKey=valid-key", Headers: map[string]string{
			"x-app-id": "example-app", "x-company-id": "example-company",
		}}, map[string]string{"x-company-id": "example-company", "x-user-roles": "api.read,api.write"}},
		{
			"user passed through",
			req{Path: versionedPath, Headers: testutil.With(apiKeyRequest("valid-key").Headers, "x-user-id", "user-7")},
			map[string]string{"x-company-id": "example-company", "x-user-id": "user-7", "x-user-roles": "api.read,api.write"},
		},
		{"spoofed headers dropped for a key without roles", req{Path: versionedPath, Headers: testutil.With(testutil.SpoofAll(apiKeyRequest("no-roles-key").Headers),
			"x-company-id", "example-company")}, map[string]string{"x-company-id": "example-company", "x-user-id": "spoofed"}},
		{
			"spoofed roles dropped for unusable roles",
			req{Path: versionedPath, Headers: testutil.With(apiKeyRequest("unusable-roles-key").Headers, "x-user-roles", "spoofed")},
			map[string]string{"x-company-id": "example-company"},
		},
	}
	for _, c := range allowed {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			testutil.ExpectAllowed(t, testutil.Check(t, h.apiKey, c.r), c.set)
		})
	}
	noApp := apiKeyRequest("valid-key")
	delete(noApp.Headers, "x-app-id")
	refused := []struct {
		name, key string
		r         req
	}{
		{"unknown key", "unknown-key", apiKeyRequest("unknown-key")},
		{"revoked key", "revoked-key", apiKeyRequest("revoked-key")},
		{"key of another company", "other-company-key", apiKeyRequest("other-company-key")},
		{"valid key without x-app-id", "valid-key", noApp},
		{"no key", "", req{Path: versionedPath, Headers: map[string]string{"x-app-id": "a", "x-company-id": "c"}}},
		{"two keys", "valid-key", req{Path: versionedPath + "?apiKey=other", Headers: apiKeyRequest("valid-key").Headers}},
		{"two companies", "valid-key", req{Path: versionedPath, Headers: testutil.With(apiKeyRequest("valid-key").Headers, "x-company-id", "a,b")}},
		{"empty user", "valid-key", req{Path: versionedPath, Headers: testutil.With(apiKeyRequest("valid-key").Headers, "x-user-id", "")}},
	}
	for _, c := range refused {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			testutil.ExpectRefused(t, testutil.Check(t, h.apiKey, c.r), http.StatusUnauthorized, c.key)
		})
	}
}

func TestStripQueryKey(t *testing.T) {
	t.Parallel()
	headers := apiKeyRequest("valid-key").Headers
	queryOnly := map[string]string{"x-app-id": "example-app", "x-company-id": "example-company"}
	cases := []struct {
		name string
		r    req
		want string // the :path the answer sets; empty: none
	}{
		{"key in the query", req{Path: versionedPath + "?apiKey=valid-key", Headers: queryOnly}, versionedPath},
		{"other parameters stay as sent", req{Path: versionedPath + "?q=a%20b&apiKey=valid-key&r=%zz", Headers: queryOnly}, versionedPath + "?q=a%20b&r=%zz"},
		{"same key in the header and the query", req{Path: versionedPath + "?x=1&apiKey=valid-key", Headers: headers}, versionedPath + "?x=1"},
		{"key in the header only", req{Path: versionedPath + "?x=1", Headers: headers}, ""},
		{"key in the header, no query", req{Path: versionedPath, Headers: headers}, ""},
		{"similar parameter names stay", req{Path: versionedPath + "?apiKeyX=1&apikey=2", Headers: headers}, ""},
	}
	for _, strip := range []bool{true, false} {
		h := newFakeEnvWith(t, Options{StripQueryKey: strip})
		for _, c := range cases {
			t.Run(fmt.Sprintf("strip %t, %s", strip, c.name), func(t *testing.T) {
				t.Parallel()
				got := testutil.Check(t, h.apiKey, c.r)
				if !got.Allowed {
					t.Fatalf("refused with %d %s", got.Status, got.Body)
				}
				want := c.want
				if !strip {
					want = ""
				}
				if got.Path != want {
					t.Errorf("path set to %q, want %q", got.Path, want)
				}
			})
		}
	}
	t.Run("refusals do not carry the path", func(t *testing.T) {
		t.Parallel()
		h := newFakeEnvWith(t, Options{StripQueryKey: true})
		got := testutil.Check(t, h.apiKey, req{Path: versionedPath + "?apiKey=unknown-key", Headers: queryOnly})
		testutil.ExpectRefused(t, got, http.StatusUnauthorized, "unknown-key")
		two := testutil.Check(t, h.apiKey, req{Path: versionedPath + "?apiKey=other", Headers: headers})
		testutil.ExpectRefused(t, two, http.StatusUnauthorized, "valid-key")
	})
}

func TestAPIKeyOutages(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name  string
		setup func(*fakeEnv)
	}{
		{"API key validator stopped", func(h *fakeEnv) { h.validator.Close() }},
		{"API key validator black-holed", func(h *fakeEnv) { h.validator.SetDelay(5 * time.Second) }},
		{"API key validator failing", func(h *fakeEnv) { h.validator.SetStatus(http.StatusServiceUnavailable) }},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			h := newFakeEnv(t)
			c.setup(h)
			start := time.Now()
			// 401 like the Kong plugin, which refuses a key it could not check like a wrong one.
			testutil.ExpectRefused(t, testutil.Check(t, h.apiKey, apiKeyRequest("outage-key")), http.StatusUnauthorized, "outage-key")
			if took := time.Since(start); took > 2*time.Second {
				t.Errorf("refused after %s, want the dependency timeout", took)
			}
			if got := h.counter(t, "ext_authz_dependency_errors_total", map[string]string{"dependency": "api_key_validator"}); got != 1 {
				t.Errorf("API key validator errors %v, want 1", got)
			}
		})
	}
}

// TestAPIKeyValidatorRefusals covers the real validator's answers for a wrong key (422) and an app without a key (404),
// and a status no validator should answer: each refuses the key, counted as a denial and not as a dependency error.
func TestAPIKeyValidatorRefusals(t *testing.T) {
	t.Parallel()
	appWithoutKey := apiKeyRequest("valid-key")
	appWithoutKey.Headers["x-app-id"] = fakes.AppWithoutKey
	cases := []struct {
		name  string
		setup func(*fakeEnv)
		r     req
	}{
		{"wrong key", func(*fakeEnv) {}, apiKeyRequest("unknown-key")},
		{"app without a key", func(*fakeEnv) {}, appWithoutKey},
		{"bad request", func(h *fakeEnv) { h.validator.SetStatus(http.StatusBadRequest) }, apiKeyRequest("valid-key")},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			h := newFakeEnv(t)
			c.setup(h)
			testutil.ExpectRefused(t, testutil.Check(t, h.apiKey, c.r), http.StatusUnauthorized, "")
			if got := h.counter(t, "ext_authz_dependency_errors_total", map[string]string{"dependency": "api_key_validator"}); got != 0 {
				t.Errorf("API key validator errors %v, want 0", got)
			}
			if got := h.counter(t, "ext_authz_denials_total", map[string]string{"mode": "api_key", "reason": "api_key_rejected"}); got != 1 {
				t.Errorf("api_key_rejected denials %v, want 1", got)
			}
		})
	}
}

func TestMetrics(t *testing.T) {
	t.Parallel()
	h := newFakeEnv(t)
	testutil.Check(t, h.apiKey, apiKeyRequest("valid-key"))
	if got := h.counter(t, "ext_authz_decisions_total", map[string]string{"mode": "api_key", "outcome": "allowed"}); got != 1 {
		t.Errorf("api_key allowed = %v, want 1", got)
	}
	testutil.ExpectNoIdentityLabels(t, h.metrics.Handler())
}
