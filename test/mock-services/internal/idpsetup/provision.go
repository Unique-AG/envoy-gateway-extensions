package idpsetup

import (
	"context"
	"errors"
	"fmt"
	"log"

	appv2 "github.com/zitadel/zitadel-go/v3/pkg/client/zitadel/application/v2"
	authzv2 "github.com/zitadel/zitadel-go/v3/pkg/client/zitadel/authorization/v2"
	filterv2 "github.com/zitadel/zitadel-go/v3/pkg/client/zitadel/filter/v2"
	"github.com/zitadel/zitadel-go/v3/pkg/client/zitadel/management"
	orgv2 "github.com/zitadel/zitadel-go/v3/pkg/client/zitadel/org/v2"
	projectv2 "github.com/zitadel/zitadel-go/v3/pkg/client/zitadel/project/v2"
	userv2 "github.com/zitadel/zitadel-go/v3/pkg/client/zitadel/user/v2"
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
	//nolint:staticcheck // SA1019: OrgId is the field that sets the ID on every Zitadel version of the sandbox; OrganizationId is its newer name.
	created, err := wasCreated(call(ctx, "AddOrganization", p.api.org.AddOrganization,
		&orgv2.AddOrganizationRequest{OrgId: &org.ID, Name: org.Name}))
	if err != nil {
		return fmt.Errorf("organization %s: %w", org.ID, err)
	}
	p.report("organization "+org.ID, created)
	created, err = wasCreated(call(ctx, "AddOrganizationDomain", p.api.org.AddOrganizationDomain,
		&orgv2.AddOrganizationDomainRequest{OrganizationId: org.ID, Domain: org.Domain}))
	if err != nil {
		return fmt.Errorf("domain %s: %w", org.Domain, err)
	}
	p.report("domain "+org.Domain, created)
	list, err := call(ctx, "ListOrganizations", p.api.org.ListOrganizations, &orgv2.ListOrganizationsRequest{
		Queries: []*orgv2.SearchQuery{{Query: &orgv2.SearchQuery_IdQuery{IdQuery: &orgv2.OrganizationIDQuery{Id: org.ID}}}},
	})
	if err != nil {
		return fmt.Errorf("organization %s: %w", org.ID, err)
	}
	if got := list.GetResult(); len(got) == 1 && got[0].GetPrimaryDomain() == org.Domain {
		p.report("primary domain", false)
		return nil
	}
	if _, err := call(inOrg(ctx, org.ID), "SetPrimaryOrgDomain", p.api.mgmt.SetPrimaryOrgDomain,
		&management.SetPrimaryOrgDomainRequest{Domain: org.Domain}); err != nil {
		return fmt.Errorf("primary domain %s: %w", org.Domain, err)
	}
	p.report("primary domain", true)
	return nil
}

// project creates the project with its fixed ID, role assertion on, and its roles.
func (p *provisioner) project(ctx context.Context) error {
	pr := p.cfg.Project
	created, err := wasCreated(call(ctx, "CreateProject", p.api.project.CreateProject, &projectv2.CreateProjectRequest{
		OrganizationId: p.cfg.Organization.ID, ProjectId: &pr.ID, Name: pr.Name, ProjectRoleAssertion: true,
	}))
	if err != nil {
		return fmt.Errorf("project %s: %w", pr.ID, err)
	}
	p.report("project "+pr.ID, created)
	for _, role := range pr.Roles {
		created, err := wasCreated(call(ctx, "AddProjectRole", p.api.project.AddProjectRole,
			&projectv2.AddProjectRoleRequest{ProjectId: pr.ID, RoleKey: role, DisplayName: role}))
		if err != nil {
			return fmt.Errorf("project role %s: %w", role, err)
		}
		p.report("project role "+role, created)
	}
	return nil
}

// authorization gives the user exactly roles in the project: created, updated, deleted for no roles, or left alone.
func (p *provisioner) authorization(ctx context.Context, userID string, roles []string) error {
	list, err := call(ctx, "ListAuthorizations", p.api.authz.ListAuthorizations, &authzv2.ListAuthorizationsRequest{
		Filters: []*authzv2.AuthorizationsSearchFilter{{
			Filter: &authzv2.AuthorizationsSearchFilter_InUserIds{InUserIds: &filterv2.InIDsFilter{Ids: []string{userID}}},
		}},
	})
	if err != nil {
		return fmt.Errorf("authorizations of %s: %w", userID, err)
	}
	what := "roles of " + userID
	for _, a := range list.GetAuthorizations() {
		if a.GetProject().GetId() != p.cfg.Project.ID {
			continue
		}
		have := make([]string, 0, len(a.GetRoles()))
		for _, r := range a.GetRoles() {
			have = append(have, r.GetKey())
		}
		switch {
		case len(roles) == 0:
			_, err = call(ctx, "DeleteAuthorization", p.api.authz.DeleteAuthorization, &authzv2.DeleteAuthorizationRequest{Id: a.GetId()})
		case !sameSet(have, roles):
			_, err = call(ctx, "UpdateAuthorization", p.api.authz.UpdateAuthorization,
				&authzv2.UpdateAuthorizationRequest{Id: a.GetId(), RoleKeys: roles})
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
	if _, err := call(ctx, "CreateAuthorization", p.api.authz.CreateAuthorization, &authzv2.CreateAuthorizationRequest{
		UserId: userID, ProjectId: p.cfg.Project.ID, OrganizationId: p.cfg.Organization.ID, RoleKeys: roles,
	}); err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	p.report(what, true)
	return nil
}

// machineUser creates the user with JWT access tokens and its roles, and returns its client secret: known is the one an
// earlier run published, kept while the user still has a secret; otherwise a new one is generated.
func (p *provisioner) machineUser(ctx context.Context, u MachineUser, known string) (string, error) {
	got, err := p.user(ctx, "machine user", u.ID, &userv2.CreateUserRequest{
		UserType: &userv2.CreateUserRequest_Machine_{Machine: &userv2.CreateUserRequest_Machine{
			Name: u.ID, AccessTokenType: userv2.AccessTokenType_ACCESS_TOKEN_TYPE_JWT,
		}},
	})
	if err != nil {
		return "", err
	}
	machine := got.GetMachine()
	if machine == nil {
		return "", fmt.Errorf("user %s exists but is not a machine user", u.ID)
	}
	if machine.GetAccessTokenType() != userv2.AccessTokenType_ACCESS_TOKEN_TYPE_JWT {
		jwt := userv2.AccessTokenType_ACCESS_TOKEN_TYPE_JWT
		if _, err := call(ctx, "UpdateUser", p.api.user.UpdateUser, &userv2.UpdateUserRequest{
			UserId:   u.ID,
			UserType: &userv2.UpdateUserRequest_Machine_{Machine: &userv2.UpdateUserRequest_Machine{AccessTokenType: &jwt}},
		}); err != nil {
			return "", fmt.Errorf("JWT access tokens for %s: %w", u.ID, err)
		}
		p.report("access token type of "+u.ID, true)
	}
	if err := p.authorization(ctx, u.ID, u.Roles); err != nil {
		return "", err
	}
	if machine.GetHasSecret() && known != "" {
		p.report("client secret of "+u.ID, false)
		return known, nil
	}
	secret, err := call(ctx, "AddSecret", p.api.user.AddSecret, &userv2.AddSecretRequest{UserId: u.ID})
	if err != nil {
		return "", fmt.Errorf("client secret of %s: %w", u.ID, err)
	}
	if secret.GetClientSecret() == "" {
		return "", fmt.Errorf("client secret of %s: the answer holds none", u.ID)
	}
	p.report("client secret of "+u.ID, true)
	return secret.GetClientSecret(), nil
}

// user reads the user id, creating it first from req (its machine or human part) when it is missing. It looks before
// it creates: Zitadel answers a create of an existing user ID with a failed precondition, not AlreadyExists.
func (p *provisioner) user(ctx context.Context, kind, id string, req *userv2.CreateUserRequest) (*userv2.User, error) {
	got, err := call(ctx, "GetUserByID", p.api.user.GetUserByID, &userv2.GetUserByIDRequest{UserId: id})
	if !errors.Is(err, errNotFound) {
		if err != nil {
			return nil, fmt.Errorf("%s %s: %w", kind, id, err)
		}
		p.report(kind+" "+id, false)
		return got.GetUser(), nil
	}
	req.OrganizationId, req.UserId, req.Username = p.cfg.Organization.ID, &id, &id
	if _, err := call(ctx, "CreateUser", p.api.user.CreateUser, req); err != nil {
		return nil, fmt.Errorf("%s %s: %w", kind, id, err)
	}
	p.report(kind+" "+id, true)
	got, err = call(ctx, "GetUserByID", p.api.user.GetUserByID, &userv2.GetUserByIDRequest{UserId: id})
	if err != nil {
		return nil, fmt.Errorf("%s %s: %w", kind, id, err)
	}
	return got.GetUser(), nil
}

// humanUser creates the person with a verified e-mail and the password, gives it its roles and makes it an owner of
// the organization, so it can use the Console.
func (p *provisioner) humanUser(ctx context.Context) error {
	h := p.cfg.HumanUser
	if _, err := p.user(ctx, "human user", h.ID, &userv2.CreateUserRequest{
		UserType: &userv2.CreateUserRequest_Human_{Human: &userv2.CreateUserRequest_Human{
			Profile: &userv2.SetHumanProfile{GivenName: h.GivenName, FamilyName: h.FamilyName},
			Email:   &userv2.SetHumanEmail{Email: h.Email, Verification: &userv2.SetHumanEmail_IsVerified{IsVerified: true}},
			PasswordType: &userv2.CreateUserRequest_Human_Password{
				Password: &userv2.Password{Password: h.Password, ChangeRequired: false},
			},
		}},
	}); err != nil {
		return err
	}
	if err := p.authorization(ctx, h.ID, h.Roles); err != nil {
		return err
	}
	//nolint:staticcheck // SA1019: the v1 call is the one every Zitadel release of the sandbox serves; its replacement is newer.
	created, err := wasCreated(call(inOrg(ctx, p.cfg.Organization.ID), "AddOrgMember", p.api.mgmt.AddOrgMember,
		&management.AddOrgMemberRequest{UserId: h.ID, Roles: []string{"ORG_OWNER"}}))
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
	got, err := call(ctx, "GetApplication", p.api.app.GetApplication, &appv2.GetApplicationRequest{ApplicationId: c.ID})
	switch {
	case errors.Is(err, errNotFound):
		out, err := call(ctx, "CreateApplication", p.api.app.CreateApplication, &appv2.CreateApplicationRequest{
			ProjectId: p.cfg.Project.ID, ApplicationId: c.ID, Name: c.Name,
			ApplicationType: &appv2.CreateApplicationRequest_OidcConfiguration{OidcConfiguration: &appv2.CreateOIDCApplicationRequest{
				RedirectUris: c.RedirectURIs, PostLogoutRedirectUris: c.RedirectURIs,
				ResponseTypes:            []appv2.OIDCResponseType{appv2.OIDCResponseType_OIDC_RESPONSE_TYPE_CODE},
				GrantTypes:               []appv2.OIDCGrantType{appv2.OIDCGrantType_OIDC_GRANT_TYPE_AUTHORIZATION_CODE},
				ApplicationType:          appv2.OIDCApplicationType_OIDC_APP_TYPE_USER_AGENT,
				AuthMethodType:           appv2.OIDCAuthMethodType_OIDC_AUTH_METHOD_TYPE_NONE,
				AccessTokenType:          appv2.OIDCTokenType_OIDC_TOKEN_TYPE_JWT,
				AccessTokenRoleAssertion: true, IdTokenRoleAssertion: true, IdTokenUserinfoAssertion: true,
				LoginVersion: &appv2.LoginVersion{Version: &appv2.LoginVersion_LoginV2{LoginV2: &appv2.LoginV2{}}},
			}},
		})
		if err != nil {
			return "", fmt.Errorf("application %s: %w", c.ID, err)
		}
		p.report("application "+c.ID, true)
		return out.GetOidcConfiguration().GetClientId(), nil
	case err != nil:
		return "", fmt.Errorf("application %s: %w", c.ID, err)
	}
	oidc := got.GetApplication().GetOidcConfiguration()
	if sameSet(oidc.GetRedirectUris(), c.RedirectURIs) && sameSet(oidc.GetPostLogoutRedirectUris(), c.RedirectURIs) {
		p.report("application "+c.ID, false)
		return oidc.GetClientId(), nil
	}
	if _, err := call(ctx, "UpdateApplication", p.api.app.UpdateApplication, &appv2.UpdateApplicationRequest{
		ProjectId: p.cfg.Project.ID, ApplicationId: c.ID,
		ApplicationType: &appv2.UpdateApplicationRequest_OidcConfiguration{OidcConfiguration: &appv2.UpdateOIDCApplicationConfigurationRequest{
			RedirectUris: c.RedirectURIs, PostLogoutRedirectUris: c.RedirectURIs,
		}},
	}); err != nil {
		return "", fmt.Errorf("redirect URIs of %s: %w", c.ID, err)
	}
	p.report("redirect URIs of "+c.ID, true)
	return oidc.GetClientId(), nil
}
