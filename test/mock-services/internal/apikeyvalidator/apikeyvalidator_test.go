package apikeyvalidator

import (
	"bytes"
	"encoding/json"
	"io"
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
		answer      string // the 200 body, compacted
	}{
		{"valid key", "company-id=sandbox-company&app-id=sandbox-app&api-key=sandbox-valid-key", 200, `{"roles":["api.read","api.write"]}`},
		{"valid key with user", "company-id=sandbox-company&app-id=sandbox-app&user-id=u1&api-key=sandbox-valid-key", 200, `{"roles":["api.read","api.write"]}`},
		{"revoked key", "company-id=sandbox-company&app-id=sandbox-app&api-key=sandbox-revoked-key", 422, ""},
		{"key of another company", "company-id=sandbox-company&app-id=sandbox-app&api-key=sandbox-other-company-key", 422, ""},
		{"other company's own key", "company-id=sandbox-other-company&app-id=sandbox-app&api-key=sandbox-other-company-key", 200, `{"roles":["api.read"]}`},
		{"key without roles", "company-id=sandbox-company&app-id=sandbox-app&api-key=sandbox-no-roles-key", 200, `{}`},
		{"key with unusable roles", "company-id=sandbox-company&app-id=sandbox-app&api-key=sandbox-unusable-roles-key", 200, `{"roles":{"api.read":true}}`},
		{"unknown key", "company-id=sandbox-company&app-id=sandbox-app&api-key=nope", 422, ""},
		{"app without a key", "company-id=sandbox-company&app-id=sandbox-app-without-key&api-key=sandbox-valid-key", 404, ""},
		{"missing api key", "company-id=sandbox-company&app-id=sandbox-app", 400, ""},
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
			body, err := io.ReadAll(resp.Body)
			if err != nil {
				t.Fatal(err)
			}
			var got bytes.Buffer
			if err := json.Compact(&got, body); err != nil {
				t.Fatalf("answer %q: %v", body, err)
			}
			if got.String() != tc.answer {
				t.Errorf("answer %s, want %s", got.String(), tc.answer)
			}
		})
	}
}
