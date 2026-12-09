package idp

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/golang-jwt/jwt/v5"
)

// FuzzTokenEndpoint sends arbitrary bodies to POST /sandbox/token: the answer is 200 with a token that verifies
// against the published key, or 400; never a panic or a 500.
func FuzzTokenEndpoint(f *testing.F) {
	srv, err := New(Config{Issuer: testIssuer, ProjectID: DefaultProjectID})
	if err != nil {
		f.Fatal(err)
	}
	f.Add([]byte(`{}`))
	f.Add([]byte(`{"variant":"valid","sub":"u1","roles":["chat.admin"]}`))
	f.Add([]byte(`{"variant":"hs256-public-key"}`))
	f.Add([]byte(`{"exp":-1}`))
	f.Add([]byte(`{"variant":"nope"}`))
	f.Add([]byte(`not json`))
	f.Fuzz(func(t *testing.T, body []byte) {
		req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/sandbox/token", bytes.NewReader(body))
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		switch rec.Code {
		case http.StatusBadRequest:
			return
		case http.StatusOK:
		default:
			t.Fatalf("status %d for %q: %s", rec.Code, body, rec.Body)
		}
		var out TokenResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || out.Token == "" {
			t.Fatalf("200 without a token for %q: %s", body, rec.Body)
		}
		var sent TokenRequest
		// Decoded like the handler: the first JSON value counts, trailing data is ignored.
		_ = json.NewDecoder(bytes.NewReader(body)).Decode(&sent)
		if sent.Variant != "" && sent.Variant != VariantValid {
			return
		}
		// The default variant must verify with the published key and carry the requested subject.
		claims := jwt.MapClaims{}
		if _, err := jwt.ParseWithClaims(out.Token, claims, func(*jwt.Token) (any, error) { return &srv.key.PublicKey, nil },
			jwt.WithValidMethods([]string{"RS256"}), jwt.WithoutClaimsValidation()); err != nil {
			t.Fatalf("token for %q does not verify: %v", body, err)
		}
		if want := orDefault(sent.Sub, DefaultUserID); claims["sub"] != want {
			t.Fatalf("sub = %v, want %q", claims["sub"], want)
		}
	})
}
