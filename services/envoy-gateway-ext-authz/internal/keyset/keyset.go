// Package keyset verifies the identity provider's RS256 tokens against its published key set, which it caches and
// fetches again, at most once per grace period, when a token names a key it does not know.
package keyset

import (
	"context"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

// ErrUnavailable means the key set could not be fetched, so the token could not be decided.
var ErrUnavailable = errors.New("key set unavailable")

// Rejection reasons, fixed so they can label metrics.
const (
	ReasonMalformed           = "malformed_token"
	ReasonUnexpectedAlgorithm = "unexpected_algorithm"
	ReasonDisallowedIssuer    = "disallowed_issuer"
	ReasonUnknownKey          = "unknown_key"
	ReasonInvalidSignature    = "invalid_signature"
	ReasonInvalidClaims       = "invalid_claims"
)

// Rejection is a token refused on its own merits.
type Rejection struct {
	Reason string
}

func (r *Rejection) Error() string { return "token rejected: " + r.Reason }

const (
	algorithm     = "RS256"
	maxTokenBytes = 16 << 10
	maxKeySetSize = 1 << 20
	minKeyBits    = 2048
	// maxKeyAge refreshes a key set that no unknown key ID has refreshed, so a withdrawn key stops passing.
	maxKeyAge = time.Hour
	// maxRedirects is the limit of Go's default redirect policy, which a custom policy replaces.
	maxRedirects = 10
)

// Config says whose tokens to accept and where the keys are.
type Config struct {
	Issuer       string
	Audience     string // empty: not checked
	URL          string
	HostHeader   string // sent as Forwarded: host=<value>, empty: not sent
	Leeway       time.Duration
	RefetchGrace time.Duration
	Timeout      time.Duration // of one key-set request
	// AllowPlaintext permits an http URL. Without TLS anyone on the path could swap in a key of their own.
	AllowPlaintext bool
	Client         *http.Client // its redirect policy is replaced by one that keeps to the host of URL
	// Tests of this package pin the clock.
	now func() time.Time // nil: time.Now
}

// Verifier checks tokens; it is safe for concurrent use.
type Verifier struct {
	cfg    Config
	parser *jwt.Parser

	fetch sync.Mutex // one key-set request at a time
	mu    sync.RWMutex
	state keyState
}

// keyState is the outcome of the last key-set request; keys survive a failed request.
type keyState struct {
	keys      map[string]*rsa.PublicKey // by kid
	attempted time.Time                 // last request, successful or not
	fetched   time.Time                 // last successful request
	err       error                     // of the last request
}

// New returns a Verifier that fetches the key set on first use.
func New(cfg Config) *Verifier {
	if cfg.now == nil {
		cfg.now = time.Now
	}
	if cfg.Client == nil {
		cfg.Client = http.DefaultClient
	}
	client := *cfg.Client
	client.CheckRedirect = checkRedirect(cfg.AllowPlaintext)
	cfg.Client = &client
	opts := []jwt.ParserOption{
		jwt.WithValidMethods([]string{algorithm}),
		jwt.WithIssuer(cfg.Issuer),
		jwt.WithLeeway(cfg.Leeway),
		jwt.WithExpirationRequired(),
		jwt.WithTimeFunc(cfg.now),
	}
	if cfg.Audience != "" {
		opts = append(opts, jwt.WithAudience(cfg.Audience))
	}
	return &Verifier{cfg: cfg, parser: jwt.NewParser(opts...)}
}

// Verify returns the claims of a valid token. A refused token returns a *Rejection; a key set that cannot be fetched
// when the token needs it returns an error wrapping ErrUnavailable.
func (v *Verifier) Verify(ctx context.Context, token string) (jwt.MapClaims, error) {
	if len(token) > maxTokenBytes {
		return nil, &Rejection{ReasonMalformed}
	}
	unverified, _, err := v.parser.ParseUnverified(token, jwt.MapClaims{})
	if err != nil {
		return nil, &Rejection{ReasonMalformed}
	}
	if alg, _ := unverified.Header["alg"].(string); alg != algorithm {
		return nil, &Rejection{ReasonUnexpectedAlgorithm}
	}
	if iss, err := unverified.Claims.GetIssuer(); err != nil || iss != v.cfg.Issuer {
		return nil, &Rejection{ReasonDisallowedIssuer}
	}
	kid := ""
	if raw, ok := unverified.Header["kid"]; ok {
		if kid, ok = raw.(string); !ok || kid == "" {
			return nil, &Rejection{ReasonMalformed}
		}
	}
	keys, err := v.keysFor(ctx, kid)
	if err != nil {
		return nil, err
	}
	claims := jwt.MapClaims{}
	if _, err := v.parser.ParseWithClaims(token, claims, func(*jwt.Token) (any, error) { return keys, nil }); err != nil {
		if errors.Is(err, jwt.ErrTokenSignatureInvalid) || errors.Is(err, jwt.ErrTokenUnverifiable) {
			return nil, &Rejection{ReasonInvalidSignature}
		}
		if errors.Is(err, jwt.ErrTokenMalformed) {
			return nil, &Rejection{ReasonMalformed}
		}
		return nil, &Rejection{ReasonInvalidClaims}
	}
	return claims, nil
}

// keysFor returns the key of kid, or every key for a token without one, fetching the set when it is missing, older
// than maxKeyAge, or lacks kid and is older than the grace period.
func (v *Verifier) keysFor(ctx context.Context, kid string) (jwt.VerificationKeySet, error) {
	now := v.cfg.now()
	s := v.snapshot()
	if s.needsFetch(kid, now, v.cfg.RefetchGrace) {
		s = v.refresh(ctx, s.attempted)
	}
	set := s.lookup(kid)
	switch {
	case len(set.Keys) > 0:
		return set, nil
	case s.err != nil:
		return set, fmt.Errorf("key %q not cached: %w", kid, s.err)
	default:
		return set, &Rejection{ReasonUnknownKey}
	}
}

func (v *Verifier) snapshot() keyState {
	v.mu.RLock()
	defer v.mu.RUnlock()
	return v.state
}

// refresh fetches the key set unless another caller did so after seen, and returns the state it leaves. The request
// ignores the caller's cancellation, bounded by Timeout instead, so a dropped Check cannot record a failure for the
// whole grace period.
func (v *Verifier) refresh(ctx context.Context, seen time.Time) keyState {
	v.fetch.Lock()
	defer v.fetch.Unlock()
	if s := v.snapshot(); s.attempted.After(seen) {
		return s
	}
	keys, err := v.download(context.WithoutCancel(ctx))
	v.mu.Lock()
	defer v.mu.Unlock()
	v.state.attempted, v.state.err = v.cfg.now(), err
	if err == nil {
		v.state.keys, v.state.fetched = keys, v.state.attempted
	}
	return v.state
}

func (s keyState) needsFetch(kid string, now time.Time, grace time.Duration) bool {
	switch {
	case s.attempted.IsZero():
		return true
	case now.Sub(s.attempted) < grace:
		return false
	case now.Sub(s.fetched) > maxKeyAge:
		return true
	default:
		return len(s.lookup(kid).Keys) == 0
	}
}

func (s keyState) lookup(kid string) jwt.VerificationKeySet {
	var set jwt.VerificationKeySet
	if kid != "" {
		if k, ok := s.keys[kid]; ok {
			set.Keys = append(set.Keys, k)
		}
		return set
	}
	for _, k := range s.keys {
		set.Keys = append(set.Keys, k)
	}
	return set
}

// checkRedirect follows a redirect only to the host of the first request and never from https to http; plaintext
// hops need allowPlaintext.
func checkRedirect(allowPlaintext bool) func(*http.Request, []*http.Request) error {
	return func(req *http.Request, via []*http.Request) error {
		first := via[0].URL
		switch {
		case len(via) >= maxRedirects:
			return fmt.Errorf("stopped after %d redirects", maxRedirects)
		case !strings.EqualFold(req.URL.Host, first.Host):
			return fmt.Errorf("redirect to another host %q refused", req.URL.Host)
		case req.URL.Scheme != "https" && (first.Scheme == "https" || !allowPlaintext):
			return fmt.Errorf("redirect to %s refused: the key set must come over https", req.URL.Scheme)
		}
		return nil
	}
}

// download fetches and parses the key set; every failure wraps ErrUnavailable.
func (v *Verifier) download(ctx context.Context) (map[string]*rsa.PublicKey, error) {
	ctx, cancel := context.WithTimeout(ctx, v.cfg.Timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, v.cfg.URL, http.NoBody)
	if err != nil {
		return nil, fmt.Errorf("build the key-set request: %w: %w", ErrUnavailable, err)
	}
	if req.URL.Scheme != "https" && !v.cfg.AllowPlaintext {
		return nil, fmt.Errorf("key-set URL %s is not https: %w", req.URL.Redacted(), ErrUnavailable)
	}
	if v.cfg.HostHeader != "" {
		req.Header.Set("Forwarded", "host="+v.cfg.HostHeader)
	}
	req.Header.Set("Accept", "application/json")
	resp, err := v.cfg.Client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("fetch the key set: %w: %w", ErrUnavailable, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("fetch the key set: status %d: %w", resp.StatusCode, ErrUnavailable)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxKeySetSize+1))
	if err != nil {
		return nil, fmt.Errorf("read the key set: %w: %w", ErrUnavailable, err)
	}
	if len(body) > maxKeySetSize {
		return nil, fmt.Errorf("the key set exceeds %d bytes: %w", maxKeySetSize, ErrUnavailable)
	}
	keys, err := parseKeySet(body)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	return keys, nil
}

// jwk is the part of a JSON Web Key this service reads.
type jwk struct {
	Kty string `json:"kty"`
	Kid string `json:"kid"`
	Use string `json:"use"`
	Alg string `json:"alg"`
	N   string `json:"n"`
	E   string `json:"e"`
}

// parseKeySet returns the RS256 signing keys of a JWKS document by key ID; other keys are skipped, and a set without
// a usable key is an error.
func parseKeySet(doc []byte) (map[string]*rsa.PublicKey, error) {
	var set struct {
		Keys []jwk `json:"keys"`
	}
	if err := json.Unmarshal(doc, &set); err != nil {
		return nil, fmt.Errorf("parse the key set: %w", err)
	}
	keys := map[string]*rsa.PublicKey{}
	for _, k := range set.Keys {
		if k.Kty != "RSA" || (k.Use != "" && k.Use != "sig") || (k.Alg != "" && k.Alg != algorithm) {
			continue
		}
		pub, err := rsaKey(k.N, k.E)
		if err != nil {
			continue
		}
		keys[k.Kid] = pub
	}
	if len(keys) == 0 {
		return nil, errors.New("the key set has no usable RS256 key")
	}
	return keys, nil
}

func rsaKey(n, e string) (*rsa.PublicKey, error) {
	nb, err := base64.RawURLEncoding.DecodeString(n)
	if err != nil {
		return nil, fmt.Errorf("decode n: %w", err)
	}
	eb, err := base64.RawURLEncoding.DecodeString(e)
	if err != nil {
		return nil, fmt.Errorf("decode e: %w", err)
	}
	modulus := new(big.Int).SetBytes(nb)
	exponent := new(big.Int).SetBytes(eb)
	if modulus.BitLen() < minKeyBits || !exponent.IsInt64() || exponent.Int64() < 3 || exponent.Int64() >= 1<<31 || exponent.Bit(0) == 0 {
		return nil, errors.New("unusable RSA key size or exponent")
	}
	return &rsa.PublicKey{N: modulus, E: int(exponent.Int64())}, nil
}
