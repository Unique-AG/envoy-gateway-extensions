package authmode

import (
	"testing"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	"github.com/Unique-AG/envoy-gateway-extensions/test/e2e/internal/sandbox"
)

// healthCall is the answer of one health check through the gateway: the gRPC status and the headers the echo app returned.
type healthCall struct {
	code   codes.Code
	header metadata.MD
}

// TestT57GRPCRouteDecidedLikeHTTPRoute checks that a GRPCRoute gets the same decision as an HTTPRoute: the JWT mode
// without an annotation, with the identity at the backend, and the mode its annotation names.
func TestT57GRPCRouteDecidedLikeHTTPRoute(t *testing.T) {
	env := sandbox.Get(t)
	env.Run(t, "T-57", func(r *sandbox.Recorder) {
		if !env.Cfg.GRPCRoutes {
			r.Skipf("GATEWAY_GRPC_ROUTES is not true: the gateway decides no GRPCRoute")
		}
		f := newFixture(r, env, sandbox.TestRoute{
			Namespace: sandbox.RouteNamespace, Name: "e2e-t57", Host: sandbox.WildcardHost(env.Cfg.Domain, "e2e-t57"),
			Backend: sandbox.EchoApp, BackendPort: sandbox.EchoServicePort, GRPC: true,
		})
		health := healthpb.NewHealthClient(env.GRPCConn(r, f.route.Host))
		check := func(md ...string) healthCall {
			var header metadata.MD
			_, err := health.Check(metadata.AppendToOutgoingContext(r.Context(), md...), &healthpb.HealthCheckRequest{}, grpc.Header(&header))
			return healthCall{code: status.Code(err), header: header}
		}
		await := func(what string, want codes.Code, md ...string) healthCall {
			var last healthCall
			if !sandbox.Eventually(r, env.Cfg.ReadyTimeout, func() bool {
				last = check(md...)
				return last.code == want
			}) {
				r.Fatalf("%s: the call still ended with %v, want %v", what, last.code, want)
			}
			return last
		}
		bearer := []string{"authorization", "Bearer " + f.token}
		echoed := func(c healthCall) []string { return c.header.Get(sandbox.GRPCEchoPrefix + "x-user-id") }

		await("without an annotation, a call without credentials", codes.Unauthenticated)
		if c := check(bearer...); c.code != codes.OK || len(echoed(c)) != 1 || echoed(c)[0] != sandbox.UserID {
			r.Errorf("without an annotation, a valid token: %v with x-user-id %v, want OK with %s", c.code, echoed(c), sandbox.UserID)
		}

		f.annotate(ptr(sandbox.RouteModeBlocked))
		await("blocked, a valid token", codes.PermissionDenied, bearer...)

		f.annotate(ptr(sandbox.RouteModePublic))
		c := await("public, a call without credentials", codes.OK, "x-user-id", "spoofed")
		if got := echoed(c); len(got) != 0 {
			r.Errorf("public, a spoofed x-user-id reached the backend as %v", got)
		}
	})
}
