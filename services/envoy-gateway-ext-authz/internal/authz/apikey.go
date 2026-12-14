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
