package authz

import (
	"context"
	"errors"

	"github.com/Unique-AG/envoy-gateway-extensions/services/envoy-gateway-ext-authz/internal/apprepo"
	"github.com/Unique-AG/envoy-gateway-extensions/services/envoy-gateway-ext-authz/internal/metrics"
)

// apiKeyMode decides from an API key the app repository vouches for.
type apiKeyMode struct {
	o APIKeyOptions
}

func (a *apiKeyMode) Decide(ctx context.Context, r Request) Decision {
	if a.o.Client == nil {
		return Forbidden(reasonAppRepoMissing)
	}
	keys := r.Credentials(apiKeyParam)
	switch len(keys) {
	case 0:
		return Unauthorized(ReasonMissingCredential)
	case 1:
	default:
		return Unauthorized(ReasonMultipleCredentials)
	}
	appID, okApp := r.Single("x-app-id")
	companyID, okCompany := r.Single("x-company-id")
	userID, okUser := r.Single("x-user-id")
	if !okApp || !okCompany || (!okUser && len(r.Header("x-user-id")) > 0) {
		return Unauthorized(reasonMissingHeaders)
	}
	got, err := a.o.Client.Validate(ctx, apprepo.Query{APIKey: keys[0], CompanyID: companyID, AppID: appID, UserID: userID})
	switch {
	case errors.Is(err, apprepo.ErrRejected):
		return Unauthorized(reasonKeyRejected)
	case err != nil:
		a.o.Metrics.DependencyError(metrics.DependencyAppRepository)
		a.o.Log.Warn("app repository unavailable", "error", err)
		return Forbidden(reasonAppRepoUnavailable)
	}
	if got.RolesUnusable || !HeaderSafe(got.Roles) {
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
	return AllowWith(set, outcomeAllowed)
}
