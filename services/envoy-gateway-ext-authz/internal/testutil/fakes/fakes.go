// Package fakes stands in for the service's dependencies in tests: an identity provider with a key set, the API
// key validator and the ticket store. Only test code imports it.
package fakes

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"math/big"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

// Claims of the identity provider's tokens, as the service reads them.
const (
	ClaimCompanyID     = "urn:zitadel:iam:user:resourceowner:id"
	ClaimCompanyName   = "urn:zitadel:iam:user:resourceowner:name"
	ClaimCompanyDomain = "urn:zitadel:iam:user:resourceowner:primary_domain"
	ProjectID          = "000000000000000001"
	RolesClaim         = "urn:zitadel:iam:org:project:" + ProjectID + ":roles"
	Issuer             = "https://idp.example.test"
	PublicHost         = "idp.example.test"
)

type signingKey struct {
	kid, alg string
	key      crypto.Signer // *rsa.PrivateKey or *ecdsa.PrivateKey
}

// curves are the curves of the ES algorithms.
var curves = map[string]func() elliptic.Curve{"ES256": elliptic.P256, "ES384": elliptic.P384, "ES512": elliptic.P521}

// IdP publishes a key set and signs tokens; its key set answers only requests that name PublicHost in Forwarded.
type IdP struct {
	server   *httptest.Server
	mu       sync.Mutex
	keys     []signingKey // published, the signing key first
	status   atomic.Int64 // non-zero: the answer of every key-set request
	delay    atomic.Int64 // nanoseconds before answering
	requests atomic.Int64
}

// NewIdP starts an identity provider with one RS256 key; it stops with the test.
func NewIdP(tb testing.TB) *IdP {
	tb.Helper()
	return NewIdPFor(tb, "RS256")
}

// NewIdPFor starts an identity provider that signs with one key of alg, an RS or ES algorithm; it stops with the test.
func NewIdPFor(tb testing.TB, alg string) *IdP {
	tb.Helper()
	p := &IdP{}
	p.keys = []signingKey{{kid: "key-1", alg: alg, key: NewSigner(tb, alg)}}
	p.server = httptest.NewServer(http.HandlerFunc(p.serve))
	tb.Cleanup(p.server.Close)
	return p
}

// NewSigner generates a private key for alg: RSA of 2048 bits for an RS algorithm, the curve of an ES algorithm.
func NewSigner(tb testing.TB, alg string) crypto.Signer {
	tb.Helper()
	var (
		key crypto.Signer
		err error
	)
	if curve, ok := curves[alg]; ok {
		key, err = ecdsa.GenerateKey(curve(), rand.Reader)
	} else {
		key, err = rsa.GenerateKey(rand.Reader, 2048)
	}
	if err != nil {
		tb.Fatalf("generate a %s key: %v", alg, err)
	}
	return key
}

func (p *IdP) serve(w http.ResponseWriter, r *http.Request) {
	p.requests.Add(1)
	if d := time.Duration(p.delay.Load()); d > 0 {
		select {
		case <-time.After(d):
		case <-r.Context().Done():
			return
		}
	}
	if s := p.status.Load(); s != 0 {
		w.WriteHeader(int(s))
		return
	}
	if r.Header.Get("Forwarded") != "host="+PublicHost {
		http.NotFound(w, r)
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	var doc struct {
		Keys []map[string]string `json:"keys"`
	}
	for _, k := range p.keys {
		doc.Keys = append(doc.Keys, JWK(k.kid, k.alg, k.key))
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(doc)
}

// JWK is the published form of the public half of key, naming kid and alg.
func JWK(kid, alg string, key crypto.Signer) map[string]string {
	b64 := base64.RawURLEncoding.EncodeToString
	jwk := map[string]string{"kid": kid, "use": "sig", "alg": alg}
	switch key := key.(type) {
	case *rsa.PrivateKey:
		jwk["kty"], jwk["n"], jwk["e"] = "RSA", b64(key.N.Bytes()), b64(big.NewInt(int64(key.E)).Bytes())
	case *ecdsa.PrivateKey:
		point, _ := key.PublicKey.Bytes() // uncompressed: 0x04, then x and y of equal size
		size := (len(point) - 1) / 2
		jwk["kty"], jwk["crv"] = "EC", key.Curve.Params().Name
		jwk["x"], jwk["y"] = b64(point[1:1+size]), b64(point[1+size:])
	}
	return jwk
}

// KeySetURL is the URL of the key set.
func (p *IdP) KeySetURL() string { return p.server.URL + "/oauth/v2/keys" }

// InProcessClient answers the key-set requests in the calling goroutine, without the loopback network.
func (p *IdP) InProcessClient() *http.Client { return inProcessClient(http.HandlerFunc(p.serve)) }

// inProcessClient sends every request to h, whatever its host, so a benchmark measures the service and not the
// loopback network.
func inProcessClient(h http.Handler) *http.Client {
	return &http.Client{Transport: handlerTransport{h}}
}

type handlerTransport struct{ h http.Handler }

func (t handlerTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	rec := httptest.NewRecorder()
	t.h.ServeHTTP(rec, r)
	return rec.Result(), nil
}

// Requests counts the key-set requests so far.
func (p *IdP) Requests() int { return int(p.requests.Load()) }

// SetStatus makes every key-set request answer status; 0 restores the key set.
func (p *IdP) SetStatus(status int) { p.status.Store(int64(status)) }

// SetDelay holds every key-set request for d before it answers.
func (p *IdP) SetDelay(d time.Duration) { p.delay.Store(int64(d)) }

// Rotate signs with a new key of the same algorithm from now on and keeps the replaced one published.
func (p *IdP) Rotate(tb testing.TB) {
	tb.Helper()
	p.mu.Lock()
	defer p.mu.Unlock()
	alg := p.keys[0].alg
	next := signingKey{kid: "key-" + strconv.Itoa(len(p.keys)+1), alg: alg, key: NewSigner(tb, alg)}
	p.keys = append([]signingKey{next}, p.keys...)
}

// AddKey publishes another key of alg after the signing key and returns its kid; TokenWith signs with it.
func (p *IdP) AddKey(tb testing.TB, alg string) string {
	tb.Helper()
	p.mu.Lock()
	defer p.mu.Unlock()
	k := signingKey{kid: "key-" + strconv.Itoa(len(p.keys)+1), alg: alg, key: NewSigner(tb, alg)}
	p.keys = append(p.keys, k)
	return k.kid
}

// Withdraw stops publishing the key kid; tokens it signed before stay valid JWTs.
func (p *IdP) Withdraw(kid string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.keys = slices.DeleteFunc(p.keys, func(k signingKey) bool { return k.kid == kid })
}

// TokenWith signs claims with the published key kid in its algorithm and names it in kid.
func (p *IdP) TokenWith(tb testing.TB, kid string, claims jwt.MapClaims) string {
	tb.Helper()
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, k := range p.keys {
		if k.kid == kid {
			return Sign(tb, k.alg, k.key, k.kid, claims)
		}
	}
	tb.Fatalf("no published key %q", kid)
	return ""
}

// PrivateKey returns the current signing key.
func (p *IdP) PrivateKey() crypto.Signer {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.keys[0].key
}

// Claims are valid claims of sub, a user of the example company without roles, expiring in five minutes.
func Claims(sub string) jwt.MapClaims {
	now := time.Now()
	return jwt.MapClaims{
		"iss": Issuer, "sub": sub, "iat": now.Unix(), "exp": now.Add(5 * time.Minute).Unix(),
		ClaimCompanyID: "example-company", ClaimCompanyName: "Example Company", ClaimCompanyDomain: "example.test",
	}
}

// Token signs claims with the current key and names it in kid.
func (p *IdP) Token(tb testing.TB, claims jwt.MapClaims) string {
	tb.Helper()
	p.mu.Lock()
	k := p.keys[0]
	p.mu.Unlock()
	return Sign(tb, k.alg, k.key, k.kid, claims)
}

// Sign signs claims with alg and key; an empty kid leaves the header out.
func Sign(tb testing.TB, alg string, key crypto.Signer, kid string, claims jwt.MapClaims) string {
	tb.Helper()
	tok := jwt.NewWithClaims(jwt.GetSigningMethod(alg), claims)
	if kid != "" {
		tok.Header["kid"] = kid
	}
	s, err := tok.SignedString(key)
	if err != nil {
		tb.Fatalf("sign: %v", err)
	}
	return s
}

// UnpublishedToken signs claims in the signing key's algorithm with a key the key set never had, named by a kid it
// does not know.
func (p *IdP) UnpublishedToken(tb testing.TB, claims jwt.MapClaims) string {
	tb.Helper()
	p.mu.Lock()
	alg := p.keys[0].alg
	p.mu.Unlock()
	return Sign(tb, alg, NewSigner(tb, alg), "unpublished", claims)
}

// HS256WithPublicKey signs claims with HMAC keyed by the current public key's PEM, the classic confusion attack.
func (p *IdP) HS256WithPublicKey(tb testing.TB, claims jwt.MapClaims) string {
	tb.Helper()
	p.mu.Lock()
	k := p.keys[0]
	p.mu.Unlock()
	der, err := x509.MarshalPKIXPublicKey(k.key.Public())
	if err != nil {
		tb.Fatalf("marshal the public key: %v", err)
	}
	tok := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	tok.Header["kid"] = k.kid
	s, err := tok.SignedString(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}))
	if err != nil {
		tb.Fatalf("sign HS256: %v", err)
	}
	return s
}

// Unsigned returns a token with alg none.
func Unsigned(tb testing.TB, claims jwt.MapClaims) string {
	tb.Helper()
	s, err := jwt.NewWithClaims(jwt.SigningMethodNone, claims).SignedString(jwt.UnsafeAllowNoneSignatureType)
	if err != nil {
		tb.Fatalf("sign none: %v", err)
	}
	return s
}

// ValidatorKey is one key the API key validator knows.
type ValidatorKey struct {
	CompanyID string
	Roles     json.RawMessage // nil: no roles field
	Revoked   bool
}

// AppWithoutKey is an app the fake API key validator knows no key for: it answers 404, as the real one does.
const AppWithoutKey = "app-without-key"

// APIKeyValidator answers GET /api-keys/validate like the API key validator: 422 for a wrong key, 404 for an app
// without a key, never 401 or 403.
type APIKeyValidator struct {
	server *httptest.Server
	keys   map[string]ValidatorKey
	status atomic.Int64
	delay  atomic.Int64
	mu     sync.Mutex
	last   *http.Request
}

// ValidatorKeys are the keys the fake API key validator knows, each named by the case it covers.
var ValidatorKeys = map[string]ValidatorKey{
	"valid-key":          {CompanyID: "example-company", Roles: json.RawMessage(`["api.read","api.write"]`)},
	"revoked-key":        {CompanyID: "example-company", Roles: json.RawMessage(`["api.read"]`), Revoked: true},
	"other-company-key":  {CompanyID: "other-company", Roles: json.RawMessage(`["api.read"]`)},
	"no-roles-key":       {CompanyID: "example-company"},
	"unusable-roles-key": {CompanyID: "example-company", Roles: json.RawMessage(`{"api.read":true}`)},
	"string-roles-key":   {CompanyID: "example-company", Roles: json.RawMessage(`"api.read"`)},
}

// NewAPIKeyValidator starts an API key validator with ValidatorKeys; it stops with the test.
func NewAPIKeyValidator(tb testing.TB) *APIKeyValidator {
	tb.Helper()
	a := &APIKeyValidator{keys: ValidatorKeys}
	a.server = httptest.NewServer(http.HandlerFunc(a.serve))
	tb.Cleanup(a.server.Close)
	return a
}

func (a *APIKeyValidator) serve(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	a.last = r.Clone(r.Context())
	a.mu.Unlock()
	if d := time.Duration(a.delay.Load()); d > 0 {
		select {
		case <-time.After(d):
		case <-r.Context().Done():
			return
		}
	}
	if s := a.status.Load(); s != 0 {
		w.WriteHeader(int(s))
		return
	}
	if r.URL.Path != "/api-keys/validate" {
		http.NotFound(w, r)
		return
	}
	q := r.URL.Query()
	if q.Get("company-id") == "" || q.Get("app-id") == "" || q.Get("api-key") == "" {
		http.Error(w, `{"message":"bad request"}`, http.StatusBadRequest)
		return
	}
	if q.Get("app-id") == AppWithoutKey {
		http.Error(w, `{"message":"Not Found"}`, http.StatusNotFound)
		return
	}
	k, ok := a.keys[q.Get("api-key")]
	if !ok || k.Revoked || k.CompanyID != q.Get("company-id") {
		http.Error(w, `{"message":"Unprocessable Entity"}`, http.StatusUnprocessableEntity)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	if k.Roles == nil {
		_, _ = w.Write([]byte(`{}`))
		return
	}
	_, _ = w.Write([]byte(`{"roles":` + string(k.Roles) + `}`))
}

// URL is the API key validator's base URL.
func (a *APIKeyValidator) URL() string { return a.server.URL }

// InProcessClient answers the API key validator requests in the calling goroutine, without the loopback network.
func (a *APIKeyValidator) InProcessClient() *http.Client {
	return inProcessClient(http.HandlerFunc(a.serve))
}

// SetStatus makes every request answer status; 0 restores the keys.
func (a *APIKeyValidator) SetStatus(status int) { a.status.Store(int64(status)) }

// SetDelay holds every request for d before it answers.
func (a *APIKeyValidator) SetDelay(d time.Duration) { a.delay.Store(int64(d)) }

// Close stops the server, so calls fail to connect.
func (a *APIKeyValidator) Close() { a.server.Close() }

// Last returns the last request received, nil before the first.
func (a *APIKeyValidator) Last() *http.Request {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.last
}

// ErrStore is the error of a Store set to fail.
var ErrStore = errors.New("store failed")

// Store is an in-memory ticket store with Redis' SET NX EX and GETDEL semantics.
type Store struct {
	mu     sync.Mutex
	values map[string]storedValue
	fail   atomic.Bool
	now    func() time.Time
}

type storedValue struct {
	value   string
	expires time.Time
}

// NewStore returns an empty store; now reads the clock for the expiry, nil means time.Now.
func NewStore(now func() time.Time) *Store {
	if now == nil {
		now = time.Now
	}
	return &Store{values: map[string]storedValue{}, now: now}
}

// SetFail makes every call fail with ErrStore.
func (s *Store) SetFail(fail bool) { s.fail.Store(fail) }

// Put stores value unless key exists.
func (s *Store) Put(_ context.Context, key, value string, ttl time.Duration) (bool, error) {
	if s.fail.Load() {
		return false, ErrStore
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if v, ok := s.values[key]; ok && s.now().Before(v.expires) {
		return false, nil
	}
	s.values[key] = storedValue{value: value, expires: s.now().Add(ttl)}
	return true, nil
}

// Take returns and deletes the value of key.
func (s *Store) Take(_ context.Context, key string) (string, bool, error) {
	if s.fail.Load() {
		return "", false, ErrStore
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := s.values[key]
	delete(s.values, key)
	if !ok || !s.now().Before(v.expires) {
		return "", false, nil
	}
	return v.value, true, nil
}

// Get returns the value of key without taking it.
func (s *Store) Get(key string) (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := s.values[key]
	return v.value, ok
}

// Keys returns the stored keys.
func (s *Store) Keys() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	keys := make([]string, 0, len(s.values))
	for k := range s.values {
		keys = append(keys, k)
	}
	return keys
}
