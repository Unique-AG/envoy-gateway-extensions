package authz

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"

	"github.com/golang-jwt/jwt/v5"

	"github.com/Unique-AG/envoy-gateway-extensions/services/envoy-gateway-ext-authz/internal/keyset"
	"github.com/Unique-AG/envoy-gateway-extensions/services/envoy-gateway-ext-authz/internal/metrics"
	"github.com/Unique-AG/envoy-gateway-extensions/services/envoy-gateway-ext-authz/internal/ticket"
)

// jwtMode decides from a token or a ticket.
type jwtMode struct {
	o      JWTOptions
	claims Claims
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
	id, ok := identityOf(claims, j.claims)
	if !ok {
		return ticket.Identity{}, unauthorized(reasonInvalidIdentity), false
	}
	return id, decision{}, true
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

// identityOf maps the claims of names, as Effective returns them: the user ID is required, the company claims are
// taken when they are strings, and the roles are sorted and without repeats.
func identityOf(claims jwt.MapClaims, names Claims) (ticket.Identity, bool) {
	sub, ok := claims[names.UserID].(string)
	if !ok || sub == "" || !headerSafe(sub) {
		return ticket.Identity{}, false
	}
	id := ticket.Identity{UserID: sub}
	// A list, not a map: two fields may read the same claim.
	for _, f := range []struct {
		claim string
		field *string
	}{{names.CompanyID, &id.CompanyID}, {names.CompanyName, &id.CompanyName}, {names.CompanyDomain, &id.CompanyDomain}} {
		if v, ok := claims[f.claim].(string); ok {
			if !headerSafe(v) {
				return ticket.Identity{}, false
			}
			*f.field = v
		}
	}
	if names.Roles == "" {
		return id, true
	}
	roles, ok := rolesOf(claims[names.Roles])
	if !ok {
		return ticket.Identity{}, false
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
		if role == "" || strings.Contains(role, ",") || !headerSafe(role) {
			return nil, false
		}
	}
	slices.Sort(roles)
	return slices.Compact(roles), true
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
