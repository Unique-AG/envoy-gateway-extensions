package fakes

import (
	"net/http"
	"testing"
	"time"
)

func get(t *testing.T, url string, header http.Header) int {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, url, http.NoBody)
	if err != nil {
		t.Fatal(err)
	}
	req.Header = header
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	return resp.StatusCode
}

func TestIdP(t *testing.T) {
	t.Parallel()
	p := NewIdP(t)
	if got := get(t, p.KeySetURL(), http.Header{}); got != http.StatusNotFound {
		t.Errorf("key set without the public host: %d, want 404", got)
	}
	if got := get(t, p.KeySetURL(), http.Header{"Forwarded": {"host=" + PublicHost}}); got != http.StatusOK {
		t.Errorf("key set: %d", got)
	}
	p.SetStatus(http.StatusTeapot)
	if got := get(t, p.KeySetURL(), http.Header{}); got != http.StatusTeapot {
		t.Errorf("status override: %d", got)
	}
	p.SetStatus(0)
	p.SetDelay(10 * time.Millisecond)
	p.Rotate(t)
	if p.Token(t, Claims("u")) == "" || p.Requests() != 3 || p.PrivateKey() == nil {
		t.Error("token, request count or key missing")
	}
}

func TestIdPKeyTypes(t *testing.T) {
	t.Parallel()
	p := NewIdPFor(t, "ES384")
	rsaKid := p.AddKey(t, "RS512")
	p.Rotate(t)
	if p.Token(t, Claims("u")) == "" || p.TokenWith(t, rsaKid, Claims("u")) == "" || p.UnpublishedToken(t, Claims("u")) == "" {
		t.Error("token missing")
	}
	if jwk := JWK("k", "ES384", p.PrivateKey()); jwk["kty"] != "EC" || jwk["crv"] != "P-384" || len(jwk["x"]) != len(jwk["y"]) {
		t.Errorf("EC key published as %v", jwk)
	}
}

func TestAPIKeyValidator(t *testing.T) {
	t.Parallel()
	a := NewAPIKeyValidator(t)
	if got := get(t, a.URL()+"/other", http.Header{}); got != http.StatusNotFound {
		t.Errorf("unknown path: %d", got)
	}
	if got := get(t, a.URL()+"/api-keys/validate?company-id=example-company&app-id=a&api-key=no-roles-key", http.Header{}); got != http.StatusOK {
		t.Errorf("key without roles: %d", got)
	}
	a.SetDelay(time.Millisecond)
	if got := get(t, a.URL()+"/api-keys/validate", http.Header{}); got != http.StatusBadRequest || a.Last() == nil {
		t.Errorf("missing parameters: %d", got)
	}
}

func TestStore(t *testing.T) {
	t.Parallel()
	s := NewStore(nil)
	ctx := t.Context()
	if ok, _ := s.Put(ctx, "k", "v", time.Minute); !ok {
		t.Fatal("first put")
	}
	if ok, _ := s.Put(ctx, "k", "w", time.Minute); ok {
		t.Error("second put of a live key")
	}
	if v, ok := s.Get("k"); !ok || v != "v" || len(s.Keys()) != 1 {
		t.Error("get")
	}
	if v, ok, _ := s.Take(ctx, "k"); !ok || v != "v" {
		t.Error("take")
	}
	s.SetFail(true)
	if _, err := s.Put(ctx, "k", "v", time.Minute); err == nil {
		t.Error("failing put")
	}
	if _, _, err := s.Take(ctx, "k"); err == nil {
		t.Error("failing take")
	}
}
