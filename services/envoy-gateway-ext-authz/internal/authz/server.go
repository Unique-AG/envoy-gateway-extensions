// Package authz answers Envoy's ext_authz Check calls. A Server serves one auth mode, and every request it cannot
// positively authenticate is refused, whatever went wrong.
package authz

import (
	"context"
	"log/slog"
	"time"

	authv3 "github.com/envoyproxy/go-control-plane/envoy/service/auth/v3"

	"github.com/Unique-AG/envoy-gateway-extensions/services/envoy-gateway-ext-authz/internal/apprepo"
	"github.com/Unique-AG/envoy-gateway-extensions/services/envoy-gateway-ext-authz/internal/keyset"
	"github.com/Unique-AG/envoy-gateway-extensions/services/envoy-gateway-ext-authz/internal/metrics"
	"github.com/Unique-AG/envoy-gateway-extensions/services/envoy-gateway-ext-authz/internal/ticket"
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

// Refusal reasons of this package; the token and ticket reasons come from keyset and ticket.
const (
	reasonMissingHeaders     = "missing_required_headers"
	reasonInvalidIdentity    = "invalid_identity"
	reasonKeyRejected        = "api_key_rejected"
	reasonKeySetUnavailable  = "key_set_unavailable"
	reasonAppRepoUnavailable = "app_repository_unavailable"
	reasonAppRepoMissing     = "app_repository_not_configured"
	reasonTicketPath         = "ticket_unexpected_path"
	reasonTicketNotUpgrade   = "ticket_not_upgrade"
	reasonTicketOrigin       = "ticket_origin_rejected"
	reasonTicketStore        = "ticket_store_unavailable"
	reasonInternal           = "internal_error"
)

const (
	outcomeAllowed     = metrics.OutcomeAllowed
	outcomeDenied      = metrics.OutcomeDenied
	outcomeUnavailable = metrics.OutcomeUnavailable
)

// Query parameters that carry credentials.
const (
	tokenParam  = "token"
	apiKeyParam = "apiKey"
	ticketParam = "ticket"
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

// JWTOptions configure the JWT mode.
type JWTOptions struct {
	Common
	Verifier  *keyset.Verifier
	ProjectID string // replaces ProjectIDPlaceholder in the roles claim's name
	Claims    Claims // the claims of the identity; empty names take those of DefaultClaims
	Tickets   *Tickets
}

// Tickets configure the WebSocket tickets of the JWT mode; nil turns them off.
type Tickets struct {
	Service            *ticket.Service
	MintPathSuffix     string
	RedeemPaths        []string
	RedeemPathSuffixes []string
	AllowedOrigins     []string // empty: any Origin
}

// APIKeyOptions configure the API-key mode; a nil Client refuses every request.
type APIKeyOptions struct {
	Common
	Client *apprepo.Client
}

// NewJWT returns the JWT mode: bearer tokens and ?token=, plus ticket mint and redeem when Tickets is set.
func NewJWT(o JWTOptions) *Server {
	j := &jwtMode{o: o, claims: o.Claims.Effective(o.ProjectID)}
	return NewServer(ModeJWT, o.Common, j)
}

// NewAPIKey returns the API-key mode: the key from the bearer header or ?apiKey=, checked by the app repository.
func NewAPIKey(o APIKeyOptions) *Server {
	a := &apiKeyMode{o: o}
	return NewServer(ModeAPIKey, o.Common, a)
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
