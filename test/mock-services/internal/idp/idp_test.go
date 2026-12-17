package idp

import (
	"bytes"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"errors"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

// testConfig stands in for the settings the command reads from MOCK_IDP_ variables.
var testConfig = Config{
	Issuer:        "https://id.mock.test",
	UnknownIssuer: "https://unknown-issuer.mock.test",
	ProjectID:     "100000000000000001",
}

func newTestServer(t *testing.T) (*Server, *httptest.Server) {
	t.Helper()
	srv, err := New(testConfig)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)
	return srv, ts
}

// publishedKey fetches the JWKS the way a gateway does in the cluster (naming the public host in Forwarded) and
// rebuilds the current RSA key, the first one listed.
func publishedKey(t *testing.T, ts *httptest.Server) (*rsa.PublicKey, string) {
	t.Helper()
	keys, kids := publishedKeys(t, ts)
	return keys[0], kids[0]
}

func publishedKeys(t *testing.T, ts *httptest.Server) ([]*rsa.PublicKey, []string) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, ts.URL+"/oauth/v2/keys", http.NoBody)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Forwarded", "host=id.mock.test")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var doc struct {
		Keys []struct{ Use, Kty, Kid, Alg, N, E string }
	}
	if err := json.NewDecoder(resp.Body).Decode(&doc); err != nil || len(doc.Keys) == 0 {
		t.Fatalf("jwks: %v %+v", err, doc)
	}
	keys := make([]*rsa.PublicKey, 0, len(doc.Keys))
	kids := make([]string, 0, len(doc.Keys))
	for _, k := range doc.Keys {
		if k.Kty != "RSA" || k.Use != "sig" || k.Alg != "RS256" || k.Kid == "" {
			t.Fatalf("jwk = %+v", k)
		}
		n, _ := base64.RawURLEncoding.DecodeString(k.N)
		e, _ := base64.RawURLEncoding.DecodeString(k.E)
		keys = append(keys, &rsa.PublicKey{N: new(big.Int).SetBytes(n), E: int(new(big.Int).SetBytes(e).Int64())})
		kids = append(kids, k.Kid)
	}
	return keys, kids
}

func mint(t *testing.T, ts *httptest.Server, req map[string]any) string {
	t.Helper()
	body, _ := json.Marshal(req)
	resp, err := http.Post(ts.URL+"/sandbox/token", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out struct{ Token string }
	if resp.StatusCode != 200 || json.NewDecoder(resp.Body).Decode(&out) != nil || out.Token == "" {
		t.Fatalf("mint %v: status %d", req, resp.StatusCode)
	}
	return out.Token
}

// verify is what the gateway does: RS256 only, the published key, the allowed issuer.
func verify(token string, key *rsa.PublicKey) (jwt.MapClaims, error) {
	claims := jwt.MapClaims{}
	_, err := jwt.ParseWithClaims(token, claims, func(*jwt.Token) (any, error) { return key, nil },
		jwt.WithValidMethods([]string{"RS256"}), jwt.WithIssuer(testConfig.Issuer), jwt.WithExpirationRequired())
	return claims, err
}

func TestValidTokenCarriesZitadelClaims(t *testing.T) {
	t.Parallel()
	_, ts := newTestServer(t)
	key, kid := publishedKey(t, ts)
	token := mint(t, ts, map[string]any{
		"variant": "valid", "sub": "u1", "companyId": "c1", "companyName": "Sandbox Co",
		"companyDomain": "sandbox.test", "roles": []string{"admin", "viewer"},
	})
	claims, err := verify(token, key)
	if err != nil {
		t.Fatal(err)
	}
	parsed, _, _ := jwt.NewParser().ParseUnverified(token, jwt.MapClaims{})
	if parsed.Header["kid"] != kid || parsed.Header["alg"] != "RS256" {
		t.Errorf("header = %v", parsed.Header)
	}
	if claims["sub"] != "u1" ||
		claims["urn:zitadel:iam:user:resourceowner:id"] != "c1" ||
		claims["urn:zitadel:iam:user:resourceowner:name"] != "Sandbox Co" ||
		claims["urn:zitadel:iam:user:resourceowner:primary_domain"] != "sandbox.test" {
		t.Errorf("claims = %v", claims)
	}
	roles, _ := claims["urn:zitadel:iam:org:project:"+testConfig.ProjectID+":roles"].(map[string]any)
	admin, _ := roles["admin"].(map[string]any)
	if len(roles) != 2 || admin["c1"] != "sandbox.test" {
		t.Errorf("roles claim = %v", claims["urn:zitadel:iam:org:project:"+testConfig.ProjectID+":roles"])
	}
}

func TestRolesOmittedMeansNoRolesClaim(t *testing.T) {
	t.Parallel()
	_, ts := newTestServer(t)
	key, _ := publishedKey(t, ts)
	for _, req := range []map[string]any{{}, {"roles": []string{}}} {
		claims, err := verify(mint(t, ts, req), key)
		if err != nil {
			t.Fatal(err)
		}
		if _, present := claims["urn:zitadel:iam:org:project:"+testConfig.ProjectID+":roles"]; present {
			t.Errorf("request %v produced a roles claim", req)
		}
		if claims["sub"] != DefaultUserID {
			t.Errorf("sub = %v, want default", claims["sub"])
		}
	}
}

func TestCustomExp(t *testing.T) {
	t.Parallel()
	_, ts := newTestServer(t)
	key, _ := publishedKey(t, ts)
	exp := time.Now().Add(30 * time.Second).Unix()
	claims, err := verify(mint(t, ts, map[string]any{"exp": exp}), key)
	if got, _ := claims["exp"].(float64); err != nil || int64(got) != exp {
		t.Errorf("exp %v err %v, want %d", claims["exp"], err, exp)
	}
	if _, err := verify(mint(t, ts, map[string]any{"exp": time.Now().Add(-time.Minute).Unix()}), key); !errors.Is(err, jwt.ErrTokenExpired) {
		t.Errorf("past exp: %v", err)
	}
}

func TestBrokenVariantsAreRejected(t *testing.T) {
	t.Parallel()
	srv, ts := newTestServer(t)
	key, _ := publishedKey(t, ts)
	cases := []struct {
		variant string
		wantErr error
	}{
		{VariantExpired, jwt.ErrTokenExpired},
		{VariantNotYetValid, jwt.ErrTokenNotValidYet},
		{VariantHS256, jwt.ErrTokenSignatureInvalid},
		{VariantUnknownKey, jwt.ErrTokenSignatureInvalid},
		{VariantUnknownIssuer, jwt.ErrTokenInvalidIssuer},
	}
	for _, tc := range cases {
		t.Run(tc.variant, func(t *testing.T) {
			t.Parallel()
			token := mint(t, ts, map[string]any{"variant": tc.variant})
			if _, err := verify(token, key); !errors.Is(err, tc.wantErr) {
				t.Errorf("verify error = %v, want %v", err, tc.wantErr)
			}
		})
	}

	// The HS256 token is the algorithm-confusion attack: it verifies with the
	// public key as shared secret, which a correct gateway must not allow.
	token := mint(t, ts, map[string]any{"variant": VariantHS256})
	if _, err := jwt.Parse(token, func(*jwt.Token) (any, error) { return srv.signing().pubPEM, nil },
		jwt.WithValidMethods([]string{"HS256"})); err != nil {
		t.Errorf("hs256 token does not verify with the public key: %v", err)
	}

	// The unknown-issuer token is correctly signed; only its issuer is wrong.
	issuerOnly := mint(t, ts, map[string]any{"variant": VariantUnknownIssuer})
	claims := jwt.MapClaims{}
	if _, err := jwt.ParseWithClaims(issuerOnly, claims, func(*jwt.Token) (any, error) { return key, nil }); err != nil || claims["iss"] != testConfig.UnknownIssuer {
		t.Errorf("unknown-issuer: iss %v err %v", claims["iss"], err)
	}
}

func TestNoCompanyVariant(t *testing.T) {
	t.Parallel()
	_, ts := newTestServer(t)
	key, _ := publishedKey(t, ts)
	claims, err := verify(mint(t, ts, map[string]any{"variant": VariantNoCompany}), key)
	if err != nil {
		t.Fatalf("no-company token does not verify: %v", err)
	}
	for name := range claims {
		if strings.HasPrefix(name, "urn:zitadel:iam:user:resourceowner:") {
			t.Errorf("no-company token carries %s", name)
		}
	}
	if claims["sub"] != DefaultUserID {
		t.Errorf("sub = %v, want %s", claims["sub"], DefaultUserID)
	}
}

func TestTokenEndpointErrors(t *testing.T) {
	t.Parallel()
	_, ts := newTestServer(t)
	resp, _ := http.Post(ts.URL+"/sandbox/token", "application/json", bytes.NewReader([]byte(`{"variant":"bogus"}`)))
	resp.Body.Close()
	if resp.StatusCode != 400 {
		t.Errorf("unknown variant: %d", resp.StatusCode)
	}
	resp, _ = http.Post(ts.URL+"/sandbox/token", "application/json", bytes.NewReader([]byte(`not json`)))
	resp.Body.Close()
	if resp.StatusCode != 400 {
		t.Errorf("bad JSON: %d", resp.StatusCode)
	}
	resp, _ = http.Get(ts.URL + "/sandbox/token")
	resp.Body.Close()
	if resp.StatusCode != 405 {
		t.Errorf("GET: %d", resp.StatusCode)
	}
	// An empty body mints the default valid token.
	resp, _ = http.Post(ts.URL+"/sandbox/token", "application/json", nil)
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Errorf("empty body: %d", resp.StatusCode)
	}
}

func TestDiscoveryDocument(t *testing.T) {
	t.Parallel()
	_, ts := newTestServer(t)
	resp, err := http.Get(ts.URL + "/.well-known/openid-configuration")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var doc map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&doc); err != nil {
		t.Fatal(err)
	}
	if doc["issuer"] != testConfig.Issuer || doc["jwks_uri"] != testConfig.Issuer+"/oauth/v2/keys" {
		t.Errorf("discovery = %v", doc)
	}
}

func TestJWKSIsStableAcrossRequests(t *testing.T) {
	t.Parallel()
	_, ts := newTestServer(t)
	k1, kid1 := publishedKey(t, ts)
	k2, kid2 := publishedKey(t, ts)
	if kid1 != kid2 || k1.N.Cmp(k2.N) != 0 {
		t.Error("JWKS changed between requests")
	}
}

func rotate(t *testing.T, ts *httptest.Server) string {
	t.Helper()
	resp, err := http.Post(ts.URL+"/sandbox/rotate-key", "application/json", http.NoBody)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out struct{ Kid string }
	if resp.StatusCode != http.StatusOK || json.NewDecoder(resp.Body).Decode(&out) != nil || out.Kid == "" {
		t.Fatalf("rotate: status %d", resp.StatusCode)
	}
	return out.Kid
}

func TestRotateKey(t *testing.T) {
	t.Parallel()
	_, ts := newTestServer(t)
	_, first := publishedKey(t, ts)
	before := mint(t, ts, nil)

	second := rotate(t, ts)
	keys, kids := publishedKeys(t, ts)
	if second == first || len(kids) != 2 || kids[0] != second || kids[1] != first {
		t.Fatalf("after one rotation: kids %v, want [%s %s]", kids, second, first)
	}
	after := mint(t, ts, nil)
	if parsed, _, err := jwt.NewParser().ParseUnverified(after, jwt.MapClaims{}); err != nil || parsed.Header["kid"] != second {
		t.Errorf("new token kid = %v, want %s", parsed.Header["kid"], second)
	}
	if _, err := verify(after, keys[0]); err != nil {
		t.Errorf("new token does not verify with the current key: %v", err)
	}
	if _, err := verify(before, keys[1]); err != nil {
		t.Errorf("token of the replaced key does not verify with it: %v", err)
	}

	third := rotate(t, ts)
	if _, kids := publishedKeys(t, ts); len(kids) != 2 || kids[0] != third || kids[1] != second {
		t.Errorf("after two rotations: kids %v, want [%s %s]", kids, third, second)
	}

	resp, err := http.Get(ts.URL + "/sandbox/rotate-key")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Errorf("GET rotate-key = %d, want 405", resp.StatusCode)
	}
}

func TestJWKSOnlyForTheInstanceHost(t *testing.T) {
	t.Parallel()
	srv, err := New(testConfig)
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name, host, forwarded string
		status                int
	}{
		{"in-cluster name without Forwarded", "zitadel.system:8080", "", http.StatusNotFound},
		{"Forwarded host", "zitadel.system:8080", "host=id.mock.test", http.StatusOK},
		{"Forwarded host quoted, with port and other pairs", "zitadel.system:8080", `for=10.0.0.1;host="ID.mock.test:443";proto=https`, http.StatusOK},
		{"Forwarded host of another instance", "id.mock.test", "host=other.mock.test", http.StatusNotFound},
		{"public Host through the gateway", "id.mock.test", "", http.StatusOK},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/oauth/v2/keys", http.NoBody)
			req.Host = tc.host
			if tc.forwarded != "" {
				req.Header.Set("Forwarded", tc.forwarded)
			}
			rec := httptest.NewRecorder()
			srv.ServeHTTP(rec, req)
			if rec.Code != tc.status {
				t.Errorf("status %d, want %d: %s", rec.Code, tc.status, rec.Body)
			}
		})
	}
}

func TestNewNeedsAnIssuerHost(t *testing.T) {
	t.Parallel()
	if _, err := New(Config{Issuer: "no-host"}); err == nil {
		t.Error("an issuer without host was accepted")
	}
}
