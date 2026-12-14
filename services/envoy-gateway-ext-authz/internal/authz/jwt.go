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
