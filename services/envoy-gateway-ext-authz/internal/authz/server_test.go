package authz

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"testing"
	"time"

	authv3 "github.com/envoyproxy/go-control-plane/envoy/service/auth/v3"
	"google.golang.org/genproto/googleapis/rpc/code"

	"github.com/Unique-AG/envoy-gateway-extensions/services/envoy-gateway-ext-authz/internal/metrics"
	"github.com/Unique-AG/envoy-gateway-extensions/services/envoy-gateway-ext-authz/internal/testutil"
)

// deciderFunc decides with a function.
type deciderFunc func(context.Context, Request) Decision

func (f deciderFunc) Decide(ctx context.Context, r Request) Decision { return f(ctx, r) }

func TestCheckBudget(t *testing.T) {
	t.Parallel()
	const budget = 50 * time.Millisecond
	var left time.Duration
	srv := NewServer(ModeJWT, Common{Metrics: metrics.New(), Log: slog.New(slog.NewTextHandler(io.Discard, nil)), DependencyTimeout: budget},
		deciderFunc(func(ctx context.Context, _ Request) Decision {
			deadline, _ := ctx.Deadline()
			left = time.Until(deadline)
			return Forbidden(reasonInternal)
		}))
	if _, err := srv.Check(t.Context(), &authv3.CheckRequest{}); err != nil {
		t.Fatal(err)
	}
	if left <= 0 || left > budget {
		t.Errorf("a Check has %s left, want at most the dependency timeout %s", left, budget)
	}
}

// serve runs a server of the JWT mode label that answers every request with d.
func serve(t *testing.T, m *metrics.Metrics, d Decision) authv3.AuthorizationClient {
	t.Helper()
	common := Common{Metrics: m, Log: slog.New(slog.NewTextHandler(io.Discard, nil)), DependencyTimeout: time.Second}
	return testutil.ServeInMemory(t, NewServer(ModeJWT, common, deciderFunc(func(context.Context, Request) Decision { return d })))
}

func TestRefusals(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		d       Decision
		status  int
		grpc    code.Code
		body    string
		outcome string
		reason  string
		denials float64
	}{
		{"unauthorized", Unauthorized("r1"), http.StatusUnauthorized, code.Code_UNAUTHENTICATED, `{"message":"Unauthorized"}`, metrics.OutcomeDenied, "r1", 1},
		{"forbidden", Forbidden("r2"), http.StatusForbidden, code.Code_PERMISSION_DENIED, `{"message":"Forbidden"}`, metrics.OutcomeUnavailable, "r2", 1},
		{"deny", Deny("r4"), http.StatusForbidden, code.Code_PERMISSION_DENIED, `{"message":"Forbidden"}`, metrics.OutcomeDenied, "r4", 1},
		{"unavailable", Unavailable("r3"), http.StatusServiceUnavailable, code.Code_UNAVAILABLE, `{"message":"Service Unavailable"}`, metrics.OutcomeUnavailable, "r3", 1},
		{"answer", Answer(map[string]int{"n": 1}, metrics.OutcomeTicketMinted), http.StatusOK, code.Code_PERMISSION_DENIED, `{"n":1}`, metrics.OutcomeTicketMinted, "", 0},
		{"answer that cannot be encoded", Answer(func() {}, metrics.OutcomeTicketMinted), http.StatusServiceUnavailable, code.Code_UNAVAILABLE, `{"message":"Service Unavailable"}`, metrics.OutcomeUnavailable, reasonInternal, 1},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			resp := c.d.toCheckResponse()
			if got := code.Code(resp.GetStatus().GetCode()); got != c.grpc {
				t.Errorf("gRPC status %v, want %v", got, c.grpc)
			}
			m := metrics.New()
			got := testutil.Check(t, serve(t, m, c.d), testutil.HTTPRequest{Path: "/x"})
			if got.Allowed || got.Status != c.status || got.Body != c.body {
				t.Errorf("allowed %t, %d %s; want refused with %d %s", got.Allowed, got.Status, got.Body, c.status, c.body)
			}
			if got.AnswerHeaders["content-type"] != "application/json" || got.AnswerHeaders["cache-control"] != "no-store" {
				t.Errorf("answer headers %v", got.AnswerHeaders)
			}
			if n := testutil.Counter(t, m.Handler(), "ext_authz_decisions_total", map[string]string{"mode": ModeJWT, "outcome": c.outcome}); n != 1 {
				t.Errorf("decisions with outcome %s: %v, want 1", c.outcome, n)
			}
			n := testutil.Counter(t, m.Handler(), "ext_authz_denials_total", map[string]string{"mode": ModeJWT, "reason": c.reason})
			if n != c.denials {
				t.Errorf("denials with reason %q: %v, want %v", c.reason, n, c.denials)
			}
		})
	}
}

func TestAllowWith(t *testing.T) {
	t.Parallel()
	set := map[string]string{"x-user-id": "u", "x-company-id": "c"}
	got := testutil.Check(t, serve(t, metrics.New(), AllowWith(set, metrics.OutcomeAllowed).RemoveQuery("ticket")), testutil.HTTPRequest{Path: "/x"})
	testutil.ExpectAllowed(t, got, set)
	if !slices.Equal(got.RemoveQuery, []string{"ticket"}) {
		t.Errorf("query parameters removed %v, want [ticket]", got.RemoveQuery)
	}
	plain := testutil.Check(t, serve(t, metrics.New(), AllowWith(nil, metrics.OutcomeAllowed)), testutil.HTTPRequest{Path: "/x"})
	testutil.ExpectAllowed(t, plain, map[string]string{})
	if plain.Path != "" {
		t.Errorf("path set to %q, want none", plain.Path)
	}
	moved := testutil.Check(t, serve(t, metrics.New(), AllowWith(set, metrics.OutcomeAllowed).SetPath("/y?a=1")), testutil.HTTPRequest{Path: "/x"})
	testutil.ExpectAllowed(t, moved, set)
	if moved.Path != "/y?a=1" {
		t.Errorf("path set to %q, want /y?a=1", moved.Path)
	}
	if len(plain.RemoveQuery) != 0 {
		t.Errorf("query parameters removed %v, want none", plain.RemoveQuery)
	}
}

// routerFunc routes with a function.
type routerFunc func(Request) Route

func (f routerFunc) Route(r Request) Route { return f(r) }

// A router server labels each decision with the mode its Route names and bounds the Check by the Route's timeout.
func TestRouterServer(t *testing.T) {
	t.Parallel()
	m := metrics.New()
	common := Common{Metrics: m, Log: slog.New(slog.NewTextHandler(io.Discard, nil)), DependencyTimeout: time.Hour}
	var left time.Duration
	srv := NewRouterServer(common, routerFunc(func(r Request) Route {
		if r.RouteMetadata() == nil {
			return Route{Mode: ModePublic, Decider: deciderFunc(func(context.Context, Request) Decision {
				return AllowWith(nil, metrics.OutcomeAllowed)
			}), Timeout: time.Second}
		}
		return Route{
			Mode: ModeBlocked, Name: "apps/r", Timeout: 50 * time.Millisecond,
			Decider: deciderFunc(func(ctx context.Context, _ Request) Decision {
				deadline, _ := ctx.Deadline()
				left = time.Until(deadline)
				return Deny("route_blocked")
			}),
		}
	}))
	client := testutil.ServeInMemory(t, srv)
	testutil.ExpectAllowed(t, testutil.Check(t, client, testutil.HTTPRequest{Path: "/x", Headers: testutil.SpoofAll(nil)}), map[string]string{})
	got := testutil.Check(t, client, testutil.HTTPRequest{Path: "/x", Route: testutil.RouteMetadata("apps", "r", nil)})
	testutil.ExpectRefused(t, got, http.StatusForbidden, "")
	if left <= 0 || left > 50*time.Millisecond {
		t.Errorf("the Check had %s left, want at most the route's 50ms", left)
	}
	for _, c := range []struct{ mode, outcome string }{{ModePublic, metrics.OutcomeAllowed}, {ModeBlocked, metrics.OutcomeDenied}} {
		if n := testutil.Counter(t, m.Handler(), "ext_authz_decisions_total", map[string]string{"mode": c.mode, "outcome": c.outcome}); n != 1 {
			t.Errorf("decisions of mode %s: %v, want 1", c.mode, n)
		}
	}
}

// A router that panics refuses the request like a decider that panics, under the label of a request without a mode.
func TestRouterPanic(t *testing.T) {
	t.Parallel()
	m := metrics.New()
	common := Common{Metrics: m, Log: slog.New(slog.NewTextHandler(io.Discard, nil)), DependencyTimeout: time.Second}
	client := testutil.ServeInMemory(t, NewRouterServer(common, routerFunc(func(Request) Route { panic("routing") })))
	testutil.ExpectRefused(t, testutil.Check(t, client, testutil.HTTPRequest{Path: "/x"}), http.StatusForbidden, "")
	if n := testutil.Counter(t, m.Handler(), "ext_authz_denials_total", map[string]string{"mode": ModeInvalid, "reason": reasonInternal}); n != 1 {
		t.Errorf("internal errors under mode %s: %v, want 1", ModeInvalid, n)
	}
}
