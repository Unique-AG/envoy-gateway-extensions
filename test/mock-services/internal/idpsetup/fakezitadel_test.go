package idpsetup

import (
	"context"
	"net"
	"slices"
	"sync"
	"testing"
	"time"

	appv2 "github.com/zitadel/zitadel-go/v3/pkg/client/zitadel/application/v2"
	authzv2 "github.com/zitadel/zitadel-go/v3/pkg/client/zitadel/authorization/v2"
	"github.com/zitadel/zitadel-go/v3/pkg/client/zitadel/management"
	orgv2 "github.com/zitadel/zitadel-go/v3/pkg/client/zitadel/org/v2"
	projectv2 "github.com/zitadel/zitadel-go/v3/pkg/client/zitadel/project/v2"
	userv2 "github.com/zitadel/zitadel-go/v3/pkg/client/zitadel/user/v2"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

// fakeZitadel keeps the objects the API calls of a run create and answers as Zitadel does: AlreadyExists for an
// existing ID, NotFound for a missing one, a failed precondition for an existing user ID. It serves the services the
// run uses over plain HTTP/2, as the in-cluster address does. writes counts the calls that change state.
type fakeZitadel struct {
	mu        sync.Mutex
	orgs      map[string]string // ID -> primary domain
	domains   map[string]bool
	projects  map[string]bool
	roles     map[string]bool
	users     map[string]*userv2.MachineUser // ID -> machine part, nil for a human
	secrets   map[string]string
	authz     map[string][]string // user ID -> roles
	members   map[string]bool
	apps      map[string][]string // app ID -> redirect URIs
	writes    int
	authority string
	instance  string // the instance host header of the latest call
	auth      string
	memberOrg string // the organization header of the owner membership call
}

func newFakeZitadel() *fakeZitadel {
	return &fakeZitadel{
		orgs: map[string]string{}, domains: map[string]bool{}, projects: map[string]bool{}, roles: map[string]bool{},
		users: map[string]*userv2.MachineUser{}, secrets: map[string]string{}, authz: map[string][]string{},
		members: map[string]bool{}, apps: map[string][]string{},
	}
}

// serve starts the fake on a free port and returns the in-cluster style address of it.
func (f *fakeZitadel) serve(t *testing.T) string {
	t.Helper()
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s := grpc.NewServer(grpc.UnaryInterceptor(f.record))
	orgv2.RegisterOrganizationServiceServer(s, orgService{f: f})
	projectv2.RegisterProjectServiceServer(s, projectService{f: f})
	userv2.RegisterUserServiceServer(s, userService{f: f})
	authzv2.RegisterAuthorizationServiceServer(s, authzService{f: f})
	appv2.RegisterApplicationServiceServer(s, appService{f: f})
	management.RegisterManagementServiceServer(s, mgmtService{f: f})
	go func() { _ = s.Serve(lis) }()
	t.Cleanup(s.Stop)
	return "http://" + lis.Addr().String()
}

// record keeps the authority and the credential of the latest call.
func (f *fakeZitadel) record(ctx context.Context, req any, _ *grpc.UnaryServerInfo, h grpc.UnaryHandler) (any, error) {
	md, _ := metadata.FromIncomingContext(ctx)
	f.mu.Lock()
	f.authority, f.auth, f.instance = first(md, ":authority"), first(md, "authorization"), first(md, "x-zitadel-instance-host")
	f.mu.Unlock()
	return h(ctx, req)
}

func first(md metadata.MD, key string) string {
	if v := md.Get(key); len(v) > 0 {
		return v[0]
	}
	return ""
}

// exists is the answer for an object that is there already, else it counts a write.
func (f *fakeZitadel) exists(existed bool) error {
	if existed {
		return status.Error(codes.AlreadyExists, "already exists")
	}
	f.writes++
	return nil
}

type orgService struct {
	orgv2.UnimplementedOrganizationServiceServer
	f *fakeZitadel
}

func (s orgService) AddOrganization(_ context.Context, r *orgv2.AddOrganizationRequest) (*orgv2.AddOrganizationResponse, error) {
	s.f.mu.Lock()
	defer s.f.mu.Unlock()
	var id string
	if r.OrgId != nil { //nolint:staticcheck // SA1019: the run sets the ID through this field, so the fake reads it.
		id = *r.OrgId //nolint:staticcheck // SA1019: see above.
	}
	_, ok := s.f.orgs[id]
	if !ok {
		s.f.orgs[id] = ""
	}
	return &orgv2.AddOrganizationResponse{}, s.f.exists(ok)
}

func (s orgService) AddOrganizationDomain(_ context.Context, r *orgv2.AddOrganizationDomainRequest) (*orgv2.AddOrganizationDomainResponse, error) {
	s.f.mu.Lock()
	defer s.f.mu.Unlock()
	ok := s.f.domains[r.GetDomain()]
	s.f.domains[r.GetDomain()] = true
	return &orgv2.AddOrganizationDomainResponse{}, s.f.exists(ok)
}

func (s orgService) ListOrganizations(context.Context, *orgv2.ListOrganizationsRequest) (*orgv2.ListOrganizationsResponse, error) {
	s.f.mu.Lock()
	defer s.f.mu.Unlock()
	out := &orgv2.ListOrganizationsResponse{}
	for id, d := range s.f.orgs {
		out.Result = append(out.Result, &orgv2.Organization{Id: id, PrimaryDomain: d})
	}
	return out, nil
}

type projectService struct {
	projectv2.UnimplementedProjectServiceServer
	f *fakeZitadel
}

func (s projectService) CreateProject(_ context.Context, r *projectv2.CreateProjectRequest) (*projectv2.CreateProjectResponse, error) {
	s.f.mu.Lock()
	defer s.f.mu.Unlock()
	ok := s.f.projects[r.GetProjectId()]
	s.f.projects[r.GetProjectId()] = true
	return &projectv2.CreateProjectResponse{}, s.f.exists(ok)
}

func (s projectService) AddProjectRole(_ context.Context, r *projectv2.AddProjectRoleRequest) (*projectv2.AddProjectRoleResponse, error) {
	s.f.mu.Lock()
	defer s.f.mu.Unlock()
	ok := s.f.roles[r.GetRoleKey()]
	s.f.roles[r.GetRoleKey()] = true
	return &projectv2.AddProjectRoleResponse{}, s.f.exists(ok)
}

type userService struct {
	userv2.UnimplementedUserServiceServer
	f *fakeZitadel
}

func (s userService) CreateUser(_ context.Context, r *userv2.CreateUserRequest) (*userv2.CreateUserResponse, error) {
	s.f.mu.Lock()
	defer s.f.mu.Unlock()
	if _, ok := s.f.users[r.GetUserId()]; ok {
		// Zitadel answers an existing user ID with a failed precondition, not AlreadyExists.
		return nil, status.Error(codes.FailedPrecondition, "user already exists")
	}
	var machine *userv2.MachineUser // nil for a human
	if m := r.GetMachine(); m != nil {
		machine = &userv2.MachineUser{Name: m.GetName(), AccessTokenType: m.GetAccessTokenType()}
	}
	s.f.users[r.GetUserId()] = machine
	return &userv2.CreateUserResponse{}, s.f.exists(false)
}

func (s userService) GetUserByID(_ context.Context, r *userv2.GetUserByIDRequest) (*userv2.GetUserByIDResponse, error) {
	s.f.mu.Lock()
	defer s.f.mu.Unlock()
	m, ok := s.f.users[r.GetUserId()]
	if !ok {
		return nil, status.Error(codes.NotFound, "user not found")
	}
	user := &userv2.User{UserId: r.GetUserId()}
	if m != nil {
		user.Type = &userv2.User_Machine{Machine: &userv2.MachineUser{
			HasSecret: s.f.secrets[r.GetUserId()] != "", AccessTokenType: m.GetAccessTokenType(),
		}}
	} else {
		user.Type = &userv2.User_Human{Human: &userv2.HumanUser{}}
	}
	return &userv2.GetUserByIDResponse{User: user}, nil
}

func (s userService) UpdateUser(_ context.Context, r *userv2.UpdateUserRequest) (*userv2.UpdateUserResponse, error) {
	s.f.mu.Lock()
	defer s.f.mu.Unlock()
	m := s.f.users[r.GetUserId()]
	if m == nil {
		return nil, status.Error(codes.NotFound, "machine user not found")
	}
	m.AccessTokenType = r.GetMachine().GetAccessTokenType()
	s.f.writes++
	return &userv2.UpdateUserResponse{}, nil
}

func (s userService) AddSecret(_ context.Context, r *userv2.AddSecretRequest) (*userv2.AddSecretResponse, error) {
	s.f.mu.Lock()
	defer s.f.mu.Unlock()
	id := r.GetUserId()
	s.f.secrets[id] = "secret-" + id + "-" + time.Now().Format(time.RFC3339Nano)
	s.f.writes++
	return &userv2.AddSecretResponse{ClientSecret: s.f.secrets[id]}, nil
}

type authzService struct {
	authzv2.UnimplementedAuthorizationServiceServer
	f *fakeZitadel
}

func (s authzService) ListAuthorizations(_ context.Context, r *authzv2.ListAuthorizationsRequest) (*authzv2.ListAuthorizationsResponse, error) {
	s.f.mu.Lock()
	defer s.f.mu.Unlock()
	id := r.GetFilters()[0].GetInUserIds().GetIds()[0]
	out := &authzv2.ListAuthorizationsResponse{}
	if roles, ok := s.f.authz[id]; ok {
		a := &authzv2.Authorization{Id: id, Project: &authzv2.Project{Id: "000000000000000001"}}
		for _, k := range roles {
			a.Roles = append(a.Roles, &authzv2.Role{Key: k})
		}
		out.Authorizations = append(out.Authorizations, a)
	}
	return out, nil
}

func (s authzService) CreateAuthorization(_ context.Context, r *authzv2.CreateAuthorizationRequest) (*authzv2.CreateAuthorizationResponse, error) {
	s.f.mu.Lock()
	defer s.f.mu.Unlock()
	_, ok := s.f.authz[r.GetUserId()]
	s.f.authz[r.GetUserId()] = r.GetRoleKeys()
	return &authzv2.CreateAuthorizationResponse{}, s.f.exists(ok)
}

func (s authzService) UpdateAuthorization(_ context.Context, r *authzv2.UpdateAuthorizationRequest) (*authzv2.UpdateAuthorizationResponse, error) {
	s.f.mu.Lock()
	defer s.f.mu.Unlock()
	s.f.authz[r.GetId()] = r.GetRoleKeys()
	s.f.writes++
	return &authzv2.UpdateAuthorizationResponse{}, nil
}

func (s authzService) DeleteAuthorization(_ context.Context, r *authzv2.DeleteAuthorizationRequest) (*authzv2.DeleteAuthorizationResponse, error) {
	s.f.mu.Lock()
	defer s.f.mu.Unlock()
	delete(s.f.authz, r.GetId())
	s.f.writes++
	return &authzv2.DeleteAuthorizationResponse{}, nil
}

type appService struct {
	appv2.UnimplementedApplicationServiceServer
	f *fakeZitadel
}

func (s appService) GetApplication(_ context.Context, r *appv2.GetApplicationRequest) (*appv2.GetApplicationResponse, error) {
	s.f.mu.Lock()
	defer s.f.mu.Unlock()
	uris, ok := s.f.apps[r.GetApplicationId()]
	if !ok {
		return nil, status.Error(codes.NotFound, "application not found")
	}
	return &appv2.GetApplicationResponse{Application: &appv2.Application{
		Configuration: &appv2.Application_OidcConfiguration{OidcConfiguration: &appv2.OIDCConfiguration{
			ClientId: "client-1", RedirectUris: uris, PostLogoutRedirectUris: uris,
		}},
	}}, nil
}

func (s appService) CreateApplication(_ context.Context, r *appv2.CreateApplicationRequest) (*appv2.CreateApplicationResponse, error) {
	s.f.mu.Lock()
	defer s.f.mu.Unlock()
	s.f.apps[r.GetApplicationId()] = r.GetOidcConfiguration().GetRedirectUris()
	s.f.writes++
	return &appv2.CreateApplicationResponse{ApplicationType: &appv2.CreateApplicationResponse_OidcConfiguration{
		OidcConfiguration: &appv2.CreateOIDCApplicationResponse{ClientId: "client-1"},
	}}, nil
}

func (s appService) UpdateApplication(_ context.Context, r *appv2.UpdateApplicationRequest) (*appv2.UpdateApplicationResponse, error) {
	s.f.mu.Lock()
	defer s.f.mu.Unlock()
	s.f.apps[r.GetApplicationId()] = r.GetOidcConfiguration().GetRedirectUris()
	s.f.writes++
	return &appv2.UpdateApplicationResponse{}, nil
}

type mgmtService struct {
	management.UnimplementedManagementServiceServer
	f *fakeZitadel
}

func (s mgmtService) SetPrimaryOrgDomain(ctx context.Context, r *management.SetPrimaryOrgDomainRequest) (*management.SetPrimaryOrgDomainResponse, error) {
	md, _ := metadata.FromIncomingContext(ctx)
	s.f.mu.Lock()
	defer s.f.mu.Unlock()
	s.f.orgs[first(md, "x-zitadel-orgid")] = r.GetDomain()
	s.f.writes++
	return &management.SetPrimaryOrgDomainResponse{}, nil
}

func (s mgmtService) AddOrgMember(ctx context.Context, r *management.AddOrgMemberRequest) (*management.AddOrgMemberResponse, error) {
	s.f.mu.Lock()
	defer s.f.mu.Unlock()
	if !slices.Equal(r.GetRoles(), []string{"ORG_OWNER"}) {
		return nil, status.Error(codes.InvalidArgument, "an owner needs the role ORG_OWNER")
	}
	md, _ := metadata.FromIncomingContext(ctx)
	s.f.memberOrg = first(md, "x-zitadel-orgid")
	ok := s.f.members[r.GetUserId()]
	s.f.members[r.GetUserId()] = true
	return &management.AddOrgMemberResponse{}, s.f.exists(ok)
}
