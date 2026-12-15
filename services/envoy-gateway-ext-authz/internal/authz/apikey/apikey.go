// Package apikey is the API-key mode: the key from the bearer header or ?apiKey=, checked by the API key validator, which
// also answers the roles.
package apikey

import (
	"context"
	"errors"

	"github.com/Unique-AG/envoy-gateway-extensions/services/envoy-gateway-ext-authz/internal/authz"
	"github.com/Unique-AG/envoy-gateway-extensions/services/envoy-gateway-ext-authz/internal/metrics"
)

// Refusal reasons of this mode.
const (
	reasonMissingHeaders       = "missing_required_headers"
	reasonKeyRejected          = "api_key_rejected"
	reasonValidatorUnavailable = "api_key_validator_unavailable"
	reasonValidatorMissing     = "api_key_validator_not_configured"
)

// apiKeyParam is the query parameter that carries the key.
const apiKeyParam = "apiKey"

// Options configure the API-key mode; a nil Client refuses every request.
type Options struct {
	authz.Common
	Client *Client
	// StripQueryKey removes the key's query parameter from an allowed request, so the backend does not see it in its URL.
	StripQueryKey bool
}

// Decider decides from an API key that the API key validator vouches for.
type Decider struct {
	o Options
}

// New returns the decider of the API-key mode.
func New(o Options) *Decider {
	return &Decider{o: o}
}

// Decide implements authz.Decider.
func (a *Decider) Decide(ctx context.Context, r authz.Request) authz.Decision {
	if a.o.Client == nil {
		return authz.Forbidden(reasonValidatorMissing)
	}
	keys := r.Credentials(apiKeyParam)
	switch len(keys) {
	case 0:
		return authz.Unauthorized(authz.ReasonMissingCredential)
	case 1:
	default:
		return authz.Unauthorized(authz.ReasonMultipleCredentials)
	}
	appID, okApp := r.Single("x-app-id")
	companyID, okCompany := r.Single("x-company-id")
	userID, okUser := r.Single("x-user-id")
	if !okApp || !okCompany || (!okUser && len(r.Header("x-user-id")) > 0) {
		return authz.Unauthorized(reasonMissingHeaders)
	}
	got, err := a.o.Client.Validate(ctx, Query{APIKey: keys[0], CompanyID: companyID, AppID: appID, UserID: userID})
	switch {
	case errors.Is(err, ErrRejected):
		return authz.Unauthorized(reasonKeyRejected)
	case err != nil:
		a.o.Metrics.DependencyError(metrics.DependencyAPIKeyValidator)
		a.o.Log.Warn("API key validator unavailable", "error", err)
		return authz.Forbidden(reasonValidatorUnavailable)
	}
	if got.RolesUnusable || !authz.HeaderSafe(got.Roles) {
		a.o.Log.Warn("API key validator answered roles of an unusable shape; x-user-roles left unset")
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
	d := authz.AllowWith(set, metrics.OutcomeAllowed)
	if a.o.StripQueryKey {
		if target, ok := r.WithoutQueryParam(apiKeyParam); ok {
			d = d.SetPath(target)
		}
	}
	return d
}
