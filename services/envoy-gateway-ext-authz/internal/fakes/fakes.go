// Package fakes stands in for the service's dependencies in tests: an identity provider with a key set, the app
// repository and the ticket store. Only test code imports it.
package fakes

import (
	"context"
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
	Issuer             = "https://idp.sandbox.test"
	PublicHost         = "idp.sandbox.test"
)

type signingKey struct {
	kid string
	key *rsa.PrivateKey
}

// IdP publishes a key set and signs tokens; its key set answers only requests that name PublicHost in Forwarded.
type IdP struct {
	server   *httptest.Server
	mu       sync.Mutex
	keys     []signingKey // published, the signing key first
	status   atomic.Int64 // non-zero: the answer of every key-set request
	delay    atomic.Int64 // nanoseconds before answering
	requests atomic.Int64
}

// NewIdP starts an identity provider with one key; it stops with the test.
func NewIdP(tb testing.TB) *IdP {
	tb.Helper()
	p := &IdP{}
	p.keys = []signingKey{newKey(tb, "key-1")}
	p.server = httptest.NewServer(http.HandlerFunc(p.serve))
	tb.Cleanup(p.server.Close)
	return p
}

func newKey(tb testing.TB, kid string) signingKey {
	tb.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		tb.Fatalf("generate a key: %v", err)
	}
	return signingKey{kid: kid, key: key}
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
	type jwk struct {
		Kty string `json:"kty"`
		Kid string `json:"kid"`
		Use string `json:"use"`
		Alg string `json:"alg"`
		N   string `json:"n"`
		E   string `json:"e"`
	}
	var doc struct {
		Keys []jwk `json:"keys"`
	}
	for _, k := range p.keys {
		pub := k.key.PublicKey
		doc.Keys = append(doc.Keys, jwk{
			Kty: "RSA", Kid: k.kid, Use: "sig", Alg: "RS256",
			N: base64.RawURLEncoding.EncodeToString(pub.N.Bytes()),
			E: base64.RawURLEncoding.EncodeToString(big.NewInt(int64(pub.E)).Bytes()),
		})
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(doc)
}

// KeySetURL is the URL of the key set.
func (p *IdP) KeySetURL() string { return p.server.URL + "/oauth/v2/keys" }

// Requests counts the key-set requests so far.
func (p *IdP) Requests() int { return int(p.requests.Load()) }

// SetStatus makes every key-set request answer status; 0 restores the key set.
func (p *IdP) SetStatus(status int) { p.status.Store(int64(status)) }

// SetDelay holds every key-set request for d before it answers.
func (p *IdP) SetDelay(d time.Duration) { p.delay.Store(int64(d)) }

// Rotate signs with a new key from now on and keeps the replaced one published.
func (p *IdP) Rotate(tb testing.TB) {
	tb.Helper()
	p.mu.Lock()
	defer p.mu.Unlock()
	next := newKey(tb, "key-"+strconv.Itoa(len(p.keys)+1))
	p.keys = append([]signingKey{next}, p.keys...)
}

// PrivateKey returns the current signing key.
func (p *IdP) PrivateKey() *rsa.PrivateKey {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.keys[0].key
}

// Claims are valid claims of the sandbox user without roles, expiring in five minutes.
func Claims(sub string) jwt.MapClaims {
	now := time.Now()
	return jwt.MapClaims{
		"iss": Issuer, "sub": sub, "iat": now.Unix(), "exp": now.Add(5 * time.Minute).Unix(),
		ClaimCompanyID: "sandbox-company", ClaimCompanyName: "Sandbox Company", ClaimCompanyDomain: "sandbox.test",
	}
}

// Token signs claims with the current key and names it in kid.
func (p *IdP) Token(tb testing.TB, claims jwt.MapClaims) string {
	tb.Helper()
	p.mu.Lock()
	k := p.keys[0]
	p.mu.Unlock()
	return Sign(tb, k.key, k.kid, claims)
}

// Sign signs claims with RS256 and key; an empty kid leaves the header out.
func Sign(tb testing.TB, key *rsa.PrivateKey, kid string, claims jwt.MapClaims) string {
	tb.Helper()
	tok := jwt.NewWithClaims(jwt.SigningMethodRS256, claims)
	if kid != "" {
		tok.Header["kid"] = kid
	}
	s, err := tok.SignedString(key)
	if err != nil {
		tb.Fatalf("sign: %v", err)
	}
	return s
}

// UnpublishedToken signs claims with a key the key set never had, named by a kid it does not know.
func (p *IdP) UnpublishedToken(tb testing.TB, claims jwt.MapClaims) string {
	tb.Helper()
	k := newKey(tb, "unpublished")
	return Sign(tb, k.key, k.kid, claims)
}

// HS256WithPublicKey signs claims with HMAC keyed by the current public key's PEM, the classic confusion attack.
func (p *IdP) HS256WithPublicKey(tb testing.TB, claims jwt.MapClaims) string {
	tb.Helper()
	p.mu.Lock()
	k := p.keys[0]
	p.mu.Unlock()
	der, err := x509.MarshalPKIXPublicKey(&k.key.PublicKey)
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

// AppKey is one key the app repository knows.
type AppKey struct {
	CompanyID string
	Roles     json.RawMessage // nil: no roles field
	Revoked   bool
}

// AppRepo answers GET /api-keys/validate like the sandbox's app repository.
type AppRepo struct {
	server *httptest.Server
	keys   map[string]AppKey
	status atomic.Int64
	delay  atomic.Int64
	mu     sync.Mutex
	last   *http.Request
}

// AppKeys are the fixture keys, as the sandbox's app repository holds them.
var AppKeys = map[string]AppKey{
	"sandbox-valid-key":          {CompanyID: "sandbox-company", Roles: json.RawMessage(`["api.read","api.write"]`)},
	"sandbox-revoked-key":        {CompanyID: "sandbox-company", Roles: json.RawMessage(`["api.read"]`), Revoked: true},
	"sandbox-other-company-key":  {CompanyID: "sandbox-other-company", Roles: json.RawMessage(`["api.read"]`)},
	"sandbox-no-roles-key":       {CompanyID: "sandbox-company"},
	"sandbox-unusable-roles-key": {CompanyID: "sandbox-company", Roles: json.RawMessage(`{"api.read":true}`)},
	"sandbox-string-roles-key":   {CompanyID: "sandbox-company", Roles: json.RawMessage(`"api.read"`)},
}

// NewAppRepo starts an app repository with AppKeys; it stops with the test.
func NewAppRepo(tb testing.TB) *AppRepo {
	tb.Helper()
	a := &AppRepo{keys: AppKeys}
	a.server = httptest.NewServer(http.HandlerFunc(a.serve))
	tb.Cleanup(a.server.Close)
	return a
}

func (a *AppRepo) serve(w http.ResponseWriter, r *http.Request) {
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
	k, ok := a.keys[q.Get("api-key")]
	if !ok || k.Revoked || k.CompanyID != q.Get("company-id") {
		http.Error(w, `{"message":"Unauthorized"}`, http.StatusUnauthorized)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	if k.Roles == nil {
		_, _ = w.Write([]byte(`{}`))
		return
	}
	_, _ = w.Write([]byte(`{"roles":` + string(k.Roles) + `}`))
}

// URL is the app repository's base URL.
func (a *AppRepo) URL() string { return a.server.URL }

// SetStatus makes every request answer status; 0 restores the keys.
func (a *AppRepo) SetStatus(status int) { a.status.Store(int64(status)) }

// SetDelay holds every request for d before it answers.
func (a *AppRepo) SetDelay(d time.Duration) { a.delay.Store(int64(d)) }

// Close stops the server, so calls fail to connect.
func (a *AppRepo) Close() { a.server.Close() }

// Last returns the last request received, nil before the first.
func (a *AppRepo) Last() *http.Request {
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
