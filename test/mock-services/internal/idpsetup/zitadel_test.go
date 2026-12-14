package idpsetup

import (
	"context"
	"errors"
	"strings"
	"testing"

	orgv2 "github.com/zitadel/zitadel-go/v3/pkg/client/zitadel/org/v2"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// answer is a method that fails with err.
func answer(err error) func(context.Context, *orgv2.ListOrganizationsRequest, ...grpc.CallOption) (*orgv2.ListOrganizationsResponse, error) {
	return func(context.Context, *orgv2.ListOrganizationsRequest, ...grpc.CallOption) (*orgv2.ListOrganizationsResponse, error) {
		return &orgv2.ListOrganizationsResponse{}, err
	}
}

func TestCallMapsStatusCodes(t *testing.T) {
	t.Parallel()
	other := status.Error(codes.Internal, "boom")
	for name, tc := range map[string]struct {
		err      error
		is       error
		contains string
	}{
		"ok":             {nil, nil, ""},
		"not found":      {status.Error(codes.NotFound, "x"), errNotFound, "Method: not found"},
		"already exists": {status.Error(codes.AlreadyExists, "x"), errExists, "Method: already exists"},
		"other":          {other, other, "Method: rpc error: code = Internal desc = boom"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, err := call(context.Background(), "Method", answer(tc.err), &orgv2.ListOrganizationsRequest{})
			if tc.is == nil {
				if err != nil {
					t.Fatalf("got %v", err)
				}
				return
			}
			if !errors.Is(err, tc.is) || !strings.Contains(err.Error(), tc.contains) {
				t.Fatalf("got %v, want %v containing %q", err, tc.is, tc.contains)
			}
			if name == "other" && (errors.Is(err, errNotFound) || errors.Is(err, errExists)) {
				t.Fatal("another status reads as not found or exists")
			}
		})
	}
}

func TestWasCreated(t *testing.T) {
	t.Parallel()
	if ok, err := wasCreated[int](nil, nil); !ok || err != nil {
		t.Errorf("a create reports %v, %v", ok, err)
	}
	if ok, err := wasCreated[int](nil, errExists); ok || err != nil {
		t.Errorf("an existing object reports %v, %v", ok, err)
	}
	if ok, err := wasCreated[int](nil, errNotFound); ok || !errors.Is(err, errNotFound) {
		t.Errorf("another error reports %v, %v", ok, err)
	}
}

func TestNewZitadelNeedsAnHTTPAddress(t *testing.T) {
	t.Parallel()
	for _, addr := range []string{"zitadel:8080", "https://zitadel:8080", "http://"} {
		if _, err := newZitadel(context.Background(), addr, "id.example.test", "pat"); err == nil {
			t.Errorf("newZitadel(%q) succeeded", addr)
		}
	}
}
