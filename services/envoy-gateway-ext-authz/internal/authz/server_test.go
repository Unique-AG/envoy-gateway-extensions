package authz

import (
	"context"
	"io"
	"log/slog"
	"testing"
	"time"

	authv3 "github.com/envoyproxy/go-control-plane/envoy/service/auth/v3"

	"github.com/Unique-AG/envoy-gateway-extensions/services/envoy-gateway-ext-authz/internal/metrics"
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
