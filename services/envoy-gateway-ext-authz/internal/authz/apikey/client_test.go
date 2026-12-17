package apikey

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Unique-AG/envoy-gateway-extensions/services/envoy-gateway-ext-authz/internal/testutil/fakes"
)

// validKey is a fixture key of the fake API key validator.
const validKey = "valid-key"

func newClient(t *testing.T, url string, timeout time.Duration) *Client {
	t.Helper()
	c, err := NewClient(url, timeout, &http.Client{}, true)
	if err != nil {
		t.Fatalf("new client: %v", err)
	}
	return c
}

func TestValidate(t *testing.T) {
	t.Parallel()
	validator := fakes.NewAPIKeyValidator(t)
	cases := []struct {
		name      string
		key       string
		company   string
		wantErr   error
		wantRoles string
		unusable  bool
		noApp     bool // the app has no key
	}{
		{"valid key with roles", "valid-key", "example-company", nil, "api.read,api.write", false, false},
		{"key without roles", "no-roles-key", "example-company", nil, "", false, false},
		{"key with roles of an unusable shape", "unusable-roles-key", "example-company", nil, "", true, false},
		{"key with roles as a string", "string-roles-key", "example-company", nil, "api.read", false, false},
		{"unknown key", "unknown-key", "example-company", ErrRejected, "", false, false},
		{"app without a key", "valid-key", "example-company", ErrRejected, "", false, true},
		{"revoked key", "revoked-key", "example-company", ErrRejected, "", false, false},
		{"key of another company", "other-company-key", "example-company", ErrRejected, "", false, false},
		{"validator refuses the request as malformed", "valid-key", "", ErrRejected, "", false, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			app := "example-app"
			if c.noApp {
				app = fakes.AppWithoutKey
			}
			got, err := newClient(t, validator.URL()+"/", time.Second).Validate(t.Context(),
				Query{APIKey: c.key, CompanyID: c.company, AppID: app})
			if !errors.Is(err, c.wantErr) || (c.wantErr == nil && err != nil) {
				t.Fatalf("error %v, want %v", err, c.wantErr)
			}
			if got.Roles != c.wantRoles || got.RolesUnusable != c.unusable {
				t.Errorf("answer %+v, want roles %q unusable %t", got, c.wantRoles, c.unusable)
			}
			if err != nil && strings.Contains(err.Error(), c.key) {
				t.Errorf("error %q contains the key", err)
			}
		})
	}
}

func TestValidateRequest(t *testing.T) {
	t.Parallel()
	validator := fakes.NewAPIKeyValidator(t)
	_, err := newClient(t, validator.URL(), time.Second).Validate(t.Context(),
		Query{APIKey: validKey, CompanyID: "example-company", AppID: "example-app", UserID: "user & 1"})
	if err != nil {
		t.Fatal(err)
	}
	last := validator.Last()
	q := last.URL.Query()
	if q.Get("user-id") != "user & 1" || q.Get("app-id") != "example-app" || q.Get("company-id") != "example-company" {
		t.Errorf("query %q", last.URL.RawQuery)
	}
}

func TestValidateOutages(t *testing.T) {
	t.Parallel()
	query := Query{APIKey: validKey, CompanyID: "example-company", AppID: "example-app"}
	cases := []struct {
		name  string
		setup func(*fakes.APIKeyValidator)
	}{
		{"server error", func(r *fakes.APIKeyValidator) { r.SetStatus(http.StatusInternalServerError) }},
		{"bad gateway", func(r *fakes.APIKeyValidator) { r.SetStatus(http.StatusBadGateway) }},
		{"unavailable", func(r *fakes.APIKeyValidator) { r.SetStatus(http.StatusServiceUnavailable) }},
		{"stopped", func(r *fakes.APIKeyValidator) { r.Close() }},
		{"black-holed", func(r *fakes.APIKeyValidator) { r.SetDelay(5 * time.Second) }},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			validator := fakes.NewAPIKeyValidator(t)
			c.setup(validator)
			start := time.Now()
			_, err := newClient(t, validator.URL(), 200*time.Millisecond).Validate(t.Context(), query)
			if !errors.Is(err, ErrUnavailable) {
				t.Fatalf("error %v, want ErrUnavailable", err)
			}
			if strings.Contains(err.Error(), query.APIKey) {
				t.Errorf("error %q contains the key", err)
			}
			if took := time.Since(start); took > 2*time.Second {
				t.Errorf("took %s, want the 200 ms timeout", took)
			}
		})
	}
}

func TestValidateRejections(t *testing.T) {
	t.Parallel()
	query := Query{APIKey: validKey, CompanyID: "example-company", AppID: "example-app"}
	// Every answer but 200 below 500 refuses the key, as the Kong plugin does; the real validator answers 422 and 404.
	for _, status := range []int{
		http.StatusNoContent, http.StatusFound, http.StatusBadRequest, http.StatusUnauthorized, http.StatusForbidden,
		http.StatusNotFound, http.StatusMethodNotAllowed, http.StatusRequestTimeout, http.StatusGone,
		http.StatusUnprocessableEntity, http.StatusTooManyRequests,
	} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			t.Parallel()
			validator := fakes.NewAPIKeyValidator(t)
			validator.SetStatus(status)
			if _, err := newClient(t, validator.URL(), time.Second).Validate(t.Context(), query); !errors.Is(err, ErrRejected) {
				t.Fatalf("error %v, want ErrRejected", err)
			}
		})
	}
}

func TestValidateAnswerNotJSON(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("ok")) }))
	t.Cleanup(srv.Close)
	got, err := newClient(t, srv.URL, time.Second).Validate(t.Context(), Query{APIKey: "k", CompanyID: "c", AppID: "a"})
	if err != nil || got.Roles != "" || got.RolesUnusable {
		t.Fatalf("got %+v, %v; want an accepted key without roles", got, err)
	}
}

func TestNewClientBadURL(t *testing.T) {
	t.Parallel()
	if _, err := NewClient("http://[::1", time.Second, &http.Client{}, true); err == nil {
		t.Fatal("want an error for a malformed URL")
	}
}

func TestNewClientRefusesPlaintext(t *testing.T) {
	t.Parallel()
	if _, err := NewClient("http://api-key-validator.test", time.Second, &http.Client{}, false); err == nil {
		t.Fatal("an http URL was accepted without allowPlaintext")
	}
	if _, err := NewClient("https://api-key-validator.test", time.Second, &http.Client{}, false); err != nil {
		t.Fatalf("an https URL: %v", err)
	}
}

func TestFormatRoles(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name   string
		raw    string
		want   string
		usable bool
	}{
		{"missing", ``, "", true},
		{"null", `null`, "", true},
		{"empty array", `[]`, "", true},
		{"array", `["a","b.c"]`, "a,b.c", true},
		{"string", `"a,b"`, "a,b", true},
		{"empty string", `""`, "", true},
		{"object", `{"a":true}`, "", false},
		{"number", `3`, "", false},
		{"array with a number", `["a",1]`, "", false},
		{"array with an empty role", `["a",""]`, "", false},
		{"array with a comma", `["a,b"]`, "", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			got, usable := formatRoles(json.RawMessage(c.raw))
			if got != c.want || usable != c.usable {
				t.Errorf("got %q %t, want %q %t", got, usable, c.want, c.usable)
			}
		})
	}
}
