package jwt

import (
	"maps"
	"net/http"
	"slices"
	"testing"

	golangjwt "github.com/golang-jwt/jwt/v5"

	"github.com/Unique-AG/envoy-gateway-extensions/services/envoy-gateway-ext-authz/internal/authz/jwt/wsticket"
	"github.com/Unique-AG/envoy-gateway-extensions/services/envoy-gateway-ext-authz/internal/testutil"
	"github.com/Unique-AG/envoy-gateway-extensions/services/envoy-gateway-ext-authz/internal/testutil/fakes"
)

func TestEffectiveClaims(t *testing.T) {
	t.Parallel()
	zitadel := Claims{
		UserID: "sub", CompanyID: fakes.ClaimCompanyID, CompanyName: fakes.ClaimCompanyName,
		CompanyDomain: fakes.ClaimCompanyDomain, Roles: fakes.RolesClaim,
	}
	noRoles := zitadel
	noRoles.Roles = ""
	cases := []struct {
		name      string
		names     Claims
		projectID string
		want      Claims
	}{
		{"defaults are the claims of the fake identity provider", Claims{}, fakes.ProjectID, zitadel},
		{"default roles claim without a project", Claims{}, "", noRoles},
		{"explicit defaults equal the empty names", DefaultClaims(), fakes.ProjectID, zitadel},
		{"placeholder in a custom roles claim", Claims{Roles: "roles/" + ProjectIDPlaceholder}, "p1", withRoles(zitadel, "roles/p1")},
		{"roles claim without the placeholder needs no project", Claims{Roles: "roles"}, "", withRoles(zitadel, "roles")},
		{"roles claim without the placeholder ignores the project", Claims{Roles: "roles"}, "p1", withRoles(zitadel, "roles")},
		{"custom roles claim with the placeholder and no project", Claims{Roles: "roles/" + ProjectIDPlaceholder}, "", noRoles},
		{
			"each name overrides its default",
			Claims{UserID: "uid", CompanyID: "tenant_id", CompanyName: "tenant_name", CompanyDomain: "tenant_domain"},
			fakes.ProjectID,
			Claims{UserID: "uid", CompanyID: "tenant_id", CompanyName: "tenant_name", CompanyDomain: "tenant_domain", Roles: fakes.RolesClaim},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			if got := c.names.Effective(c.projectID); got != c.want {
				t.Errorf("Effective(%q) = %+v, want %+v", c.projectID, got, c.want)
			}
		})
	}
}

func withRoles(c Claims, roles string) Claims {
	c.Roles = roles
	return c
}

// The identity the mapping before configurable claims produced for each token, so the defaults keep it exactly.
func TestDefaultClaimsKeepTheIdentity(t *testing.T) {
	t.Parallel()
	names := Claims{}.Effective(fakes.ProjectID)
	example := wsticket.Identity{UserID: "u", CompanyID: "example-company", CompanyName: "Example Company", CompanyDomain: "example.test"}
	cases := []struct {
		name   string
		edit   func(golangjwt.MapClaims)
		want   wsticket.Identity
		wantOK bool
	}{
		{"company claims", nil, example, true},
		{"roles object, sorted", func(c golangjwt.MapClaims) {
			c[fakes.RolesClaim] = map[string]any{"viewer": map[string]any{}, "admin": map[string]any{}}
		}, withIdentityRoles(example, "admin", "viewer"), true},
		{"empty roles object", func(c golangjwt.MapClaims) { c[fakes.RolesClaim] = map[string]any{} }, example, true},
		{"roles of another project", func(c golangjwt.MapClaims) {
			c["urn:zitadel:iam:org:project:2:roles"] = map[string]any{"admin": true}
		}, example, true},
		{"roles claim that is a string", func(c golangjwt.MapClaims) { c[fakes.RolesClaim] = "admin" }, example, true},
		{"company claim that is a number", func(c golangjwt.MapClaims) { c[fakes.ClaimCompanyID] = 42 }, wsticket.Identity{}, false},
		{"no company ID", func(c golangjwt.MapClaims) { delete(c, fakes.ClaimCompanyID) }, wsticket.Identity{}, false},
		{"empty company name", func(c golangjwt.MapClaims) { c[fakes.ClaimCompanyName] = "" }, wsticket.Identity{}, false},
		{"no company domain", func(c golangjwt.MapClaims) { delete(c, fakes.ClaimCompanyDomain) }, wsticket.Identity{}, false},
		{"subject that is a number", func(c golangjwt.MapClaims) { c["sub"] = 42 }, wsticket.Identity{}, false},
		{"no subject", func(c golangjwt.MapClaims) { delete(c, "sub") }, wsticket.Identity{}, false},
		{"empty role", func(c golangjwt.MapClaims) { c[fakes.RolesClaim] = map[string]any{"": true} }, wsticket.Identity{}, false},
		{"role with a line break", func(c golangjwt.MapClaims) { c[fakes.RolesClaim] = map[string]any{"a\nb": true} }, wsticket.Identity{}, false},
		{"company domain with a control character", func(c golangjwt.MapClaims) { c[fakes.ClaimCompanyDomain] = "a\x7fb" }, wsticket.Identity{}, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			claims := fakes.Claims("u")
			if c.edit != nil {
				c.edit(claims)
			}
			expectIdentity(t, claims, names, c.want, c.wantOK)
		})
	}
}

func TestConfiguredClaims(t *testing.T) {
	t.Parallel()
	neutral := Claims{UserID: "uid", CompanyID: "tenant_id", CompanyName: "tenant_name", CompanyDomain: "tenant_domain", Roles: "roles"}
	tenant := wsticket.Identity{UserID: "user-1", CompanyID: "t1", CompanyName: "Tenant One", CompanyDomain: "one.example.test"}
	base := func() golangjwt.MapClaims {
		return golangjwt.MapClaims{"uid": "user-1", "tenant_id": "t1", "tenant_name": "Tenant One", "tenant_domain": "one.example.test"}
	}
	cases := []struct {
		name   string
		names  Claims
		roles  any
		edit   func(golangjwt.MapClaims)
		want   wsticket.Identity
		wantOK bool
	}{
		{"neutral layout", neutral, nil, nil, tenant, true},
		{"roles array", neutral, []any{"viewer", "admin"}, nil, withIdentityRoles(tenant, "admin", "viewer"), true},
		{
			"roles object gives the same roles as the array", neutral,
			map[string]any{"viewer": true, "admin": true},
			nil,
			withIdentityRoles(tenant, "admin", "viewer"), true,
		},
		{"repeated roles are kept once", neutral, []any{"b", "a", "b"}, nil, withIdentityRoles(tenant, "a", "b"), true},
		{
			"array entries that are not strings are skipped", neutral,
			[]any{"a", 1, nil, map[string]any{"b": true}},
			nil,
			withIdentityRoles(tenant, "a"), true,
		},
		{"empty roles array", neutral, []any{}, nil, tenant, true},
		{"roles claim of another type", neutral, 7.0, nil, tenant, true},
		{"role with a comma in an array", neutral, []any{"a,b"}, nil, wsticket.Identity{}, false},
		{"empty role in an array", neutral, []any{"a", ""}, nil, wsticket.Identity{}, false},
		{"role with a line break in an array", neutral, []any{"a\r\nx-admin: 1"}, nil, wsticket.Identity{}, false},
		{"user ID with a line break", neutral, nil, func(c golangjwt.MapClaims) { c["uid"] = "u\nx-admin: 1" }, wsticket.Identity{}, false},
		{"tenant name with a control character", neutral, nil, func(c golangjwt.MapClaims) { c["tenant_name"] = "a\x00b" }, wsticket.Identity{}, false},
		{"the default subject is not read", neutral, nil, func(c golangjwt.MapClaims) { delete(c, "uid"); c["sub"] = "user-1" }, wsticket.Identity{}, false},
		{"claims of the defaults are not read", neutral, nil, func(c golangjwt.MapClaims) {
			delete(c, "tenant_id")
			c[fakes.ClaimCompanyID] = "example-company"
		}, wsticket.Identity{}, false},
		{
			"two fields read one claim", Claims{UserID: "uid", CompanyID: "tenant_id", CompanyName: "tenant_id", CompanyDomain: "tenant_domain"}.Effective(""),
			nil, nil,
			wsticket.Identity{UserID: "user-1", CompanyID: "t1", CompanyName: "t1", CompanyDomain: "one.example.test"},
			true,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			claims := base()
			if c.roles != nil {
				claims["roles"] = c.roles
			}
			if c.edit != nil {
				c.edit(claims)
			}
			expectIdentity(t, claims, c.names, c.want, c.wantOK)
		})
	}
}

func expectIdentity(t *testing.T, claims golangjwt.MapClaims, names Claims, want wsticket.Identity, wantOK bool) {
	t.Helper()
	got, ok := identityOf(claims, names)
	if ok != wantOK || got.UserID != want.UserID || got.CompanyID != want.CompanyID || got.CompanyName != want.CompanyName ||
		got.CompanyDomain != want.CompanyDomain || !slices.Equal(got.Roles, want.Roles) {
		t.Errorf("identityOf = %+v, %t; want %+v, %t", got, ok, want, wantOK)
	}
}

func withIdentityRoles(id wsticket.Identity, roles ...string) wsticket.Identity {
	id.Roles = roles
	return id
}

// A token of another identity provider's layout passes the whole JWT mode with the claim names configured.
func TestJWTModeWithConfiguredClaims(t *testing.T) {
	t.Parallel()
	h := newFakeEnv(t, withClaims(Claims{UserID: "uid", CompanyID: "tenant_id", CompanyName: "tenant_name", Roles: "roles"}))
	claims := func(roles any) golangjwt.MapClaims {
		c := fakes.Claims("ignored-subject")
		maps.Copy(c, golangjwt.MapClaims{"uid": "user-1", "tenant_id": "t1", "tenant_name": "Tenant One", "roles": roles})
		return c
	}
	want := map[string]string{
		"x-user-id": "user-1", "x-company-id": "t1", "x-company-name": "Tenant One",
		"x-company-domain": "example.test", "x-user-roles": "admin,viewer",
	}
	for name, roles := range map[string]any{
		"array":  []any{"viewer", "admin", "viewer"},
		"object": map[string]any{"viewer": map[string]any{}, "admin": map[string]any{}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			tok := h.idp.Token(t, claims(roles))
			testutil.ExpectAllowed(t, testutil.Check(t, h.jwt, req{Path: echoPath, Headers: testutil.Bearer(tok)}), want)
		})
	}
	t.Run("role with a comma", func(t *testing.T) {
		t.Parallel()
		tok := h.idp.Token(t, claims([]any{"a,b"}))
		testutil.ExpectRefused(t, testutil.Check(t, h.jwt, req{Path: echoPath, Headers: testutil.Bearer(tok)}), http.StatusUnauthorized, "")
	})
}
