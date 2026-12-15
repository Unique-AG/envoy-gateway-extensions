package jwt

import (
	"io"
	"log/slog"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/Unique-AG/envoy-gateway-extensions/services/envoy-gateway-ext-authz/internal/authz"
	"github.com/Unique-AG/envoy-gateway-extensions/services/envoy-gateway-ext-authz/internal/metrics"
	"github.com/Unique-AG/envoy-gateway-extensions/services/envoy-gateway-ext-authz/internal/testutil"
	"github.com/Unique-AG/envoy-gateway-extensions/services/envoy-gateway-ext-authz/internal/testutil/fakes"
)

// benchVerifier verifies the tokens of p, RS256 and ES256, and fetches the key set in the calling goroutine.
func benchVerifier(p *fakes.IdP, grace time.Duration) *Verifier {
	return NewVerifier(VerifierConfig{
		AllowPlaintext: true, Issuer: fakes.Issuer, Algorithms: []string{"RS256", "ES256"}, URL: p.KeySetURL(),
		HostHeader: fakes.PublicHost, RefetchGrace: grace, Timeout: time.Second, Client: p.InProcessClient(),
	})
}

func BenchmarkCheck(b *testing.B) {
	cases := []struct {
		name, alg string
		token     func(*fakes.IdP) string
		status    int // 0: allowed
	}{
		{"RS256/allowed", "RS256", func(p *fakes.IdP) string { return p.Token(b, fakes.Claims("user-1")) }, 0},
		{"ES256/allowed", "ES256", func(p *fakes.IdP) string { return p.Token(b, fakes.Claims("user-1")) }, 0},
		{"RS256/refused_bad_signature", "RS256", func(*fakes.IdP) string {
			return fakes.Sign(b, "RS256", fakes.NewSigner(b, "RS256"), "key-1", fakes.Claims("user-1"))
		}, http.StatusUnauthorized},
		{"refused_missing_token", "RS256", func(*fakes.IdP) string { return "" }, http.StatusUnauthorized},
	}
	for _, c := range cases {
		b.Run(c.name, func(b *testing.B) {
			p := fakes.NewIdPFor(b, c.alg)
			common := authz.Common{Metrics: metrics.New(), Log: slog.New(slog.NewTextHandler(io.Discard, nil)), DependencyTimeout: time.Second}
			srv := authz.NewServer(authz.ModeJWT, common, New(Options{Common: common, Verifier: benchVerifier(p, 10*time.Second), ProjectID: fakes.ProjectID}))
			client := testutil.ServeInMemory(b, srv)
			headers := map[string]string{"accept": "application/json"}
			if token := c.token(p); token != "" {
				headers = testutil.With(headers, "authorization", "Bearer "+token)
			}
			in := testutil.HTTPRequest{Path: echoPath, Headers: headers}.Proto()
			// The first Check fetches the key set and proves the expected outcome.
			resp, err := client.Check(b.Context(), in)
			if err != nil {
				b.Fatal(err)
			}
			if got := int(resp.GetDeniedResponse().GetStatus().GetCode()); got != c.status {
				b.Fatalf("status %d, want %d (0: allowed)", got, c.status)
			}
			b.ReportAllocs()
			for b.Loop() {
				if _, err := client.Check(b.Context(), in); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

func BenchmarkVerify(b *testing.B) {
	for _, alg := range []string{"RS256", "ES256"} {
		b.Run(alg+"/cached_key", func(b *testing.B) {
			p := fakes.NewIdPFor(b, alg)
			v := benchVerifier(p, 10*time.Second)
			token := p.Token(b, fakes.Claims("user-1"))
			if _, err := v.Verify(b.Context(), token); err != nil {
				b.Fatal(err)
			}
			b.ReportAllocs()
			for b.Loop() {
				if _, err := v.Verify(b.Context(), token); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
	// Without a grace period every token that names an unknown key fetches and parses the key set again.
	b.Run("RS256/unknown_key_refresh", func(b *testing.B) {
		p := fakes.NewIdP(b)
		v := benchVerifier(p, 0)
		token := p.UnpublishedToken(b, fakes.Claims("user-1"))
		if _, err := v.Verify(b.Context(), token); reasonOf(err) != ReasonUnknownKey {
			b.Fatalf("got %v, want the unknown key refused", err)
		}
		before := p.Requests()
		b.ReportAllocs()
		for b.Loop() {
			_, _ = v.Verify(b.Context(), token)
		}
		if p.Requests() == before {
			b.Fatal("no key-set request: the refresh path was not measured")
		}
	})
}

// BenchmarkKeySetLookup measures the cached key lookup of many concurrent Checks, alone and while another caller
// refreshes the key set in a loop, which holds the write lock for each swap.
func BenchmarkKeySetLookup(b *testing.B) {
	for _, refreshing := range []bool{false, true} {
		name := "idle"
		if refreshing {
			name = "while_refreshing"
		}
		b.Run(name, func(b *testing.B) {
			p := fakes.NewIdP(b)
			v := benchVerifier(p, 10*time.Second)
			ctx := b.Context()
			if _, err := v.keysFor(ctx, "key-1"); err != nil {
				b.Fatal(err)
			}
			stop := make(chan struct{})
			var wg sync.WaitGroup
			if refreshing {
				wg.Go(func() {
					for {
						select {
						case <-stop:
							return
						default:
							v.refresh(ctx, v.snapshot().attempted)
						}
					}
				})
			}
			b.ReportAllocs()
			b.ResetTimer()
			b.RunParallel(func(pb *testing.PB) {
				for pb.Next() {
					if _, err := v.keysFor(ctx, "key-1"); err != nil {
						b.Error(err)
						return
					}
				}
			})
			b.StopTimer()
			close(stop)
			wg.Wait()
		})
	}
}
