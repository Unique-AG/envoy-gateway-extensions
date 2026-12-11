package idpsetup

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"time"

	sdk "github.com/zitadel/zitadel-go/v3/pkg/client"
	appv2 "github.com/zitadel/zitadel-go/v3/pkg/client/zitadel/application/v2"
	authzv2 "github.com/zitadel/zitadel-go/v3/pkg/client/zitadel/authorization/v2"
	"github.com/zitadel/zitadel-go/v3/pkg/client/zitadel/management"
	orgv2 "github.com/zitadel/zitadel-go/v3/pkg/client/zitadel/org/v2"
	projectv2 "github.com/zitadel/zitadel-go/v3/pkg/client/zitadel/project/v2"
	userv2 "github.com/zitadel/zitadel-go/v3/pkg/client/zitadel/user/v2"
	sdkconfig "github.com/zitadel/zitadel-go/v3/pkg/zitadel"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

// callTimeout bounds one API call.
const callTimeout = 30 * time.Second

// errNotFound and errExists are the answers NotFound and AlreadyExists of the Zitadel API.
var (
	errNotFound = errors.New("not found")
	errExists   = errors.New("already exists")
)

// zitadel calls the Zitadel API in-cluster with the official client: gRPC over HTTP/2 without TLS, the admin token of
// the first machine user as credential. The instance is picked by the authority of the call.
type zitadel struct {
	org     orgv2.OrganizationServiceClient
	project projectv2.ProjectServiceClient
	user    userv2.UserServiceClient
	app     appv2.ApplicationServiceClient
	authz   authzv2.AuthorizationServiceClient
	mgmt    management.ManagementServiceClient
	closer  *sdk.Client
}

// newZitadel connects to apiURL (http://host:port, lazily: the first call dials) and presents instanceHost as the
// authority of every call and as its instance host header, which is how Zitadel finds the instance behind an
// in-cluster address.
func newZitadel(ctx context.Context, apiURL, instanceHost, token string) (*zitadel, error) {
	u, err := url.Parse(apiURL)
	if err != nil || u.Scheme != "http" || u.Hostname() == "" {
		return nil, fmt.Errorf("the API address %q is no http URL", apiURL)
	}
	port := u.Port()
	if port == "" {
		port = "80"
	}
	c, err := sdk.New(ctx,
		sdkconfig.New(u.Hostname(), sdkconfig.WithInsecure(port),
			sdkconfig.WithTransportHeader("Host", instanceHost),
			sdkconfig.WithTransportHeader("X-Zitadel-Instance-Host", instanceHost)),
		sdk.WithAuth(sdk.PAT(token)))
	if err != nil {
		return nil, fmt.Errorf("connect to zitadel: %w", err)
	}
	return &zitadel{
		org: c.OrganizationServiceV2(), project: c.ProjectServiceV2(), user: c.UserServiceV2(),
		app: c.ApplicationServiceV2(), authz: c.AuthorizationServiceV2(), mgmt: c.ManagementService(), closer: c,
	}, nil
}

func (z *zitadel) close() error {
	if err := z.closer.Close(); err != nil {
		return fmt.Errorf("close the zitadel connection: %w", err)
	}
	return nil
}

// call runs one API method with the call timeout and names the method in its error. NotFound and AlreadyExists
// become errNotFound and errExists, which the provisioner reads; any other status stays in the chain.
func call[Q, R any](ctx context.Context, name string, method func(context.Context, *Q, ...grpc.CallOption) (*R, error), req *Q) (*R, error) {
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	resp, err := method(ctx, req)
	switch status.Code(err) {
	case codes.OK:
		return resp, nil
	case codes.NotFound:
		return nil, fmt.Errorf("%s: %w", name, errNotFound)
	case codes.AlreadyExists:
		return nil, fmt.Errorf("%s: %w", name, errExists)
	default:
		return nil, fmt.Errorf("%s: %w", name, err)
	}
}

// inOrg directs a management call (it has no organization field) to the organization.
func inOrg(ctx context.Context, orgID string) context.Context {
	return metadata.AppendToOutgoingContext(ctx, "x-zitadel-orgid", orgID)
}

// wasCreated reports whether a create call created the object; an existing one is no error.
func wasCreated[R any](_ *R, err error) (bool, error) {
	if errors.Is(err, errExists) {
		return false, nil
	}
	return err == nil, err
}

// waitReady retries a cheap authenticated call until Zitadel answers it, so a run started while the instance still
// starts up does not fail on its first request.
func (z *zitadel) waitReady(ctx context.Context, timeout, interval time.Duration) error {
	deadline := time.Now().Add(timeout)
	for {
		_, err := call(ctx, "ListOrganizations", z.org.ListOrganizations, &orgv2.ListOrganizationsRequest{})
		if err == nil {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("zitadel did not answer within %s: %w", timeout, err)
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("wait for zitadel: %w", ctx.Err())
		case <-time.After(interval):
		}
	}
}

// sameSet reports whether a and b hold the same strings, in any order.
func sameSet(a, b []string) bool {
	x, y := slices.Clone(a), slices.Clone(b)
	slices.Sort(x)
	slices.Sort(y)
	return slices.Equal(x, y)
}
