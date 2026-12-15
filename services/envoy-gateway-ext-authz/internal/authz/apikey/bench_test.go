package apikey

import (
	"io"
	"log/slog"
	"net/http"
	"testing"
	"time"

	"github.com/Unique-AG/envoy-gateway-extensions/services/envoy-gateway-ext-authz/internal/authz"
	"github.com/Unique-AG/envoy-gateway-extensions/services/envoy-gateway-ext-authz/internal/metrics"
	"github.com/Unique-AG/envoy-gateway-extensions/services/envoy-gateway-ext-authz/internal/testutil"
	"github.com/Unique-AG/envoy-gateway-extensions/services/envoy-gateway-ext-authz/internal/testutil/fakes"
)

// BenchmarkCheck runs the API-key mode over in-memory gRPC; the API key validator answers in the calling goroutine,
// so the numbers hold the service's own work and the HTTP client, not a network round trip.
func BenchmarkCheck(b *testing.B) {
	cases := []struct {
		name   string
		r      req
		status int // 0: allowed
	}{
		{"allowed", apiKeyRequest("valid-key"), 0},
		{"refused_by_validator", apiKeyRequest("revoked-key"), http.StatusUnauthorized},
		{"refused_missing_key", req{Path: versionedPath, Headers: map[string]string{"x-app-id": "example-app", "x-company-id": "example-company"}}, http.StatusUnauthorized},
	}
	for _, c := range cases {
		b.Run(c.name, func(b *testing.B) {
			v := fakes.NewAPIKeyValidator(b)
			common := authz.Common{Metrics: metrics.New(), Log: slog.New(slog.NewTextHandler(io.Discard, nil)), DependencyTimeout: time.Second}
			client, err := NewClient(v.URL(), "", time.Second, v.InProcessClient(), true)
			if err != nil {
				b.Fatal(err)
			}
			grpcClient := testutil.ServeInMemory(b, authz.NewServer(authz.ModeAPIKey, common, New(Options{Common: common, Client: client})))
			in := c.r.Proto()
			resp, err := grpcClient.Check(b.Context(), in)
			if err != nil {
				b.Fatal(err)
			}
			if got := int(resp.GetDeniedResponse().GetStatus().GetCode()); got != c.status {
				b.Fatalf("status %d, want %d (0: allowed)", got, c.status)
			}
			b.ReportAllocs()
			for b.Loop() {
				if _, err := grpcClient.Check(b.Context(), in); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
