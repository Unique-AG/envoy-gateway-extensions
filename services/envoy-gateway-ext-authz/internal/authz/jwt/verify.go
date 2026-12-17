package jwt

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	golangjwt "github.com/golang-jwt/jwt/v5"
)

// ErrKeySetUnavailable means the key set could not be fetched, so the token could not be decided.
var ErrKeySetUnavailable = errors.New("key set unavailable")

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
	maxTokenBytes = 16 << 10
	// defaultAlgorithm is what the identity providers in use sign with, and what an empty VerifierConfig.Algorithms means.
	defaultAlgorithm = "RS256"
)

// algorithm is a signature algorithm this package verifies: the JWK key type it needs and, for EC, the curve.
type algorithm struct {
	kty, crv string
}

// algorithms are those VerifierConfig.Algorithms may name. HMAC would turn the public key set into a signing secret and none
// is no signature, so neither is here; RSASSA-PSS and EdDSA are left out until an identity provider needs them.
var algorithms = map[string]algorithm{
	"RS256": {kty: "RSA"}, "RS384": {kty: "RSA"}, "RS512": {kty: "RSA"},
	"ES256": {kty: "EC", crv: "P-256"}, "ES384": {kty: "EC", crv: "P-384"}, "ES512": {kty: "EC", crv: "P-521"},
}

// Algorithms lists every algorithm VerifierConfig.Algorithms may name.
func Algorithms() []string {
	names := make([]string, 0, len(algorithms))
	for name := range algorithms {
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}

// CheckAlgorithms returns an error naming each entry of algs this package does not verify, or for an empty list.
func CheckAlgorithms(algs []string) error {
	if len(algs) == 0 {
		return fmt.Errorf("no algorithm listed, want some of %s", strings.Join(Algorithms(), ", "))
	}
	var errs []error
	for _, name := range algs {
		if _, ok := algorithms[name]; !ok {
			errs = append(errs, fmt.Errorf("algorithm %q is not supported, want one of %s", name, strings.Join(Algorithms(), ", ")))
		}
	}
	return errors.Join(errs...)
}

// VerifierConfig says whose tokens to accept and where the keys are.
type VerifierConfig struct {
	Issuer       string
	Algorithms   []string // accepted alg values, empty: RS256; a name CheckAlgorithms refuses never verifies
	Audience     string   // empty: not checked
	URL          string
	HostHeader   string // sent as Forwarded: host=<value>, empty: not sent
	RefetchGrace time.Duration
	Timeout      time.Duration // of one key-set request
	// AllowPlaintext permits an http URL. Without TLS anyone on the path could swap in a key of their own.
	AllowPlaintext bool
	Client         *http.Client // its redirect policy is replaced by one that keeps to the host of URL
	// Tests of this package pin the clock.
	now func() time.Time // nil: time.Now
}

// Verifier checks the identity provider's signed tokens against its published key set, which it caches and fetches
// again, at most once per grace period, when a token names a key it does not know. It is safe for concurrent use.
type Verifier struct {
	cfg    VerifierConfig
	parser *golangjwt.Parser

	fetch sync.Mutex // one key-set request at a time
	mu    sync.RWMutex
	state keyState
}

// NewVerifier returns a Verifier that fetches the key set on first use.
func NewVerifier(cfg VerifierConfig) *Verifier {
	if cfg.now == nil {
		cfg.now = time.Now
	}
	if cfg.Client == nil {
		cfg.Client = http.DefaultClient
	}
	client := *cfg.Client
	client.CheckRedirect = checkRedirect(cfg.AllowPlaintext)
	cfg.Client = &client
	cfg.Algorithms = accepted(cfg.Algorithms)
	opts := []golangjwt.ParserOption{
		golangjwt.WithValidMethods(cfg.Algorithms),
		golangjwt.WithIssuer(cfg.Issuer),
		golangjwt.WithExpirationRequired(),
		golangjwt.WithTimeFunc(cfg.now),
	}
	if cfg.Audience != "" {
		opts = append(opts, golangjwt.WithAudience(cfg.Audience))
	}
	return &Verifier{cfg: cfg, parser: golangjwt.NewParser(opts...)}
}

// accepted returns the supported names of algs without repeats, RS256 for an empty list. The result is never nil:
// golangjwt.WithValidMethods(nil) would accept every method.
func accepted(algs []string) []string {
	if len(algs) == 0 {
		return []string{defaultAlgorithm}
	}
	out := []string{}
	for _, name := range algs {
		if _, ok := algorithms[name]; ok && !slices.Contains(out, name) {
			out = append(out, name)
		}
	}
	return out
}

// Verify returns the claims of a valid token. A refused token returns a *Rejection; a key set that cannot be fetched
// when the token needs it returns an error wrapping ErrKeySetUnavailable. The checks run in the order of Kong's JWT
// plugin, so a token with several faults gets the same reason and status there: shape, issuer, then algorithm.
func (v *Verifier) Verify(ctx context.Context, token string) (golangjwt.MapClaims, error) {
	if len(token) > maxTokenBytes {
		return nil, &Rejection{ReasonMalformed}
	}
	unverified, _, err := v.parser.ParseUnverified(token, golangjwt.MapClaims{})
	if err != nil {
		return nil, &Rejection{ReasonMalformed}
	}
	alg, _ := unverified.Header["alg"].(string)
	// An unsigned token is malformed, as for Kong's decoder, which knows no alg none.
	if alg == golangjwt.SigningMethodNone.Alg() {
		return nil, &Rejection{ReasonMalformed}
	}
	if iss, err := unverified.Claims.GetIssuer(); err != nil || iss != v.cfg.Issuer {
		return nil, &Rejection{ReasonDisallowedIssuer}
	}
	if !slices.Contains(v.cfg.Algorithms, alg) {
		return nil, &Rejection{ReasonUnexpectedAlgorithm}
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
	// Only keys whose type and curve fit alg take part, so no token verifies with a key of another algorithm.
	var set golangjwt.VerificationKeySet
	for _, k := range keys {
		if slices.Contains(k.algs, alg) {
			set.Keys = append(set.Keys, k.key)
		}
	}
	if len(set.Keys) == 0 {
		return nil, &Rejection{ReasonUnexpectedAlgorithm}
	}
	claims := golangjwt.MapClaims{}
	if _, err := v.parser.ParseWithClaims(token, claims, func(*golangjwt.Token) (any, error) { return set, nil }); err != nil {
		if errors.Is(err, golangjwt.ErrTokenSignatureInvalid) || errors.Is(err, golangjwt.ErrTokenUnverifiable) {
			return nil, &Rejection{ReasonInvalidSignature}
		}
		if errors.Is(err, golangjwt.ErrTokenMalformed) {
			return nil, &Rejection{ReasonMalformed}
		}
		return nil, &Rejection{ReasonInvalidClaims}
	}
	return claims, nil
}
