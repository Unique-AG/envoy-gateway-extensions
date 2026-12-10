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

// publishedKey fetches the JWKS the way a gateway does and rebuilds the RSA key.
func publishedKey(t *testing.T, ts *httptest.Server) (*rsa.PublicKey, string) {
	t.Helper()
	resp, err := http.Get(ts.URL + "/oauth/v2/keys")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var doc struct {
		Keys []struct{ Use, Kty, Kid, Alg, N, E string }
	}
	if err := json.NewDecoder(resp.Body).Decode(&doc); err != nil || len(doc.Keys) != 1 {
		t.Fatalf("jwks: %v %+v", err, doc)
	}
	k := doc.Keys[0]
	if k.Kty != "RSA" || k.Use != "sig" || k.Alg != "RS256" || k.Kid == "" {
		t.Fatalf("jwk = %+v", k)
	}
	n, _ := base64.RawURLEncoding.DecodeString(k.N)
	e, _ := base64.RawURLEncoding.DecodeString(k.E)
	return &rsa.PublicKey{N: new(big.Int).SetBytes(n), E: int(new(big.Int).SetBytes(e).Int64())}, k.Kid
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
	if _, err := jwt.Parse(token, func(*jwt.Token) (any, error) { return srv.PublicKeyPEM(), nil },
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
