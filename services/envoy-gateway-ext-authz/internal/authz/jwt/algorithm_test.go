package jwt

import (
	"encoding/base64"
	"encoding/json"
	"maps"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	golangjwt "github.com/golang-jwt/jwt/v5"

	"github.com/Unique-AG/envoy-gateway-extensions/services/envoy-gateway-ext-authz/internal/testutil/fakes"
)

func verifierFor(p *fakes.IdP, algs ...string) *Verifier {
	return NewVerifier(VerifierConfig{
		AllowPlaintext: true, Issuer: fakes.Issuer, URL: p.KeySetURL(), HostHeader: fakes.PublicHost, Algorithms: algs,
		RefetchGrace: 10 * time.Second, Timeout: time.Second, Client: http.DefaultClient,
	})
}

func TestEachAlgorithm(t *testing.T) {
	t.Parallel()
	for _, alg := range Algorithms() {
		t.Run(alg, func(t *testing.T) {
			t.Parallel()
			p := fakes.NewIdPFor(t, alg)
			tok := p.Token(t, fakes.Claims("user-1"))
			if got := reasonOf(verifyErr(t, verifierFor(p, alg), tok)); got != "" {
				t.Fatalf("configured: %q, want accepted", got)
			}
			if alg != defaultAlgorithm {
				if got := reasonOf(verifyErr(t, verifierFor(p), tok)); got != ReasonUnexpectedAlgorithm {
					t.Fatalf("default list: %q, want %q", got, ReasonUnexpectedAlgorithm)
				}
			}
		})
	}
}

func TestAllowList(t *testing.T) {
	t.Parallel()
	rsa := fakes.NewIdP(t)
	rs384 := fakes.NewIdPFor(t, "RS384")
	es256 := fakes.NewIdPFor(t, "ES256")
	// A mixed key set: the RSA signing key first, then a P-256 key.
	mixed := fakes.NewIdP(t)
	ecKid := mixed.AddKey(t, "ES256")
	claims := fakes.Claims("user-1")
	cases := []struct {
		name  string
		p     *fakes.IdP
		algs  []string
		token func() string
		want  string
	}{
		{"default list rejects ES256", es256, nil, func() string { return es256.Token(t, claims) }, ReasonUnexpectedAlgorithm},
		{"default list rejects RS384", rs384, nil, func() string { return rs384.Token(t, claims) }, ReasonUnexpectedAlgorithm},
		{"RS384 accepted when listed", rs384, []string{"RS256", "RS384"}, func() string { return rs384.Token(t, claims) }, ""},
		{"RS256 still accepted next to ES256", rsa, []string{"ES256", "RS256"}, func() string { return rsa.Token(t, claims) }, ""},
		{"RS384 token on a key published for RS256", rsa, []string{"RS256", "RS384"}, func() string {
			return fakes.Sign(t, "RS384", rsa.PrivateKey(), "key-1", claims)
		}, ReasonUnexpectedAlgorithm},
		{"none listed in the config stays refused", rsa, []string{"RS256", "none"}, func() string { return fakes.Unsigned(t, claims) }, ReasonMalformed},
		{"the issuer is checked before the algorithm", rsa, nil, func() string {
			foreign := maps.Clone(claims)
			foreign["iss"] = "https://other.test"
			return rsa.HS256WithPublicKey(t, foreign)
		}, ReasonDisallowedIssuer},
		{"HS256 listed in the config stays refused", rsa, []string{"RS256", "HS256"}, func() string { return rsa.HS256WithPublicKey(t, claims) }, ReasonUnexpectedAlgorithm},
		{"only unsupported names accept nothing", rsa, []string{"HS256"}, func() string { return rsa.HS256WithPublicKey(t, claims) }, ReasonUnexpectedAlgorithm},
		{"mixed set, RSA key", mixed, []string{"RS256", "ES256"}, func() string { return mixed.Token(t, claims) }, ""},
		{"mixed set, EC key", mixed, []string{"RS256", "ES256"}, func() string { return mixed.TokenWith(t, ecKid, claims) }, ""},
		{"mixed set, EC key not listed", mixed, []string{"RS256"}, func() string { return mixed.TokenWith(t, ecKid, claims) }, ReasonUnexpectedAlgorithm},
		{"ES256 token naming the RSA key", mixed, []string{"RS256", "ES256"}, func() string {
			return fakes.Sign(t, "ES256", fakes.NewSigner(t, "ES256"), "key-1", claims)
		}, ReasonUnexpectedAlgorithm},
		{"RS256 token naming the EC key", mixed, []string{"RS256", "ES256"}, func() string {
			return fakes.Sign(t, "RS256", fakes.NewSigner(t, "RS256"), ecKid, claims)
		}, ReasonUnexpectedAlgorithm},
		{"ES384 token naming a P-256 key", es256, []string{"ES256", "ES384"}, func() string {
			return fakes.Sign(t, "ES384", fakes.NewSigner(t, "ES384"), "key-1", claims)
		}, ReasonUnexpectedAlgorithm},
		{"ES256 token without kid on an RSA-only set", rsa, []string{"RS256", "ES256"}, func() string {
			return fakes.Sign(t, "ES256", fakes.NewSigner(t, "ES256"), "", claims)
		}, ReasonUnexpectedAlgorithm},
		{"EC signature of another key under the EC kid", es256, []string{"ES256"}, func() string {
			return fakes.Sign(t, "ES256", fakes.NewSigner(t, "ES256"), "key-1", claims)
		}, ReasonInvalidSignature},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			if got := reasonOf(verifyErr(t, verifierFor(c.p, c.algs...), c.token())); got != c.want {
				t.Fatalf("reason %q, want %q", got, c.want)
			}
		})
	}
}

func TestCheckAlgorithms(t *testing.T) {
	t.Parallel()
	if err := CheckAlgorithms(Algorithms()); err != nil {
		t.Errorf("every supported algorithm: %v", err)
	}
	for _, algs := range [][]string{nil, {}, {"none"}, {"HS256"}, {"RS256", "HS512"}, {"PS256"}, {"EdDSA"}, {"rs256"}} {
		err := CheckAlgorithms(algs)
		if err == nil {
			t.Errorf("%q passed", algs)
			continue
		}
		for _, name := range algs {
			if _, ok := algorithms[name]; !ok && !strings.Contains(err.Error(), `"`+name+`"`) {
				t.Errorf("error %q does not name %q", err, name)
			}
		}
	}
	if got := Algorithms(); !slices.Equal(got, []string{"ES256", "ES384", "ES512", "RS256", "RS384", "RS512"}) {
		t.Errorf("Algorithms() = %q", got)
	}
}

func TestAccepted(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		in   []string
		want []string
	}{
		{"empty is the default", nil, []string{"RS256"}},
		{"order kept, repeats dropped", []string{"ES256", "RS256", "ES256"}, []string{"ES256", "RS256"}},
		{"unsupported dropped", []string{"none", "HS256", "RS384"}, []string{"RS384"}},
		{"only unsupported is empty, not nil", []string{"none"}, []string{}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			got := accepted(c.in)
			if got == nil || !slices.Equal(got, c.want) {
				t.Fatalf("accepted(%q) = %#v, want %q", c.in, got, c.want)
			}
		})
	}
}

// keySet encodes JWKs as a JWKS document.
func keySet(t *testing.T, keys ...map[string]string) string {
	t.Helper()
	b, err := json.Marshal(map[string]any{"keys": keys})
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// with returns a copy of jwk with the fields of change set, and removed where change has an empty value.
func with(jwk, change map[string]string) map[string]string {
	out := maps.Clone(jwk)
	for k, v := range change {
		if v == "" {
			delete(out, k)
		} else {
			out[k] = v
		}
	}
	return out
}

func TestParseKeySetAlgorithms(t *testing.T) {
	t.Parallel()
	rsaKey := fakes.JWK("r", "", fakes.NewSigner(t, "RS256"))
	p256 := fakes.JWK("e", "", fakes.NewSigner(t, "ES256"))
	p384 := fakes.JWK("e384", "", fakes.NewSigner(t, "ES384"))
	p521 := fakes.JWK("e521", "", fakes.NewSigner(t, "ES512"))
	b64 := base64.RawURLEncoding
	y, _ := b64.DecodeString(p256["y"])
	y[len(y)-1] ^= 1
	offCurve := with(p256, map[string]string{"y": b64.EncodeToString(y)})
	x, _ := b64.DecodeString(p256["x"])
	shortX := with(p256, map[string]string{"x": b64.EncodeToString(x[1:])})
	cases := []struct {
		name     string
		accepted []string
		doc      string
		want     map[string][]string // kid to algorithms; nil: an error
	}{
		{"RSA key without alg, default", []string{"RS256"}, keySet(t, rsaKey), map[string][]string{"r": {"RS256"}}},
		{"RSA key without alg fits every RS algorithm listed", []string{"RS256", "ES256", "RS512"}, keySet(t, rsaKey), map[string][]string{"r": {"RS256", "RS512"}}},
		{"RSA key's own alg narrows it", []string{"RS256", "RS384"}, keySet(t, with(rsaKey, map[string]string{"alg": "RS384"})), map[string][]string{"r": {"RS384"}}},
		{"RSA key of an alg not listed skipped", []string{"RS256"}, keySet(t, with(rsaKey, map[string]string{"alg": "RS512"})), nil},
		{"EC key skipped by the default", []string{"RS256"}, keySet(t, p256), nil},
		{"P-256 key for ES256", []string{"ES256"}, keySet(t, p256), map[string][]string{"e": {"ES256"}}},
		{"P-521 key for ES512", []string{"ES512"}, keySet(t, p521), map[string][]string{"e521": {"ES512"}}},
		{"P-384 key does not fit ES256", []string{"ES256"}, keySet(t, p384), nil},
		{"P-256 key claiming ES384 skipped", []string{"ES256", "ES384"}, keySet(t, with(p256, map[string]string{"alg": "ES384"})), nil},
		{"EC key claiming RS256 skipped", []string{"RS256", "ES256"}, keySet(t, with(p256, map[string]string{"alg": "RS256"})), nil},
		{"RSA key claiming ES256 skipped", []string{"RS256", "ES256"}, keySet(t, with(rsaKey, map[string]string{"alg": "ES256"})), nil},
		{"mixed set", []string{"ES384", "RS256"}, keySet(t, rsaKey, p384, p256), map[string][]string{"r": {"RS256"}, "e384": {"ES384"}}},
		{"point off the curve skipped", []string{"ES256"}, keySet(t, offCurve), nil},
		{"short coordinate skipped", []string{"ES256"}, keySet(t, shortX), nil},
		{"unknown curve skipped", []string{"ES256"}, keySet(t, with(p256, map[string]string{"crv": "secp256k1"})), nil},
		{"bad x base64 skipped", []string{"ES256"}, keySet(t, with(p256, map[string]string{"x": "!!"})), nil},
		{"bad y base64 skipped", []string{"ES256"}, keySet(t, with(p256, map[string]string{"y": "!!"})), nil},
		{"EC encryption key skipped", []string{"ES256"}, keySet(t, with(p256, map[string]string{"use": "enc"})), nil},
		{"HMAC key never usable", []string{"HS256"}, `{"keys":[{"kty":"oct","kid":"h","k":"c2VjcmV0"}]}`, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			keys, err := parseKeySet([]byte(c.doc), c.accepted)
			if c.want == nil {
				if err == nil {
					t.Fatalf("got %d keys, want an error", len(keys))
				}
				if !strings.Contains(err.Error(), strings.Join(c.accepted, ", ")) {
					t.Errorf("error %q does not name the accepted algorithms", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			got := map[string][]string{}
			for kid, k := range keys {
				got[kid] = k.algs
			}
			if !maps.EqualFunc(got, c.want, slices.Equal) {
				t.Fatalf("got %v, want %v", got, c.want)
			}
		})
	}
}

func TestVerifierKeepsDefaultValidMethods(t *testing.T) {
	t.Parallel()
	v := verifierFor(fakes.NewIdP(t))
	if !slices.Equal(v.cfg.Algorithms, []string{"RS256"}) {
		t.Fatalf("algorithms %q, want RS256 only", v.cfg.Algorithms)
	}
	// A token the parser would accept on its own, were nil valid methods to slip through.
	tok := golangjwt.NewWithClaims(golangjwt.SigningMethodHS256, fakes.Claims("u"))
	if _, err := v.parser.ParseWithClaims(mustSign(t, tok, []byte("k")), golangjwt.MapClaims{}, func(*golangjwt.Token) (any, error) { return []byte("k"), nil }); err == nil {
		t.Fatal("the parser accepted HS256")
	}
	if _, err := verifierFor(fakes.NewIdP(t), "none").parser.ParseWithClaims(mustSign(t, tok, []byte("k")), golangjwt.MapClaims{}, func(*golangjwt.Token) (any, error) { return []byte("k"), nil }); err == nil {
		t.Fatal("the parser of an empty list accepted HS256")
	}
}

func mustSign(t *testing.T, tok *golangjwt.Token, key any) string {
	t.Helper()
	s, err := tok.SignedString(key)
	if err != nil {
		t.Fatal(err)
	}
	return s
}
