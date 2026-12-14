package backend

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

// FuzzEchoSetHeader feeds arbitrary ?set-header= values to /echo: a Name:Value with a non-empty name is added to the
// answer (a Content-Type is replaced by the JSON one), anything else is a 400; never a panic.
func FuzzEchoSetHeader(f *testing.F) {
	srv := New(Config{Instance: "fuzz", UploadLimit: 1024})
	for _, seed := range []string{"X-Test:1", " X-Spaced : v ", "no-colon", ":empty-name", "X-Empty:", "a:b:c", "\x00:\n", "Content-Type:text/plain"} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, spec string) {
		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/echo/x?set-header="+url.QueryEscape(spec), http.NoBody)
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		name, value, ok := strings.Cut(spec, ":")
		name = strings.TrimSpace(name)
		if !ok || name == "" {
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("set-header=%q: status %d, want 400", spec, rec.Code)
			}
			return
		}
		if rec.Code != http.StatusOK {
			t.Fatalf("set-header=%q: status %d, want 200", spec, rec.Code)
		}
		want := strings.TrimSpace(value)
		if http.CanonicalHeaderKey(name) == "Content-Type" {
			want = "application/json" // the JSON answer sets its own Content-Type
		}
		if got := rec.Header().Values(name); len(got) == 0 || got[len(got)-1] != want {
			t.Fatalf("set-header=%q: header %q = %q, want %q last", spec, name, got, want)
		}
	})
}

// FuzzIdentityRoles parses arbitrary x-user-roles values: every role is non-empty and trimmed, and there are never
// more roles than comma-separated parts.
func FuzzIdentityRoles(f *testing.F) {
	for _, seed := range []string{"", "a", "a,b", " a , b ", ",,", "a,,b,", "\t,x\t"} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, header string) {
		req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/graphql", http.NoBody)
		req.Header["X-User-Roles"] = []string{header}
		roles := identityFrom(req).Roles
		if roles == nil {
			t.Fatal("roles is nil, want an empty list so the JSON answer is []")
		}
		if len(roles) > strings.Count(header, ",")+1 {
			t.Fatalf("%q gave %d roles", header, len(roles))
		}
		for _, role := range roles {
			if role == "" || role != strings.TrimSpace(role) {
				t.Fatalf("%q gave role %q", header, role)
			}
		}
	})
}
