package apprepo

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestValidate(t *testing.T) {
	t.Parallel()
	srv, err := New()
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)

	cases := []struct {
		name, query string
		status      int
		roles       []string
	}{
		{"valid key", "company-id=sandbox-company&app-id=sandbox-app&api-key=sandbox-valid-key", 200, []string{"api.read", "api.write"}},
		{"valid key with user", "company-id=sandbox-company&app-id=sandbox-app&user-id=u1&api-key=sandbox-valid-key", 200, []string{"api.read", "api.write"}},
		{"revoked key", "company-id=sandbox-company&app-id=sandbox-app&api-key=sandbox-revoked-key", 401, nil},
		{"key of another company", "company-id=sandbox-company&app-id=sandbox-app&api-key=sandbox-other-company-key", 401, nil},
		{"other company's own key", "company-id=sandbox-other-company&app-id=sandbox-app&api-key=sandbox-other-company-key", 200, []string{"api.read"}},
		{"unknown key", "company-id=sandbox-company&app-id=sandbox-app&api-key=nope", 401, nil},
		{"missing api key", "company-id=sandbox-company&app-id=sandbox-app", 400, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			resp, err := http.Get(ts.URL + "/api-keys/validate?" + tc.query)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			if resp.StatusCode != tc.status {
				t.Fatalf("status %d, want %d", resp.StatusCode, tc.status)
			}
			if tc.status != 200 {
				return
			}
			var body struct{ Roles []string }
			if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
				t.Fatal(err)
			}
			if len(body.Roles) != len(tc.roles) || body.Roles[0] != tc.roles[0] {
				t.Errorf("roles %v, want %v", body.Roles, tc.roles)
			}
		})
	}
}
