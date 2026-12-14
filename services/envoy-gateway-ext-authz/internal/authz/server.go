// Package authz answers Envoy's ext_authz Check calls. A Server serves one auth mode, and every request it cannot
// positively authenticate is refused, whatever went wrong.
package authz

import (
	"context"
	"log/slog"
	"time"

	authv3 "github.com/envoyproxy/go-control-plane/envoy/service/auth/v3"

	"github.com/Unique-AG/envoy-gateway-extensions/services/envoy-gateway-ext-authz/internal/metrics"
)

// Auth modes, one per gRPC port, and the metrics label of each.
const (
	ModeJWT    = "jwt"
	ModeAPIKey = "api_key"
)

// Refusal reasons every mode uses.
const (
	ReasonMissingCredential   = "missing_credential"
	ReasonMultipleCredentials = "multiple_credentials"
)

// reasonInternal refuses a request the server could not decide, a panic included.
const reasonInternal = "internal_error"

const (
	outcomeDenied      = metrics.OutcomeDenied
	outcomeUnavailable = metrics.OutcomeUnavailable
)

// Server implements the ext_authz service for one mode.
type Server struct {
	authv3.UnimplementedAuthorizationServer
	mode    string
	decider Decider
	metrics *metrics.Metrics
	log     *slog.Logger
	// timeout bounds a whole Check, so the proxy's own timeout only has to stay above one dependency timeout.
	timeout time.Duration
}

// Decider decides the requests of one mode. A request it cannot positively authenticate is refused.
type Decider interface {
	Decide(ctx context.Context, r Request) Decision
}

// Common are the settings every mode needs.
type Common struct {
	Metrics *metrics.Metrics
	Log     *slog.Logger
	// DependencyTimeout bounds one dependency call and a whole Check: a second call in a row gets what is left.
	DependencyTimeout time.Duration
}

// NewServer returns the server of mode, which labels its metrics and logs, deciding with d.
func NewServer(mode string, c Common, d Decider) *Server {
	return &Server{mode: mode, decider: d, metrics: c.Metrics, log: c.Log.With("mode", mode), timeout: c.DependencyTimeout}
}

// Check decides one request. It never returns an error: Envoy would apply its own failure policy, and the service's
// refusal is the answer it wants.
func (s *Server) Check(ctx context.Context, in *authv3.CheckRequest) (resp *authv3.CheckResponse, _ error) {
	start := time.Now()
	ctx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()
	d := Forbidden(reasonInternal)
	defer func() {
		if p := recover(); p != nil {
			s.log.Error("check panicked", "panic", p)
			d = Forbidden(reasonInternal)
			resp = d.toCheckResponse()
		}
		s.metrics.Decision(s.mode, d.outcome, d.reason, time.Since(start))
		s.log.Debug("check", "outcome", d.outcome, "reason", d.reason, "status", d.status)
	}()
	d = s.decider.Decide(ctx, parseRequest(in))
	return d.toCheckResponse(), nil
}
