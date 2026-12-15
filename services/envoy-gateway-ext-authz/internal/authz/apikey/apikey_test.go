package apikey

import (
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

func newFakeEnv(t *testing.T, withRepo bool) *fakeEnv {
	t.Helper()
	h := &fakeEnv{validator: fakes.NewAPIKeyValidator(t), metrics: metrics.New()}
	common := authz.Common{Metrics: h.metrics, Log: slog.New(slog.NewTextHandler(io.Discard, nil)), DependencyTimeout: 300 * time.Millisecond}
	o := Options{Common: common}
	if withRepo {
		c, err := NewClient(h.validator.URL(), "", common.DependencyTimeout, &http.Client{}, true)
		if err != nil {
			t.Fatal(err)
		}
		o.Client = c
	}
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
	h := newFakeEnv(t, true)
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
			h := newFakeEnv(t, true)
			c.setup(h)
			start := time.Now()
			testutil.ExpectRefused(t, testutil.Check(t, h.apiKey, apiKeyRequest("outage-key")), http.StatusForbidden, "outage-key")
			if took := time.Since(start); took > 2*time.Second {
				t.Errorf("refused after %s, want the dependency timeout", took)
			}
			if got := h.counter(t, "ext_authz_dependency_errors_total", map[string]string{"dependency": "api_key_validator"}); got != 1 {
				t.Errorf("API key validator errors %v, want 1", got)
			}
		})
	}
	t.Run("API key validator not configured", func(t *testing.T) {
		t.Parallel()
		h := newFakeEnv(t, false)
		testutil.ExpectRefused(t, testutil.Check(t, h.apiKey, apiKeyRequest("valid-key")), http.StatusForbidden, "valid-key")
	})
}

func TestMetrics(t *testing.T) {
	t.Parallel()
	h := newFakeEnv(t, true)
	testutil.Check(t, h.apiKey, apiKeyRequest("valid-key"))
	if got := h.counter(t, "ext_authz_decisions_total", map[string]string{"mode": "api_key", "outcome": "allowed"}); got != 1 {
		t.Errorf("api_key allowed = %v, want 1", got)
	}
	testutil.ExpectNoIdentityLabels(t, h.metrics.Handler())
}
