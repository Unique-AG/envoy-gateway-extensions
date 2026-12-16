package jwt

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"slices"
	"strings"
	"time"
)

const (
	maxKeySetSize = 1 << 20
	minKeyBits    = 2048
	// maxKeyAge refreshes a key set that no unknown key ID has refreshed, so a withdrawn key stops passing at the next
	// successful fetch; a failed one keeps the cached keys, trading a withdrawal's delay for availability.
	maxKeyAge = time.Hour
	// maxRedirects is the limit of Go's default redirect policy, which a custom policy replaces.
	maxRedirects = 10
)

// curves are the curves of the EC algorithms, by JWK crv.
var curves = map[string]func() elliptic.Curve{"P-256": elliptic.P256, "P-384": elliptic.P384, "P-521": elliptic.P521}

// publicKey is one usable key of the set and the accepted algorithms it may verify, which fit its type and curve.
type publicKey struct {
	key  crypto.PublicKey // *rsa.PublicKey or *ecdsa.PublicKey
	algs []string
}

// keyState is the outcome of the last key-set request; keys survive a failed request.
type keyState struct {
	keys      map[string]publicKey // by kid
	attempted time.Time            // last request, successful or not
	fetched   time.Time            // last successful request
	err       error                // of the last request
}

// keysFor returns the key of kid, or every key for a token without one, fetching the set when it is missing, older
// than maxKeyAge, or lacks kid and is older than the grace period.
func (v *Verifier) keysFor(ctx context.Context, kid string) ([]publicKey, error) {
	now := v.cfg.now()
	s := v.snapshot()
	if s.needsFetch(kid, now, v.cfg.RefetchGrace) {
		s = v.refresh(ctx, s.attempted)
	}
	keys := s.lookup(kid)
	switch {
	case len(keys) > 0:
		return keys, nil
	case s.err != nil:
		return nil, fmt.Errorf("key %q not cached: %w", kid, s.err)
	default:
		return nil, &Rejection{ReasonUnknownKey}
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
		return len(s.lookup(kid)) == 0
	}
}

func (s keyState) lookup(kid string) []publicKey {
	if kid != "" {
		if k, ok := s.keys[kid]; ok {
			return []publicKey{k}
		}
		return nil
	}
	keys := make([]publicKey, 0, len(s.keys))
	for _, k := range s.keys {
		keys = append(keys, k)
	}
	return keys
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

// download fetches and parses the key set; every failure wraps ErrKeySetUnavailable.
func (v *Verifier) download(ctx context.Context) (map[string]publicKey, error) {
	ctx, cancel := context.WithTimeout(ctx, v.cfg.Timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, v.cfg.URL, http.NoBody)
	if err != nil {
		return nil, fmt.Errorf("build the key-set request: %w: %w", ErrKeySetUnavailable, err)
	}
	if req.URL.Scheme != "https" && !v.cfg.AllowPlaintext {
		return nil, fmt.Errorf("key-set URL %s is not https: %w", req.URL.Redacted(), ErrKeySetUnavailable)
	}
	if v.cfg.HostHeader != "" {
		req.Header.Set("Forwarded", "host="+v.cfg.HostHeader)
	}
	req.Header.Set("Accept", "application/json")
	resp, err := v.cfg.Client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("fetch the key set: %w: %w", ErrKeySetUnavailable, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("fetch the key set: status %d: %w", resp.StatusCode, ErrKeySetUnavailable)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxKeySetSize+1))
	if err != nil {
		return nil, fmt.Errorf("read the key set: %w: %w", ErrKeySetUnavailable, err)
	}
	if len(body) > maxKeySetSize {
		return nil, fmt.Errorf("the key set exceeds %d bytes: %w", maxKeySetSize, ErrKeySetUnavailable)
	}
	keys, err := parseKeySet(body, v.cfg.Algorithms)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrKeySetUnavailable, err)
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
	Crv string `json:"crv"`
	X   string `json:"x"`
	Y   string `json:"y"`
}

// parseKeySet returns the signing keys of a JWKS document that verify one of the accepted algorithms, by key ID;
// other keys are skipped, and a set without a usable key is an error.
func parseKeySet(doc []byte, accepted []string) (map[string]publicKey, error) {
	var set struct {
		Keys []jwk `json:"keys"`
	}
	if err := json.Unmarshal(doc, &set); err != nil {
		return nil, fmt.Errorf("parse the key set: %w", err)
	}
	keys := map[string]publicKey{}
	for _, k := range set.Keys {
		if k.Use != "" && k.Use != "sig" {
			continue
		}
		key, err := usableKey(k, accepted)
		if err != nil {
			continue
		}
		keys[k.Kid] = key
	}
	if len(keys) == 0 {
		return nil, fmt.Errorf("the key set has no usable key for %s", strings.Join(accepted, ", "))
	}
	return keys, nil
}

// usableKey decodes k with the accepted algorithms that fit its type and curve, only its own alg when it names one.
func usableKey(k jwk, accepted []string) (publicKey, error) {
	var algs []string
	for _, name := range accepted {
		a := algorithms[name]
		if a.kty == k.Kty && (a.kty != "EC" || a.crv == k.Crv) && (k.Alg == "" || k.Alg == name) {
			algs = append(algs, name)
		}
	}
	if len(algs) == 0 {
		return publicKey{}, fmt.Errorf("key %q of type %q fits no accepted algorithm", k.Kid, k.Kty)
	}
	var (
		key crypto.PublicKey
		err error
	)
	if k.Kty == "EC" {
		key, err = ecKey(k.Crv, k.X, k.Y)
	} else {
		key, err = rsaKey(k.N, k.E)
	}
	if err != nil {
		return publicKey{}, fmt.Errorf("decode key %q: %w", k.Kid, err)
	}
	return publicKey{key: key, algs: algs}, nil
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

// ecKey decodes a point of crv; RFC 7518 wants each coordinate at the curve's full size, and the point on the curve.
func ecKey(crv, x, y string) (*ecdsa.PublicKey, error) {
	curve, ok := curves[crv]
	if !ok {
		return nil, fmt.Errorf("curve %q not supported", crv)
	}
	xb, err := base64.RawURLEncoding.DecodeString(x)
	if err != nil {
		return nil, fmt.Errorf("decode x: %w", err)
	}
	yb, err := base64.RawURLEncoding.DecodeString(y)
	if err != nil {
		return nil, fmt.Errorf("decode y: %w", err)
	}
	size := (curve().Params().BitSize + 7) / 8
	if len(xb) != size || len(yb) != size {
		return nil, fmt.Errorf("coordinates of %d and %d bytes, want %d", len(xb), len(yb), size)
	}
	key, err := ecdsa.ParseUncompressedPublicKey(curve(), slices.Concat([]byte{4}, xb, yb))
	if err != nil {
		return nil, fmt.Errorf("parse the point: %w", err)
	}
	return key, nil
}
