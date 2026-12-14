package apprepo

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

// validKey is a fixture key of the fake app repository.
const validKey = "sandbox-valid-key"

func newClient(t *testing.T, url, token string, timeout time.Duration) *Client {
	t.Helper()
	c, err := New(url, token, timeout, &http.Client{}, true)
	if err != nil {
		t.Fatalf("new client: %v", err)
	}
	return c
}

func TestValidate(t *testing.T) {
	t.Parallel()
	repo := fakes.NewAppRepo(t)
	cases := []struct {
		name      string
		key       string
		company   string
		wantErr   error
		wantRoles string
		unusable  bool
	}{
		{"valid key with roles", "sandbox-valid-key", "sandbox-company", nil, "api.read,api.write", false},
		{"key without roles", "sandbox-no-roles-key", "sandbox-company", nil, "", false},
		{"key with roles of an unusable shape", "sandbox-unusable-roles-key", "sandbox-company", nil, "", true},
		{"key with roles as a string", "sandbox-string-roles-key", "sandbox-company", nil, "api.read", false},
		{"unknown key", "sandbox-unknown-key", "sandbox-company", ErrRejected, "", false},
		{"revoked key", "sandbox-revoked-key", "sandbox-company", ErrRejected, "", false},
		{"key of another company", "sandbox-other-company-key", "sandbox-company", ErrRejected, "", false},
		{"missing company", "sandbox-valid-key", "", ErrRejected, "", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			got, err := newClient(t, repo.URL()+"/", "", time.Second).Validate(t.Context(),
				Query{APIKey: c.key, CompanyID: c.company, AppID: "sandbox-app"})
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
	repo := fakes.NewAppRepo(t)
	_, err := newClient(t, repo.URL(), "repo-token", time.Second).Validate(t.Context(),
		Query{APIKey: validKey, CompanyID: "sandbox-company", AppID: "sandbox-app", UserID: "user & 1"})
	if err != nil {
		t.Fatal(err)
	}
	last := repo.Last()
	q := last.URL.Query()
	if q.Get("user-id") != "user & 1" || q.Get("app-id") != "sandbox-app" || q.Get("company-id") != "sandbox-company" {
		t.Errorf("query %q", last.URL.RawQuery)
	}
	if got := last.Header.Get("Authorization"); got != "Bearer repo-token" {
		t.Errorf("Authorization %q, want the configured token", got)
	}
}

func TestValidateOutages(t *testing.T) {
	t.Parallel()
	query := Query{APIKey: validKey, CompanyID: "sandbox-company", AppID: "sandbox-app"}
	cases := []struct {
		name  string
		setup func(*fakes.AppRepo)
	}{
		{"server error", func(r *fakes.AppRepo) { r.SetStatus(http.StatusInternalServerError) }},
		{"rate limited", func(r *fakes.AppRepo) { r.SetStatus(http.StatusTooManyRequests) }},
		{"request timeout", func(r *fakes.AppRepo) { r.SetStatus(http.StatusRequestTimeout) }},
		{"redirect", func(r *fakes.AppRepo) { r.SetStatus(http.StatusFound) }},
		{"stopped", func(r *fakes.AppRepo) { r.Close() }},
		{"black-holed", func(r *fakes.AppRepo) { r.SetDelay(5 * time.Second) }},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			repo := fakes.NewAppRepo(t)
			c.setup(repo)
			start := time.Now()
			_, err := newClient(t, repo.URL(), "", 200*time.Millisecond).Validate(t.Context(), query)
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

func TestValidateAnswerNotJSON(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("ok")) }))
	t.Cleanup(srv.Close)
	got, err := newClient(t, srv.URL, "", time.Second).Validate(t.Context(), Query{APIKey: "k", CompanyID: "c", AppID: "a"})
	if err != nil || got.Roles != "" || got.RolesUnusable {
		t.Fatalf("got %+v, %v; want an accepted key without roles", got, err)
	}
}

func TestNewBadURL(t *testing.T) {
	t.Parallel()
	if _, err := New("http://[::1", "", time.Second, &http.Client{}, true); err == nil {
		t.Fatal("want an error for a malformed URL")
	}
}

func TestNewRefusesPlaintext(t *testing.T) {
	t.Parallel()
	if _, err := New("http://app-repository.test", "", time.Second, &http.Client{}, false); err == nil {
		t.Fatal("an http URL was accepted without allowPlaintext")
	}
	if _, err := New("https://app-repository.test", "", time.Second, &http.Client{}, false); err != nil {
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
