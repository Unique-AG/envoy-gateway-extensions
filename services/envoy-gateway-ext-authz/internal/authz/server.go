// Package authz answers Envoy's ext_authz Check calls. A Server decides each request in the auth mode its Router picks,
// and every request it cannot positively authenticate is refused, whatever went wrong.
package authz

import (
	"context"
	"log/slog"
	"time"

	authv3 "github.com/envoyproxy/go-control-plane/envoy/service/auth/v3"

	"github.com/Unique-AG/envoy-gateway-extensions/services/envoy-gateway-ext-authz/internal/metrics"
)

// The metrics label of each auth mode, and of a request whose route names no valid mode.
const (
	ModeJWT     = "jwt"
	ModeAPIKey  = "api_key"
	ModePublic  = "public"
	ModeBlocked = "blocked"
	ModeInvalid = "invalid"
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

// Server implements the ext_authz service.
type Server struct {
	authv3.UnimplementedAuthorizationServer
	router  Router
	metrics *metrics.Metrics
	log     *slog.Logger
}

// Decider decides the requests of one mode. A request it cannot positively authenticate is refused.
type Decider interface {
	Decide(ctx context.Context, r Request) Decision
}

// Route is how one request is decided: the mode that labels its metrics and logs, its decider, and the time a whole
// Check may take, so the proxy's own timeout only has to stay above the longest one.
type Route struct {
	Mode    string
	Decider Decider
	Timeout time.Duration
	// Namespace and Name identify the route in the debug log; empty when unknown.
	Namespace, Name string
}

// Router picks the Route of a request. It never fails: a request it cannot place gets a Route that refuses it.
type Router interface {
	Route(r Request) Route
}

// Common are the settings every mode needs.
type Common struct {
	Metrics *metrics.Metrics
	Log     *slog.Logger
	// DependencyTimeout bounds one dependency call and a whole Check: a second call in a row gets what is left.
	DependencyTimeout time.Duration
}

// fixed routes every request to one mode.
type fixed Route

func (f fixed) Route(Request) Route { return Route(f) }

// NewServer returns a server that decides every request in mode with d, within c.DependencyTimeout.
func NewServer(mode string, c Common, d Decider) *Server {
	return NewRouterServer(c, fixed{Mode: mode, Decider: d, Timeout: c.DependencyTimeout})
}

// NewRouterServer returns a server that decides each request in the Route r picks for it.
func NewRouterServer(c Common, r Router) *Server {
	return &Server{router: r, metrics: c.Metrics, log: c.Log}
}

// Check decides one request. It never returns an error: Envoy would apply its own failure policy, and the service's
// refusal is the answer it wants.
func (s *Server) Check(ctx context.Context, in *authv3.CheckRequest) (resp *authv3.CheckResponse, _ error) {
	start := time.Now()
	route := Route{Mode: ModeInvalid}
	d := Forbidden(reasonInternal)
	defer func() {
		if p := recover(); p != nil {
			s.log.Error("check panicked", "mode", route.Mode, "panic", p)
			d = Forbidden(reasonInternal)
			resp = d.toCheckResponse()
		}
		s.metrics.Decision(route.Mode, d.outcome, d.reason, time.Since(start))
		s.log.Debug("check", "mode", route.Mode, "namespace", route.Namespace, "route", route.Name, "outcome", d.outcome, "reason", d.reason, "status", d.status)
	}()
	r := parseRequest(in)
	route = s.router.Route(r)
	ctx, cancel := context.WithTimeout(ctx, route.Timeout)
	defer cancel()
	d = route.Decider.Decide(ctx, r)
	return d.toCheckResponse(), nil
}
