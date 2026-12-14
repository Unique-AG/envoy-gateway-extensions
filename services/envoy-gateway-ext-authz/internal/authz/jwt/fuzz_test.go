package jwt

import (
	"crypto/ecdsa"
	"crypto/rsa"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Unique-AG/envoy-gateway-extensions/services/envoy-gateway-ext-authz/internal/testutil/fakes"
)

// FuzzVerify sends arbitrary tokens to a verifier of every supported algorithm over a mixed key set: the answer is a
// Rejection, ErrKeySetUnavailable or a token's claims with the subject; never a panic or another error.
func FuzzVerify(f *testing.F) {
	p := fakes.NewIdP(f)
	es256, es384 := p.AddKey(f, "ES256"), p.AddKey(f, "ES384")
	v := NewVerifier(VerifierConfig{
		AllowPlaintext: true, Issuer: fakes.Issuer, URL: p.KeySetURL(), HostHeader: fakes.PublicHost, Algorithms: Algorithms(),
		RefetchGrace: time.Minute, Timeout: time.Second,
	})
	f.Add(p.Token(f, fakes.Claims("seed-user")))
	f.Add(p.TokenWith(f, es256, fakes.Claims("seed-user")))
	f.Add(p.TokenWith(f, es384, fakes.Claims("seed-user")))
	f.Add(fakes.Sign(f, "ES256", fakes.NewSigner(f, "ES256"), "key-1", fakes.Claims("seed-user")))
	f.Add(fakes.Unsigned(f, fakes.Claims("seed-user")))
	f.Add("a.b.c")
	f.Add("eyJhbGciOiJSUzI1NiJ9.e30.")
	f.Fuzz(func(t *testing.T, token string) {
		claims, err := v.Verify(t.Context(), token)
		var rej *Rejection
		switch {
		case err == nil:
			if sub, _ := claims.GetSubject(); sub == "" {
				t.Fatalf("accepted %q without a subject", token)
			}
		case errors.As(err, &rej), errors.Is(err, ErrKeySetUnavailable):
		default:
			t.Fatalf("unexpected error for %q: %v", token, err)
		}
	})
}

// FuzzParseKeySet parses arbitrary key sets: every key it returns verifies only supported algorithms that fit its type
// and curve, and an RSA key has at least the minimum size; never a panic.
func FuzzParseKeySet(f *testing.F) {
	f.Add([]byte(`{"keys":[{"kty":"EC","crv":"P-256","x":"AQ","y":"AQ"}]}`))
	f.Add([]byte(`{"keys":[{"kty":"oct","alg":"HS256","k":"c2VjcmV0"}]}`))
	f.Fuzz(func(t *testing.T, doc []byte) {
		keys, err := parseKeySet(doc, Algorithms())
		if err != nil {
			return
		}
		for kid, k := range keys {
			if len(k.algs) == 0 {
				t.Fatalf("key %q verifies nothing", kid)
			}
			switch key := k.key.(type) {
			case *rsa.PublicKey:
				if key.N.BitLen() < minKeyBits || slices.ContainsFunc(k.algs, func(a string) bool { return !strings.HasPrefix(a, "RS") }) {
					t.Fatalf("RSA key %q of %d bits for %q", kid, key.N.BitLen(), k.algs)
				}
			case *ecdsa.PublicKey:
				want := map[string]string{"P-256": "ES256", "P-384": "ES384", "P-521": "ES512"}[key.Curve.Params().Name]
				if !slices.Equal(k.algs, []string{want}) {
					t.Fatalf("EC key %q on %s for %q", kid, key.Curve.Params().Name, k.algs)
				}
			default:
				t.Fatalf("key %q of type %T", kid, k.key)
			}
		}
	})
}
