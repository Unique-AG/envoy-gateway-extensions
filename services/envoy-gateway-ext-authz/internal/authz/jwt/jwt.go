// Package jwt is the JWT mode: a bearer token or ?token=, verified against the identity provider's published key set,
// plus the WebSocket ticket mint and redeem when tickets are on.
package jwt

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"

	golangjwt "github.com/golang-jwt/jwt/v5"

	"github.com/Unique-AG/envoy-gateway-extensions/services/envoy-gateway-ext-authz/internal/authz"
	"github.com/Unique-AG/envoy-gateway-extensions/services/envoy-gateway-ext-authz/internal/authz/jwt/wsticket"
	"github.com/Unique-AG/envoy-gateway-extensions/services/envoy-gateway-ext-authz/internal/metrics"
)

// Refusal reasons of this mode; the token and ticket reasons come from the verifier and wsticket.
const (
	reasonInvalidIdentity   = "invalid_identity"
	reasonKeySetUnavailable = "key_set_unavailable"
	reasonTicketPath        = "ticket_unexpected_path"
	reasonTicketNotUpgrade  = "ticket_not_upgrade"
	reasonTicketOrigin      = "ticket_origin_rejected"
	reasonTicketStore       = "ticket_store_unavailable"
)

// Query parameters that carry credentials.
const (
	tokenParam  = "token"
	ticketParam = "ticket"
)

// Options configure the JWT mode.
type Options struct {
	authz.Common
	Verifier  *Verifier
	ProjectID string // replaces ProjectIDPlaceholder in the roles claim's name
	Claims    Claims // the claims of the identity; empty names take those of DefaultClaims
	Tickets   *Tickets
}

// Tickets configure the WebSocket tickets of the JWT mode; nil turns them off.
type Tickets struct {
	Service            *wsticket.Service
	MintPaths          []string
	MintPathSuffixes   []string
	RedeemPaths        []string
	RedeemPathSuffixes []string
	AllowedOrigins     []string // empty: any Origin
}

// Decider decides from a token or a ticket.
type Decider struct {
	o      Options
	claims Claims
}

// New returns the decider of the JWT mode.
func New(o Options) *Decider {
	return &Decider{o: o, claims: o.Claims.Effective(o.ProjectID)}
}

// Decide implements authz.Decider.
func (j *Decider) Decide(ctx context.Context, r authz.Request) authz.Decision {
	if t := j.o.Tickets; t != nil {
		if r.Method() == http.MethodPost && matchesPath(r.Path(), t.MintPaths, t.MintPathSuffixes) {
			return j.mint(ctx, r)
		}
		// A request that presents a ticket is decided by the ticket alone, never by a token next to it.
		if values, ok := r.Query(ticketParam); ok {
			return j.redeem(ctx, r, values)
		}
	}
	id, d, ok := j.authenticate(ctx, r)
	if !ok {
		return d
	}
	return authz.AllowWith(identityHeaders(id), metrics.OutcomeAllowed)
}

// authenticate verifies the request's only token and returns its identity, or the refusal.
func (j *Decider) authenticate(ctx context.Context, r authz.Request) (wsticket.Identity, authz.Decision, bool) {
	tokens := r.Credentials(tokenParam)
	switch len(tokens) {
	case 0:
		return wsticket.Identity{}, authz.Unauthorized(authz.ReasonMissingCredential), false
	case 1:
	default:
		return wsticket.Identity{}, authz.Unauthorized(authz.ReasonMultipleCredentials), false
	}
	claims, err := j.o.Verifier.Verify(ctx, tokens[0])
	var rej *Rejection
	switch {
	case errors.As(err, &rej) && rej.Reason == ReasonUnexpectedAlgorithm:
		// 403 like Kong's JWT plugin, which answers a signed token of another algorithm as forbidden.
		return wsticket.Identity{}, authz.Deny(rej.Reason), false
	case errors.As(err, &rej):
		return wsticket.Identity{}, authz.Unauthorized(rej.Reason), false
	case err != nil:
		j.o.Metrics.DependencyError(metrics.DependencyKeySet)
		j.o.Log.Warn("key set unavailable", "error", err)
		return wsticket.Identity{}, authz.Forbidden(reasonKeySetUnavailable), false
	}
	id, ok := identityOf(claims, j.claims)
	if !ok {
		return wsticket.Identity{}, authz.Unauthorized(reasonInvalidIdentity), false
	}
	return id, authz.Decision{}, true
}

// ProjectIDPlaceholder in the name of the roles claim stands for the project ID.
const ProjectIDPlaceholder = "{projectId}"

// Claims names the token claims an identity is read from. The vouched headers they fill are fixed, whatever the names.
type Claims struct {
	UserID, CompanyID, CompanyName, CompanyDomain string
	// Roles is the full name of the roles claim, whose value is an object keyed by role or an array of roles.
	Roles string
}

// DefaultClaims are the claims of a Zitadel token.
func DefaultClaims() Claims {
	return Claims{
		UserID:        "sub",
		CompanyID:     "urn:zitadel:iam:user:resourceowner:id",
		CompanyName:   "urn:zitadel:iam:user:resourceowner:name",
		CompanyDomain: "urn:zitadel:iam:user:resourceowner:primary_domain",
		Roles:         "urn:zitadel:iam:org:project:" + ProjectIDPlaceholder + ":roles",
	}
}

// Effective returns the names the JWT mode reads: an empty name takes that of DefaultClaims, and the placeholder of
// the roles claim is replaced by projectID; a roles claim that needs an empty projectID is empty, so no roles header.
func (c Claims) Effective(projectID string) Claims {
	d := DefaultClaims()
	for _, f := range []struct{ name, def *string }{
		{&c.UserID, &d.UserID},
		{&c.CompanyID, &d.CompanyID},
		{&c.CompanyName, &d.CompanyName},
		{&c.CompanyDomain, &d.CompanyDomain},
		{&c.Roles, &d.Roles},
	} {
		if *f.name == "" {
			*f.name = *f.def
		}
	}
	switch {
	case !strings.Contains(c.Roles, ProjectIDPlaceholder):
	case projectID == "":
		c.Roles = ""
	default:
		c.Roles = strings.ReplaceAll(c.Roles, ProjectIDPlaceholder, projectID)
	}
	return c
}

// identityOf maps the claims of names, as Effective returns them: the user ID and the three company claims are
// required, so no backend gets a user without a company, and the roles are sorted and without repeats.
func identityOf(claims golangjwt.MapClaims, names Claims) (wsticket.Identity, bool) {
	sub, ok := claims[names.UserID].(string)
	if !ok || sub == "" || !authz.HeaderSafe(sub) {
		return wsticket.Identity{}, false
	}
	id := wsticket.Identity{UserID: sub}
	// A list, not a map: two fields may read the same claim.
	for _, f := range []struct {
		claim string
		field *string
	}{{names.CompanyID, &id.CompanyID}, {names.CompanyName, &id.CompanyName}, {names.CompanyDomain, &id.CompanyDomain}} {
		v, ok := claims[f.claim].(string)
		if !ok || v == "" || !authz.HeaderSafe(v) {
			return wsticket.Identity{}, false
		}
		*f.field = v
	}
	if names.Roles == "" {
		return id, true
	}
	roles, ok := rolesOf(claims[names.Roles])
	if !ok {
		return wsticket.Identity{}, false
	}
	id.Roles = roles
	return id, true
}

// rolesOf reads the roles of an object (its keys) or of an array (its strings; other entries are skipped). Any other
// value has no roles. A role that cannot be one entry of the header refuses the identity.
func rolesOf(v any) ([]string, bool) {
	var roles []string
	switch v := v.(type) {
	case map[string]any:
		for role := range v {
			roles = append(roles, role)
		}
	case []any:
		for _, e := range v {
			if role, ok := e.(string); ok {
				roles = append(roles, role)
			}
		}
	}
	for _, role := range roles {
		if role == "" || strings.Contains(role, ",") || !authz.HeaderSafe(role) {
			return nil, false
		}
	}
	slices.Sort(roles)
	return slices.Compact(roles), true
}

// identityHeaders are the vouched headers of an identity; empty values are left out, so their client copies are removed.
func identityHeaders(id wsticket.Identity) map[string]string {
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
func (j *Decider) mint(ctx context.Context, r authz.Request) authz.Decision {
	id, d, ok := j.authenticate(ctx, r)
	if !ok {
		return d
	}
	svc := j.o.Tickets.Service
	t, err := svc.Mint(ctx, id)
	var rej *wsticket.Rejection
	switch {
	case errors.As(err, &rej):
		return authz.Unauthorized(rej.Reason)
	case err != nil:
		j.o.Metrics.DependencyError(metrics.DependencyTicketStore)
		j.o.Log.Warn("ticket mint failed", "error", err)
		return authz.Unavailable(reasonTicketStore)
	}
	return authz.Answer(struct {
		Ticket    string `json:"ticket"`
		ExpiresIn int    `json:"expires_in"`
	}{t, int(svc.TTL().Seconds())}, metrics.OutcomeTicketMinted)
}

// redeem lets a WebSocket upgrade on a ticket path through with the identity the ticket was minted for, and removes
// the ticket from the query so the backend never sees it.
// matchesPath reports whether path is one of exact or ends in one of suffixes.
func matchesPath(path string, exact, suffixes []string) bool {
	return slices.Contains(exact, path) || slices.ContainsFunc(suffixes, func(s string) bool { return strings.HasSuffix(path, s) })
}

func (j *Decider) redeem(ctx context.Context, r authz.Request, values []string) authz.Decision {
	t := j.o.Tickets
	if !matchesPath(r.Path(), t.RedeemPaths, t.RedeemPathSuffixes) {
		return authz.Unauthorized(reasonTicketPath)
	}
	if !r.HasToken("upgrade", "websocket") || !r.HasToken("connection", "upgrade") {
		return authz.Unauthorized(reasonTicketNotUpgrade)
	}
	if len(t.AllowedOrigins) > 0 {
		origin, ok := r.Single("origin")
		if !ok || !slices.Contains(t.AllowedOrigins, origin) {
			return authz.Unauthorized(reasonTicketOrigin)
		}
	}
	if len(values) != 1 {
		return authz.Unauthorized(authz.ReasonMultipleCredentials)
	}
	id, err := t.Service.Redeem(ctx, values[0])
	var rej *wsticket.Rejection
	switch {
	case errors.As(err, &rej):
		return authz.Unauthorized(rej.Reason)
	case err != nil:
		j.o.Metrics.DependencyError(metrics.DependencyTicketStore)
		j.o.Log.Warn("ticket redeem failed", "error", err)
		return authz.Unavailable(reasonTicketStore)
	}
	if !authz.HeaderSafe(id.UserID + id.CompanyID + id.CompanyName + id.CompanyDomain + strings.Join(id.Roles, ",")) {
		return authz.Unauthorized(reasonInvalidIdentity)
	}
	d := authz.AllowWith(identityHeaders(id), metrics.OutcomeTicketRedeemed)
	if target, ok := r.WithoutQueryParam(ticketParam); ok {
		d = d.SetPath(target)
	}
	return d
}
