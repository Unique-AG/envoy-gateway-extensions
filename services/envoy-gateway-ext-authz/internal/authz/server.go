// Package authz answers Envoy's ext_authz Check calls. A Server serves one auth mode, and every request it cannot
// positively authenticate is refused, whatever went wrong.
package authz

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"

	authv3 "github.com/envoyproxy/go-control-plane/envoy/service/auth/v3"
	"github.com/golang-jwt/jwt/v5"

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

// Refusal reasons of this package; the token and ticket reasons come from keyset and ticket.
const (
	reasonMissingCredential   = "missing_credential"
	reasonMultipleCredentials = "multiple_credentials"
	reasonMissingHeaders      = "missing_required_headers"
	reasonInvalidIdentity     = "invalid_identity"
	reasonKeyRejected         = "api_key_rejected"
	reasonKeySetUnavailable   = "key_set_unavailable"
	reasonAppRepoUnavailable  = "app_repository_unavailable"
	reasonAppRepoMissing      = "app_repository_not_configured"
	reasonTicketPath          = "ticket_unexpected_path"
	reasonTicketNotUpgrade    = "ticket_not_upgrade"
	reasonTicketOrigin        = "ticket_origin_rejected"
	reasonTicketStore         = "ticket_store_unavailable"
	reasonInternal            = "internal_error"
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
	decide  func(context.Context, request) decision
	metrics *metrics.Metrics
	log     *slog.Logger
	// timeout bounds a whole Check, so the proxy's own timeout only has to stay above one dependency timeout.
	timeout time.Duration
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
	ProjectID string // the roles claim's project; empty: no roles header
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
	j := &jwtMode{o: o}
	return newServer(ModeJWT, o.Common, j.decide)
}

// NewAPIKey returns the API-key mode: the key from the bearer header or ?apiKey=, checked by the app repository.
func NewAPIKey(o APIKeyOptions) *Server {
	a := &apiKeyMode{o: o}
	return newServer(ModeAPIKey, o.Common, a.decide)
}

func newServer(mode string, c Common, decide func(context.Context, request) decision) *Server {
	return &Server{mode: mode, decide: decide, metrics: c.Metrics, log: c.Log.With("mode", mode), timeout: c.DependencyTimeout}
}

// Check decides one request. It never returns an error: Envoy would apply its own failure policy, and the service's
// refusal is the answer it wants.
func (s *Server) Check(ctx context.Context, in *authv3.CheckRequest) (resp *authv3.CheckResponse, _ error) {
	start := time.Now()
	ctx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()
	d := forbidden(reasonInternal)
	defer func() {
		if p := recover(); p != nil {
			s.log.Error("check panicked", "panic", p)
			d = forbidden(reasonInternal)
			resp = d.toCheckResponse()
		}
		s.metrics.Decision(s.mode, d.outcome, d.reason, time.Since(start))
		s.log.Debug("check", "outcome", d.outcome, "reason", d.reason, "status", d.status)
	}()
	d = s.decide(ctx, parseRequest(in))
	return d.toCheckResponse(), nil
}

// jwtMode decides from a token or a ticket.
type jwtMode struct {
	o JWTOptions
}

func (j *jwtMode) decide(ctx context.Context, r request) decision {
	if t := j.o.Tickets; t != nil {
		if r.method == http.MethodPost && strings.HasSuffix(r.path, t.MintPathSuffix) {
			return j.mint(ctx, r)
		}
		// A request that presents a ticket is decided by the ticket alone, never by a token next to it.
		if values, ok := r.query[ticketParam]; ok {
			return j.redeem(ctx, r, values)
		}
	}
	id, d, ok := j.authenticate(ctx, r)
	if !ok {
		return d
	}
	return allowWith(identityHeaders(id), outcomeAllowed)
}

// authenticate verifies the request's only token and returns its identity, or the refusal.
func (j *jwtMode) authenticate(ctx context.Context, r request) (ticket.Identity, decision, bool) {
	tokens := r.credentials(tokenParam)
	switch len(tokens) {
	case 0:
		return ticket.Identity{}, unauthorized(reasonMissingCredential), false
	case 1:
	default:
		return ticket.Identity{}, unauthorized(reasonMultipleCredentials), false
	}
	claims, err := j.o.Verifier.Verify(ctx, tokens[0])
	var rej *keyset.Rejection
	switch {
	case errors.As(err, &rej):
		return ticket.Identity{}, unauthorized(rej.Reason), false
	case err != nil:
		j.o.Metrics.DependencyError(metrics.DependencyKeySet)
		j.o.Log.Warn("key set unavailable", "error", err)
		return ticket.Identity{}, forbidden(reasonKeySetUnavailable), false
	}
	id, ok := identityOf(claims, j.o.ProjectID)
	if !ok {
		return ticket.Identity{}, unauthorized(reasonInvalidIdentity), false
	}
	return id, decision{}, true
}

// Claims of the identity provider's tokens.
const (
	claimCompanyID     = "urn:zitadel:iam:user:resourceowner:id"
	claimCompanyName   = "urn:zitadel:iam:user:resourceowner:name"
	claimCompanyDomain = "urn:zitadel:iam:user:resourceowner:primary_domain"
)

// identityOf maps the claims: sub is required, the company claims are taken when they are strings, and the roles are
// the keys of the project's roles claim, sorted.
func identityOf(claims jwt.MapClaims, projectID string) (ticket.Identity, bool) {
	sub, err := claims.GetSubject()
	if err != nil || sub == "" || !headerSafe(sub) {
		return ticket.Identity{}, false
	}
	id := ticket.Identity{UserID: sub}
	for claim, field := range map[string]*string{
		claimCompanyID: &id.CompanyID, claimCompanyName: &id.CompanyName, claimCompanyDomain: &id.CompanyDomain,
	} {
		if v, ok := claims[claim].(string); ok {
			if !headerSafe(v) {
				return ticket.Identity{}, false
			}
			*field = v
		}
	}
	if projectID != "" {
		if roles, ok := claims["urn:zitadel:iam:org:project:"+projectID+":roles"].(map[string]any); ok {
			for role := range roles {
				if role == "" || strings.Contains(role, ",") || !headerSafe(role) {
					return ticket.Identity{}, false
				}
				id.Roles = append(id.Roles, role)
			}
			slices.Sort(id.Roles)
		}
	}
	return id, true
}

// identityHeaders are the vouched headers of an identity; empty values are left out, so their client copies are removed.
func identityHeaders(id ticket.Identity) map[string]string {
	set := map[string]string{}
	for name, value := range map[string]string{
		"x-user-id": id.UserID, "x-company-id": id.CompanyID, "x-company-name": id.CompanyName,
		"x-company-domain": id.CompanyDomain, "x-user-roles": strings.Join(id.Roles, ","),
	} {
		if value != "" {
			set[name] = value
		}
	}
	return set
}

// mint answers a POST on the mint path: the caller's token is checked, and the ticket is the answer.
func (j *jwtMode) mint(ctx context.Context, r request) decision {
	id, d, ok := j.authenticate(ctx, r)
	if !ok {
		return d
	}
	svc := j.o.Tickets.Service
	t, err := svc.Mint(ctx, id)
	var rej *ticket.Rejection
	switch {
	case errors.As(err, &rej):
		return unauthorized(rej.Reason)
	case err != nil:
		j.o.Metrics.DependencyError(metrics.DependencyTicketStore)
		j.o.Log.Warn("ticket mint failed", "error", err)
		return unavailable(reasonTicketStore)
	}
	return answer(struct {
		Ticket    string `json:"ticket"`
		ExpiresIn int    `json:"expires_in"`
	}{t, int(svc.TTL().Seconds())}, metrics.OutcomeTicketMinted)
}

// redeem lets a WebSocket upgrade on a ticket path through with the identity the ticket was minted for, and removes
// the ticket from the query so the backend never sees it.
func (j *jwtMode) redeem(ctx context.Context, r request, values []string) decision {
	t := j.o.Tickets
	if !slices.Contains(t.RedeemPaths, r.path) && !slices.ContainsFunc(t.RedeemPathSuffixes, func(s string) bool {
		return strings.HasSuffix(r.path, s)
	}) {
		return unauthorized(reasonTicketPath)
	}
	if !r.hasToken("upgrade", "websocket") || !r.hasToken("connection", "upgrade") {
		return unauthorized(reasonTicketNotUpgrade)
	}
	if len(t.AllowedOrigins) > 0 {
		origin, ok := r.single("origin")
		if !ok || !slices.Contains(t.AllowedOrigins, origin) {
			return unauthorized(reasonTicketOrigin)
		}
	}
	if len(values) != 1 {
		return unauthorized(reasonMultipleCredentials)
	}
	id, err := t.Service.Redeem(ctx, values[0])
	var rej *ticket.Rejection
	switch {
	case errors.As(err, &rej):
		return unauthorized(rej.Reason)
	case err != nil:
		j.o.Metrics.DependencyError(metrics.DependencyTicketStore)
		j.o.Log.Warn("ticket redeem failed", "error", err)
		return unavailable(reasonTicketStore)
	}
	if !headerSafe(id.UserID + id.CompanyID + id.CompanyName + id.CompanyDomain + strings.Join(id.Roles, ",")) {
		return unauthorized(reasonInvalidIdentity)
	}
	d := allowWith(identityHeaders(id), metrics.OutcomeTicketRedeemed)
	d.removeQuery = []string{ticketParam}
	return d
}

// apiKeyMode decides from an API key the app repository vouches for.
type apiKeyMode struct {
	o APIKeyOptions
}

func (a *apiKeyMode) decide(ctx context.Context, r request) decision {
	if a.o.Client == nil {
		return forbidden(reasonAppRepoMissing)
	}
	keys := r.credentials(apiKeyParam)
	switch len(keys) {
	case 0:
		return unauthorized(reasonMissingCredential)
	case 1:
	default:
		return unauthorized(reasonMultipleCredentials)
	}
	appID, okApp := r.single("x-app-id")
	companyID, okCompany := r.single("x-company-id")
	userID, okUser := r.single("x-user-id")
	if !okApp || !okCompany || (!okUser && len(r.header("x-user-id")) > 0) {
		return unauthorized(reasonMissingHeaders)
	}
	got, err := a.o.Client.Validate(ctx, apprepo.Query{APIKey: keys[0], CompanyID: companyID, AppID: appID, UserID: userID})
	switch {
	case errors.Is(err, apprepo.ErrRejected):
		return unauthorized(reasonKeyRejected)
	case err != nil:
		a.o.Metrics.DependencyError(metrics.DependencyAppRepository)
		a.o.Log.Warn("app repository unavailable", "error", err)
		return forbidden(reasonAppRepoUnavailable)
	}
	if got.RolesUnusable || !headerSafe(got.Roles) {
		a.o.Log.Warn("app repository answered roles of an unusable shape; x-user-roles left unset")
		got.Roles = ""
	}
	// The user and company are the validated inputs of the check, so they stay; the rest is vouched by the key only.
	set := map[string]string{"x-company-id": companyID}
	if userID != "" {
		set["x-user-id"] = userID
	}
	if got.Roles != "" {
		set["x-user-roles"] = got.Roles
	}
	return allowWith(set, outcomeAllowed)
}
