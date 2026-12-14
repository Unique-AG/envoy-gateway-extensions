package keyset

import (
	"errors"
	"testing"
	"time"

	"github.com/Unique-AG/envoy-gateway-extensions/services/envoy-gateway-ext-authz/internal/testutil/fakes"
)

// FuzzVerify sends arbitrary tokens: the answer is a Rejection, ErrUnavailable or a token's claims with the subject;
// never a panic or another error.
func FuzzVerify(f *testing.F) {
	p := fakes.NewIdP(f)
	v := New(Config{AllowPlaintext: true, Issuer: fakes.Issuer, URL: p.KeySetURL(), HostHeader: fakes.PublicHost, RefetchGrace: time.Minute, Timeout: time.Second})
	f.Add(p.Token(f, fakes.Claims("seed-user")))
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
		case errors.As(err, &rej), errors.Is(err, ErrUnavailable):
		default:
			t.Fatalf("unexpected error for %q: %v", token, err)
		}
	})
}
