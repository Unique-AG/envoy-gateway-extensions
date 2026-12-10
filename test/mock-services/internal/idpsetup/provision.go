package idpsetup

import (
	"context"
	"errors"
	"fmt"
	"log"
	"maps"
	"net/http"
	"net/url"
)

// provisioner finds or creates the objects of the config; it counts what it changed, so a log shows a second run
// changing nothing.
type provisioner struct {
	cfg     Config
	api     *zitadel
	changes int
}

func (p *provisioner) report(what string, changed bool) {
	if changed {
		p.changes++
		log.Printf("idp-setup: %s: changed", what)
		return
	}
	log.Printf("idp-setup: %s: up to date", what)
}

// organization creates the organization with its fixed ID and makes the domain its primary one.
func (p *provisioner) organization(ctx context.Context) error {
	org := p.cfg.Organization
	created, err := create(p.api.rpc(ctx, "zitadel.org.v2.OrganizationService/AddOrganization",
		map[string]any{"orgId": org.ID, "name": org.Name}, nil))
	if err != nil {
		return fmt.Errorf("organization %s: %w", org.ID, err)
	}
	p.report("organization "+org.ID, created)
	created, err = create(p.api.call(ctx, http.MethodPost, "/v2/organizations/"+url.PathEscape(org.ID)+"/domains",
		map[string]any{"domain": org.Domain}, nil, nil))
	if err != nil {
		return fmt.Errorf("domain %s: %w", org.Domain, err)
	}
	p.report("domain "+org.Domain, created)
	var list struct {
		Result []struct {
			ID            string `json:"id"`
			PrimaryDomain string `json:"primaryDomain"`
		} `json:"result"`
	}
	if err := p.api.rpc(ctx, "zitadel.org.v2.OrganizationService/ListOrganizations",
		map[string]any{"queries": []any{map[string]any{"idQuery": map[string]any{"id": org.ID}}}}, &list); err != nil {
		return fmt.Errorf("organization %s: %w", org.ID, err)
	}
	if len(list.Result) == 1 && list.Result[0].PrimaryDomain == org.Domain {
		p.report("primary domain", false)
		return nil
	}
	if err := p.api.call(ctx, http.MethodPost, "/management/v1/orgs/me/domains/"+url.PathEscape(org.Domain)+"/_set_primary",
		map[string]any{}, nil, p.orgHeader()); err != nil {
		return fmt.Errorf("primary domain %s: %w", org.Domain, err)
	}
	p.report("primary domain", true)
	return nil
}

func (p *provisioner) orgHeader() http.Header {
	return http.Header{"X-Zitadel-Orgid": {p.cfg.Organization.ID}}
}

// project creates the project with its fixed ID, role assertion on, and its roles.
func (p *provisioner) project(ctx context.Context) error {
	pr := p.cfg.Project
	created, err := create(p.api.rpc(ctx, "zitadel.project.v2.ProjectService/CreateProject", map[string]any{
		"organizationId": p.cfg.Organization.ID, "projectId": pr.ID, "name": pr.Name, "projectRoleAssertion": true,
	}, nil))
	if err != nil {
		return fmt.Errorf("project %s: %w", pr.ID, err)
	}
	p.report("project "+pr.ID, created)
	for _, role := range pr.Roles {
		created, err := create(p.api.rpc(ctx, "zitadel.project.v2.ProjectService/AddProjectRole",
			map[string]any{"projectId": pr.ID, "roleKey": role, "displayName": role}, nil))
		if err != nil {
			return fmt.Errorf("project role %s: %w", role, err)
		}
		p.report("project role "+role, created)
	}
	return nil
}

// authorization gives the user exactly roles in the project: created, updated, deleted for no roles, or left alone.
func (p *provisioner) authorization(ctx context.Context, userID string, roles []string) error {
	var list struct {
		Authorizations []struct {
			ID      string `json:"id"`
			Project struct {
				ID string `json:"id"`
			} `json:"project"`
			Roles []struct {
				Key string `json:"key"`
			} `json:"roles"`
		} `json:"authorizations"`
	}
	const service = "zitadel.authorization.v2.AuthorizationService/"
	if err := p.api.rpc(ctx, service+"ListAuthorizations", map[string]any{
		"filters": []any{map[string]any{"inUserIds": map[string]any{"ids": []string{userID}}}},
	}, &list); err != nil {
		return fmt.Errorf("authorizations of %s: %w", userID, err)
	}
	what := "roles of " + userID
	for _, a := range list.Authorizations {
		if a.Project.ID != p.cfg.Project.ID {
			continue
		}
		have := make([]string, 0, len(a.Roles))
		for _, r := range a.Roles {
			have = append(have, r.Key)
		}
		var err error
		switch {
		case len(roles) == 0:
			err = p.api.rpc(ctx, service+"DeleteAuthorization", map[string]any{"id": a.ID}, nil)
		case !sameSet(have, roles):
			err = p.api.rpc(ctx, service+"UpdateAuthorization", map[string]any{"id": a.ID, "roleKeys": roles}, nil)
		default:
			p.report(what, false)
			return nil
		}
		if err != nil {
			return fmt.Errorf("%s: %w", what, err)
		}
		p.report(what, true)
		return nil
	}
	if len(roles) == 0 {
		p.report(what, false)
		return nil
	}
	if err := p.api.rpc(ctx, service+"CreateAuthorization", map[string]any{
		"userId": userID, "projectId": p.cfg.Project.ID, "organizationId": p.cfg.Organization.ID, "roleKeys": roles,
	}, nil); err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	p.report(what, true)
	return nil
}

// machineUser creates the user with JWT access tokens and its roles, and returns its client secret: known is the one an
// earlier run published, kept while the user still has a secret; otherwise a new one is generated.
func (p *provisioner) machineUser(ctx context.Context, u MachineUser, known string) (string, error) {
	var got struct {
		User struct {
			Machine *struct {
				HasSecret       bool   `json:"hasSecret"`
				AccessTokenType string `json:"accessTokenType"`
			} `json:"machine"`
		} `json:"user"`
	}
	if err := p.user(ctx, "machine user", u.ID, map[string]any{
		"machine": map[string]any{"name": u.ID, "accessTokenType": "ACCESS_TOKEN_TYPE_JWT"},
	}, &got); err != nil {
		return "", err
	}
	machine := got.User.Machine
	if machine == nil {
		return "", fmt.Errorf("user %s exists but is not a machine user", u.ID)
	}
	if machine.AccessTokenType != "ACCESS_TOKEN_TYPE_JWT" {
		if err := p.api.call(ctx, http.MethodPatch, "/v2/users/"+url.PathEscape(u.ID),
			map[string]any{"machine": map[string]any{"accessTokenType": "ACCESS_TOKEN_TYPE_JWT"}}, nil, nil); err != nil {
			return "", fmt.Errorf("JWT access tokens for %s: %w", u.ID, err)
		}
		p.report("access token type of "+u.ID, true)
	}
	if err := p.authorization(ctx, u.ID, u.Roles); err != nil {
		return "", err
	}
	if machine.HasSecret && known != "" {
		p.report("client secret of "+u.ID, false)
		return known, nil
	}
	var secret struct {
		ClientSecret string `json:"clientSecret"`
	}
	if err := p.api.call(ctx, http.MethodPost, "/v2/users/"+url.PathEscape(u.ID)+"/secret", map[string]any{}, &secret, nil); err != nil {
		return "", fmt.Errorf("client secret of %s: %w", u.ID, err)
	}
	if secret.ClientSecret == "" {
		return "", fmt.Errorf("client secret of %s: the answer holds none", u.ID)
	}
	p.report("client secret of "+u.ID, true)
	return secret.ClientSecret, nil
}

// user reads the user id into out, creating it first from fields (its machine or human part) when it is missing.
// It looks before it creates: Zitadel answers a create of an existing user ID with a failed precondition, not a
// conflict.
func (p *provisioner) user(ctx context.Context, kind, id string, fields map[string]any, out any) error {
	const service = "zitadel.user.v2.UserService/"
	err := p.api.rpc(ctx, service+"GetUserByID", map[string]any{"userId": id}, out)
	if !errors.Is(err, errNotFound) {
		if err != nil {
			return fmt.Errorf("%s %s: %w", kind, id, err)
		}
		p.report(kind+" "+id, false)
		return nil
	}
	body := map[string]any{"organizationId": p.cfg.Organization.ID, "userId": id, "username": id}
	maps.Copy(body, fields)
	if err := p.api.rpc(ctx, service+"CreateUser", body, nil); err != nil {
		return fmt.Errorf("%s %s: %w", kind, id, err)
	}
	p.report(kind+" "+id, true)
	if err := p.api.rpc(ctx, service+"GetUserByID", map[string]any{"userId": id}, out); err != nil {
		return fmt.Errorf("%s %s: %w", kind, id, err)
	}
	return nil
}

// humanUser creates the person with a verified e-mail and the password, gives it its roles and makes it an owner of
// the organization, so it can use the Console.
func (p *provisioner) humanUser(ctx context.Context) error {
	h := p.cfg.HumanUser
	if err := p.user(ctx, "human user", h.ID, map[string]any{
		"human": map[string]any{
			"profile":  map[string]any{"givenName": h.GivenName, "familyName": h.FamilyName},
			"email":    map[string]any{"email": h.Email, "isVerified": true},
			"password": map[string]any{"password": h.Password, "changeRequired": false},
		},
	}, nil); err != nil {
		return err
	}
	if err := p.authorization(ctx, h.ID, h.Roles); err != nil {
		return err
	}
	created, err := create(p.api.call(ctx, http.MethodPost, "/management/v1/orgs/me/members",
		map[string]any{"userId": h.ID, "roles": []string{"ORG_OWNER"}}, nil, p.orgHeader()))
	if err != nil {
		return fmt.Errorf("organization owner %s: %w", h.ID, err)
	}
	p.report("organization owner "+h.ID, created)
	return nil
}

// application creates the browser client (user agent, PKCE, JWT access tokens with roles) or updates its redirect
// URIs, and returns its generated client ID.
func (p *provisioner) application(ctx context.Context) (string, error) {
	c := p.cfg.Client
	const service = "zitadel.application.v2.ApplicationService/"
	var got struct {
		Application struct {
			OIDC struct {
				ClientID               string   `json:"clientId"`
				RedirectURIs           []string `json:"redirectUris"`
				PostLogoutRedirectURIs []string `json:"postLogoutRedirectUris"`
			} `json:"oidcConfiguration"`
		} `json:"application"`
	}
	err := p.api.rpc(ctx, service+"GetApplication", map[string]any{"applicationId": c.ID}, &got)
	switch {
	case errors.Is(err, errNotFound):
		var out struct {
			OIDC struct {
				ClientID string `json:"clientId"`
			} `json:"oidcConfiguration"`
		}
		//nolint:gosec // G101: enum names of the OIDC configuration, not credentials.
		if err := p.api.rpc(ctx, service+"CreateApplication", map[string]any{
			"projectId": p.cfg.Project.ID, "applicationId": c.ID, "name": c.Name, "oidcConfiguration": map[string]any{
				"redirectUris": c.RedirectURIs, "postLogoutRedirectUris": c.RedirectURIs,
				"responseTypes": []string{"OIDC_RESPONSE_TYPE_CODE"}, "grantTypes": []string{"OIDC_GRANT_TYPE_AUTHORIZATION_CODE"},
				"applicationType": "OIDC_APP_TYPE_USER_AGENT", "authMethodType": "OIDC_AUTH_METHOD_TYPE_NONE",
				"accessTokenType": "OIDC_TOKEN_TYPE_JWT", "accessTokenRoleAssertion": true, "idTokenRoleAssertion": true,
				"idTokenUserinfoAssertion": true, "loginVersion": map[string]any{"loginV2": map[string]any{}},
			},
		}, &out); err != nil {
			return "", fmt.Errorf("application %s: %w", c.ID, err)
		}
		p.report("application "+c.ID, true)
		return out.OIDC.ClientID, nil
	case err != nil:
		return "", fmt.Errorf("application %s: %w", c.ID, err)
	}
	oidc := got.Application.OIDC
	if sameSet(oidc.RedirectURIs, c.RedirectURIs) && sameSet(oidc.PostLogoutRedirectURIs, c.RedirectURIs) {
		p.report("application "+c.ID, false)
		return oidc.ClientID, nil
	}
	if err := p.api.rpc(ctx, service+"UpdateApplication", map[string]any{
		"projectId": p.cfg.Project.ID, "applicationId": c.ID,
		"oidcConfiguration": map[string]any{"redirectUris": c.RedirectURIs, "postLogoutRedirectUris": c.RedirectURIs},
	}, nil); err != nil {
		return "", fmt.Errorf("redirect URIs of %s: %w", c.ID, err)
	}
	p.report("redirect URIs of "+c.ID, true)
	return oidc.ClientID, nil
}
