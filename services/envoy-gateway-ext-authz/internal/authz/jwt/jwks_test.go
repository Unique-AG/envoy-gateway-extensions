package jwt

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	golangjwt "github.com/golang-jwt/jwt/v5"

	"github.com/Unique-AG/envoy-gateway-extensions/services/envoy-gateway-ext-authz/internal/testutil/fakes"
)

// clock is a settable time source.
type clock struct{ now atomic.Int64 }

func newClock() *clock {
	c := &clock{}
	c.now.Store(time.Now().UnixNano())
	return c
}

func (c *clock) Now() time.Time          { return time.Unix(0, c.now.Load()) }
func (c *clock) Advance(d time.Duration) { c.now.Add(int64(d)) }

func newVerifier(p *fakes.IdP, c *clock, audience string) *Verifier {
	return NewVerifier(VerifierConfig{
		AllowPlaintext: true, Issuer: fakes.Issuer, Audience: audience, URL: p.KeySetURL(), HostHeader: fakes.PublicHost,
		RefetchGrace: 10 * time.Second, Timeout: time.Second, Client: http.DefaultClient, now: c.Now,
	})
}

func reasonOf(err error) string {
	var rej *Rejection
	if errors.As(err, &rej) {
		return rej.Reason
	}
	if errors.Is(err, ErrKeySetUnavailable) {
		return "unavailable"
	}
	if err != nil {
		return "other: " + err.Error()
	}
	return ""
}

func TestVerify(t *testing.T) {
	t.Parallel()
	p := fakes.NewIdP(t)
	valid := fakes.Claims("user-1")
	with := func(change func(golangjwt.MapClaims)) golangjwt.MapClaims {
		c := fakes.Claims("user-1")
		change(c)
		return c
	}
	cases := []struct {
		name     string
		token    func() string
		audience string
		want     string
	}{
		{"valid token", func() string { return p.Token(t, valid) }, "", ""},
		{"valid token without kid", func() string { return fakes.Sign(t, "RS256", p.PrivateKey(), "", valid) }, "", ""},
		{"audience matches", func() string {
			return p.Token(t, with(func(c golangjwt.MapClaims) { c["aud"] = []string{"project"} }))
		}, "project", ""},
		{"audience differs", func() string {
			return p.Token(t, with(func(c golangjwt.MapClaims) { c["aud"] = "other" }))
		}, "project", ReasonInvalidClaims},
		{"garbage", func() string { return "not-a-jwt" }, "", ReasonMalformed},
		{"too long", func() string { return strings.Repeat("a", maxTokenBytes+1) }, "", ReasonMalformed},
		{"alg none", func() string { return fakes.Unsigned(t, valid) }, "", ReasonUnexpectedAlgorithm},
		{"HS256 signed with the public key", func() string { return p.HS256WithPublicKey(t, valid) }, "", ReasonUnexpectedAlgorithm},
		{"unknown issuer", func() string {
			return p.Token(t, with(func(c golangjwt.MapClaims) { c["iss"] = "https://other.test" }))
		}, "", ReasonDisallowedIssuer},
		{"no issuer", func() string { return p.Token(t, with(func(c golangjwt.MapClaims) { delete(c, "iss") })) }, "", ReasonDisallowedIssuer},
		{"expired", func() string {
			return p.Token(t, with(func(c golangjwt.MapClaims) { c["exp"] = time.Now().Add(-time.Minute).Unix() }))
		}, "", ReasonInvalidClaims},
		{"not yet valid", func() string {
			return p.Token(t, with(func(c golangjwt.MapClaims) { c["nbf"] = time.Now().Add(time.Minute).Unix() }))
		}, "", ReasonInvalidClaims},
		{"no exp", func() string { return p.Token(t, with(func(c golangjwt.MapClaims) { delete(c, "exp") })) }, "", ReasonInvalidClaims},
		{"unknown key", func() string { return p.UnpublishedToken(t, valid) }, "", ReasonUnknownKey},
		{"kid not a string", func() string {
			tok := golangjwt.NewWithClaims(golangjwt.SigningMethodRS256, valid)
			tok.Header["kid"] = 7
			s, err := tok.SignedString(p.PrivateKey())
			if err != nil {
				t.Fatal(err)
			}
			return s
		}, "", ReasonMalformed},
		{"signature of another key under a known kid", func() string {
			other := p.UnpublishedToken(t, valid)
			parts := strings.Split(other, ".")
			mine := strings.Split(p.Token(t, valid), ".")
			return mine[0] + "." + mine[1] + "." + parts[2]
		}, "", ReasonInvalidSignature},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			v := newVerifier(p, newClock(), c.audience)
			claims, err := v.Verify(t.Context(), c.token())
			if got := reasonOf(err); got != c.want {
				t.Fatalf("reason %q, want %q", got, c.want)
			}
			if c.want == "" && claims["sub"] != "user-1" {
				t.Errorf("claims %v, want sub user-1", claims)
			}
		})
	}
}

// newRawServer answers every request with 200 and body.
func newRawServer(t *testing.T, body string) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

func TestRotation(t *testing.T) {
	t.Parallel()
	p := fakes.NewIdP(t)
	c := newClock()
	v := newVerifier(p, c, "")
	old := p.Token(t, fakes.Claims("user-1"))
	if _, err := v.Verify(t.Context(), old); err != nil {
		t.Fatalf("before the rotation: %v", err)
	}
	p.Rotate(t)
	fresh := p.Token(t, fakes.Claims("user-1"))
	if got := reasonOf(verifyErr(t, v, fresh)); got != ReasonUnknownKey {
		t.Fatalf("within the grace period: %q, want %q without a fetch", got, ReasonUnknownKey)
	}
	if p.Requests() != 1 {
		t.Fatalf("%d key-set requests within the grace period, want 1", p.Requests())
	}
	c.Advance(11 * time.Second)
	if err := verifyErr(t, v, fresh); err != nil {
		t.Fatalf("after the grace period: %v", err)
	}
	if err := verifyErr(t, v, old); err != nil {
		t.Fatalf("the replaced key, still published: %v", err)
	}
	if p.Requests() != 2 {
		t.Errorf("%d key-set requests, want 2", p.Requests())
	}
}

func verifyErr(t *testing.T, v *Verifier, token string) error {
	t.Helper()
	_, err := v.Verify(t.Context(), token)
	return err
}

func TestOutages(t *testing.T) {
	t.Parallel()
	t.Run("never fetched", func(t *testing.T) {
		t.Parallel()
		p := fakes.NewIdP(t)
		p.SetStatus(http.StatusInternalServerError)
		if got := reasonOf(verifyErr(t, newVerifier(p, newClock(), ""), p.Token(t, fakes.Claims("u")))); got != "unavailable" {
			t.Fatalf("got %q, want unavailable", got)
		}
	})
	t.Run("cached key keeps working, unknown key is unavailable", func(t *testing.T) {
		t.Parallel()
		p := fakes.NewIdP(t)
		c := newClock()
		v := newVerifier(p, c, "")
		known := p.Token(t, fakes.Claims("u"))
		if err := verifyErr(t, v, known); err != nil {
			t.Fatal(err)
		}
		p.SetStatus(http.StatusBadGateway)
		c.Advance(time.Minute)
		if err := verifyErr(t, v, known); err != nil {
			t.Fatalf("known key during the outage: %v", err)
		}
		if got := reasonOf(verifyErr(t, v, p.UnpublishedToken(t, fakes.Claims("u")))); got != "unavailable" {
			t.Fatalf("unknown key during the outage: %q, want unavailable", got)
		}
		// The failed request counts for the grace period too: no second request at once.
		before := p.Requests()
		_ = verifyErr(t, v, p.UnpublishedToken(t, fakes.Claims("u")))
		if p.Requests() != before {
			t.Errorf("a failed fetch was retried within the grace period")
		}
	})
	t.Run("slow key set times out", func(t *testing.T) {
		t.Parallel()
		p := fakes.NewIdP(t)
		p.SetDelay(5 * time.Second)
		v := NewVerifier(VerifierConfig{
			AllowPlaintext: true, Issuer: fakes.Issuer, URL: p.KeySetURL(), HostHeader: fakes.PublicHost,
			RefetchGrace: time.Second, Timeout: 100 * time.Millisecond, now: newClock().Now,
		})
		start := time.Now()
		if got := reasonOf(verifyErr(t, v, p.Token(t, fakes.Claims("u")))); got != "unavailable" {
			t.Fatalf("got %q, want unavailable", got)
		}
		if took := time.Since(start); took > 2*time.Second {
			t.Errorf("took %s, want the 100 ms timeout", took)
		}
	})
	t.Run("wrong host gets no key set", func(t *testing.T) {
		t.Parallel()
		p := fakes.NewIdP(t)
		v := NewVerifier(VerifierConfig{AllowPlaintext: true, Issuer: fakes.Issuer, URL: p.KeySetURL(), Timeout: time.Second, RefetchGrace: time.Second})
		if got := reasonOf(verifyErr(t, v, p.Token(t, fakes.Claims("u")))); got != "unavailable" {
			t.Fatalf("got %q, want unavailable", got)
		}
	})
	t.Run("bad URL", func(t *testing.T) {
		t.Parallel()
		p := fakes.NewIdP(t)
		v := NewVerifier(VerifierConfig{AllowPlaintext: true, Issuer: fakes.Issuer, URL: "http://[::1", Timeout: time.Second})
		if got := reasonOf(verifyErr(t, v, p.Token(t, fakes.Claims("u")))); got != "unavailable" {
			t.Fatalf("got %q, want unavailable", got)
		}
	})
}

func TestCancelledCallerDoesNotPoisonKeySet(t *testing.T) {
	t.Parallel()
	p := fakes.NewIdP(t)
	p.SetDelay(100 * time.Millisecond)
	v := newVerifier(p, newClock(), "")
	tok := p.Token(t, fakes.Claims("u"))
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Millisecond)
	defer cancel()
	_, _ = v.Verify(ctx, tok)
	// Still inside the grace period: the first caller's cancellation must not have been recorded as the outcome.
	if err := verifyErr(t, v, tok); err != nil {
		t.Fatalf("after a cancelled first caller: %v", err)
	}
	if p.Requests() != 1 {
		t.Errorf("%d key-set requests, want the first one to have completed", p.Requests())
	}
}

func TestMaxKeyAge(t *testing.T) {
	t.Parallel()
	p := fakes.NewIdP(t)
	c := newClock()
	v := newVerifier(p, c, "")
	tok := p.Token(t, fakes.Claims("u"))
	_ = verifyErr(t, v, tok)
	c.Advance(maxKeyAge + time.Second)
	later := fakes.Claims("u")
	later["exp"] = c.Now().Add(time.Minute).Unix()
	if err := verifyErr(t, v, p.Token(t, later)); err != nil {
		t.Fatal(err)
	}
	if p.Requests() != 2 {
		t.Errorf("%d key-set requests, want a refresh after %s", p.Requests(), maxKeyAge)
	}
}

// TestWithdrawnKey pins the availability trade-off: a withdrawn key passes until a fetch succeeds without it.
func TestWithdrawnKey(t *testing.T) {
	t.Parallel()
	for name, outage := range map[string]bool{"key set reachable": false, "key set unreachable": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := fakes.NewIdP(t)
			c := newClock()
			v := newVerifier(p, c, "")
			claims := fakes.Claims("u")
			claims["exp"] = c.Now().Add(3 * maxKeyAge).Unix()
			kid := p.AddKey(t, "RS256")
			tok := p.TokenWith(t, kid, claims)
			if err := verifyErr(t, v, tok); err != nil {
				t.Fatal(err)
			}
			p.Withdraw(kid)
			if outage {
				p.SetStatus(http.StatusBadGateway)
			}
			c.Advance(maxKeyAge + time.Second)
			err := verifyErr(t, v, tok)
			if p.Requests() != 2 {
				t.Errorf("%d key-set requests, want a refresh after %s", p.Requests(), maxKeyAge)
			}
			if !outage {
				if got := reasonOf(err); got != ReasonUnknownKey {
					t.Fatalf("withdrawn key after a successful refresh: %q, want %q", got, ReasonUnknownKey)
				}
				return
			}
			if err != nil {
				t.Fatalf("withdrawn key while the key set is unreachable: %v, want the cached key to pass", err)
			}
			p.SetStatus(0)
			c.Advance(time.Minute)
			if got := reasonOf(verifyErr(t, v, tok)); got != ReasonUnknownKey {
				t.Fatalf("withdrawn key once the key set is back: %q, want %q", got, ReasonUnknownKey)
			}
		})
	}
}

func TestConcurrentFetchOnce(t *testing.T) {
	t.Parallel()
	p := fakes.NewIdP(t)
	p.SetDelay(50 * time.Millisecond)
	v := newVerifier(p, newClock(), "")
	tok := p.Token(t, fakes.Claims("u"))
	var wg sync.WaitGroup
	for range 16 {
		wg.Go(func() {
			if err := verifyErr(t, v, tok); err != nil {
				t.Errorf("verify: %v", err)
			}
		})
	}
	wg.Wait()
	if p.Requests() != 1 {
		t.Errorf("%d key-set requests for 16 concurrent checks, want 1", p.Requests())
	}
}

func TestParseKeySet(t *testing.T) {
	t.Parallel()
	small := `{"kty":"RSA","kid":"s","n":"AQAB","e":"AQAB"}`
	cases := []struct {
		name string
		doc  string
		want int // usable keys, -1 for an error
	}{
		{"not JSON", `nope`, -1},
		{"no keys", `{"keys":[]}`, -1},
		{"only a small key", `{"keys":[` + small + `]}`, -1},
		{"EC key skipped", `{"keys":[{"kty":"EC","kid":"e"}]}`, -1},
		{"encryption key skipped", `{"keys":[{"kty":"RSA","use":"enc","n":"AQAB","e":"AQAB"}]}`, -1},
		{"other algorithm skipped", `{"keys":[{"kty":"RSA","alg":"RS512","n":"AQAB","e":"AQAB"}]}`, -1},
		{"bad base64", `{"keys":[{"kty":"RSA","n":"!!","e":"AQAB"}]}`, -1},
		{"bad exponent base64", `{"keys":[{"kty":"RSA","n":"AQAB","e":"!!"}]}`, -1},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			keys, err := parseKeySet([]byte(c.doc), []string{defaultAlgorithm})
			if c.want < 0 {
				if err == nil {
					t.Fatalf("got %d keys, want an error", len(keys))
				}
				return
			}
			if err != nil || len(keys) != c.want {
				t.Fatalf("got %d keys, %v; want %d", len(keys), err, c.want)
			}
		})
	}
}

func TestOversizedKeySet(t *testing.T) {
	t.Parallel()
	p := fakes.NewIdP(t)
	srv := newRawServer(t, strings.Repeat(" ", maxKeySetSize+1))
	v := NewVerifier(VerifierConfig{AllowPlaintext: true, Issuer: fakes.Issuer, URL: srv, Timeout: time.Second})
	if got := reasonOf(verifyErr(t, v, p.Token(t, fakes.Claims("u")))); got != "unavailable" {
		t.Fatalf("got %q, want unavailable", got)
	}
}

func TestRejectionMessage(t *testing.T) {
	t.Parallel()
	if got := (&Rejection{ReasonMalformed}).Error(); !strings.Contains(got, ReasonMalformed) {
		t.Errorf("message %q lacks the reason", got)
	}
}

func TestPlaintextKeySetRefused(t *testing.T) {
	t.Parallel()
	p := fakes.NewIdP(t)
	v := NewVerifier(VerifierConfig{Issuer: fakes.Issuer, URL: p.KeySetURL(), HostHeader: fakes.PublicHost, Timeout: time.Second, RefetchGrace: time.Second})
	if got := reasonOf(verifyErr(t, v, p.Token(t, fakes.Claims("u")))); got != "unavailable" {
		t.Fatalf("got %q, want unavailable", got)
	}
	if p.Requests() != 0 {
		t.Errorf("an http key set was fetched without AllowPlaintext")
	}
}

func TestRedirectToPlaintextRefused(t *testing.T) {
	t.Parallel()
	p := fakes.NewIdP(t)
	srv := httptest.NewTLSServer(http.RedirectHandler(p.KeySetURL(), http.StatusFound))
	t.Cleanup(srv.Close)
	v := NewVerifier(VerifierConfig{
		AllowPlaintext: true, Issuer: fakes.Issuer, URL: srv.URL + "/keys", HostHeader: fakes.PublicHost,
		Timeout: time.Second, RefetchGrace: time.Second, Client: srv.Client(),
	})
	if got := reasonOf(verifyErr(t, v, p.Token(t, fakes.Claims("u")))); got != "unavailable" {
		t.Fatalf("got %q, want unavailable", got)
	}
	if p.Requests() != 0 {
		t.Errorf("the key set was fetched over the redirect from https to http")
	}
}

func TestCheckRedirect(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name, from, to string
		allowPlaintext bool
		hops           int
		ok             bool
	}{
		{"same host over https", "https://idp.test/keys", "https://idp.test/v2/keys", false, 1, true},
		{"same host in other case", "https://idp.test/keys", "https://IDP.test/v2/keys", false, 1, true},
		{"another host", "https://idp.test/keys", "https://other.test/keys", false, 1, false},
		{"another port", "https://idp.test/keys", "https://idp.test:8443/keys", false, 1, false},
		{"https to http", "https://idp.test/keys", "http://idp.test/keys", true, 1, false},
		{"http to http with plaintext allowed", "http://idp.test/keys", "http://idp.test/v2/keys", true, 1, true},
		{"http to http without plaintext allowed", "http://idp.test/keys", "http://idp.test/v2/keys", false, 1, false},
		{"http to https", "http://idp.test/keys", "https://idp.test/keys", true, 1, true},
		{"too many redirects", "https://idp.test/keys", "https://idp.test/v2/keys", false, maxRedirects, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			via := make([]*http.Request, c.hops)
			for i := range via {
				via[i] = httptest.NewRequest(http.MethodGet, c.from, http.NoBody)
			}
			err := checkRedirect(c.allowPlaintext)(httptest.NewRequest(http.MethodGet, c.to, http.NoBody), via)
			if (err == nil) != c.ok {
				t.Fatalf("error %v, want success %t", err, c.ok)
			}
		})
	}
}
