package routemode

import (
	"io"
	"log/slog"
	"testing"
	"time"

	corev3 "github.com/envoyproxy/go-control-plane/envoy/config/core/v3"

	"github.com/Unique-AG/envoy-gateway-extensions/services/envoy-gateway-ext-authz/internal/authz"
	"github.com/Unique-AG/envoy-gateway-extensions/services/envoy-gateway-ext-authz/internal/metrics"
	"github.com/Unique-AG/envoy-gateway-extensions/services/envoy-gateway-ext-authz/internal/testutil"
)

// benchRoutes are the route metadata shapes a Check carries, with the metadata Envoy Gateway attaches to every route.
func benchRoutes() []struct {
	name  string
	route *corev3.Metadata
} {
	return []struct {
		name  string
		route *corev3.Metadata
	}{
		{"no_metadata", nil},
		{"no_annotation", testutil.RouteMetadata("apps", "sandbox-echo-default", nil)},
		{"api_key", testutil.RouteMetadata("apps", "sandbox-echo-versioned", annotated(APIKey))},
		{"public", testutil.RouteMetadata("apps", "sandbox-echo-probe", annotated(Public))},
		{"not_granted", testutil.RouteMetadata("team", "r", annotated(Public))},
		{"misspelt", testutil.RouteMetadata("apps", "r", annotated("pubic"))},
	}
}

func benchRouter(b *testing.B) *Router {
	b.Helper()
	r, err := New(Options{
		JWT:    Mode{Decider: refuse("x"), Timeout: time.Second},
		APIKey: Mode{Decider: refuse("x"), Timeout: time.Second},
		Grants: map[string][]string{"apps": {APIKey, Public, Blocked}, "idp": {Public}, "ops": {Public}, "system": {Public}},
	})
	if err != nil {
		b.Fatal(err)
	}
	return r
}

// BenchmarkRoute is the cost the routing adds to every Check: reading the route metadata and checking the grant.
func BenchmarkRoute(b *testing.B) {
	r := benchRouter(b)
	for _, c := range benchRoutes() {
		b.Run(c.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				_ = r.route(c.route)
			}
		})
	}
}

// BenchmarkCheckPublic runs a whole Check of a public route over in-memory gRPC: the routing, the answer that removes
// the client's identity headers and the metrics.
func BenchmarkCheckPublic(b *testing.B) {
	common := authz.Common{Metrics: metrics.New(), Log: slog.New(slog.NewTextHandler(io.Discard, nil)), DependencyTimeout: time.Second}
	client := testutil.ServeInMemory(b, authz.NewRouterServer(common, benchRouter(b)))
	in := testutil.HTTPRequest{
		Path: "/sandbox-echo/probe", Headers: testutil.SpoofAll(nil),
		Route: testutil.RouteMetadata("apps", "sandbox-echo-probe", annotated(Public)),
	}.Proto()
	b.ReportAllocs()
	for b.Loop() {
		resp, err := client.Check(b.Context(), in)
		if err != nil || resp.GetOkResponse() == nil {
			b.Fatalf("%v %v, want allowed", resp, err)
		}
	}
}
