package main

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
)

const (
	testTag    = "ghcr.io/example/envoy-gateway-ext-authz:1.2.3"
	testSource = "ghcr.io/example/envoy-gateway-ext-authz:sha-commit"
)

// reply is what the stand-in for docker buildx imagetools answers to one subcommand.
type reply struct {
	out string
	err error
}

func TestTagOnce(t *testing.T) {
	t.Parallel()
	failed := errors.New("exit status 1")
	tests := []struct {
		name       string
		inspect    reply
		create     reply
		wantCreate bool
		wantOut    string
		wantErr    string
	}{
		{
			name:    "existing tag stays",
			inspect: reply{out: "Name: " + testTag + "\nMediaType: application/vnd.oci.image.index.v1+json\n"},
			wantOut: testTag + " exists and stays as it is",
		},
		{
			name:       "missing tag is created",
			inspect:    reply{out: "ERROR: " + testTag + ": not found\n", err: failed},
			wantCreate: true,
			wantOut:    testTag + " created from " + testSource,
		},
		{
			name:    "unreachable registry stops",
			inspect: reply{out: `ERROR: failed to do request: Head "https://ghcr.io/v2/example/envoy-gateway-ext-authz/manifests/1.2.3": dial tcp: lookup ghcr.io: no such host`, err: failed},
			wantErr: "left untouched",
		},
		{
			name:    "denied lookup stops",
			inspect: reply{out: "ERROR: failed to authorize: failed to fetch anonymous token: unexpected status: 403 Forbidden\n", err: failed},
			wantErr: "403 Forbidden",
		},
		{
			name:    "server error that ends in not found stops",
			inspect: reply{out: "ERROR: unexpected status from HEAD request: 404 page not found\n", err: failed},
			wantErr: "left untouched",
		},
		{
			name:    "failure without output stops",
			inspect: reply{err: context.DeadlineExceeded},
			wantErr: "left untouched",
		},
		{
			name:       "failed creation is reported",
			inspect:    reply{out: "ERROR: " + testTag + ": not found\n", err: failed},
			create:     reply{out: "ERROR: " + testSource + ": not found\n", err: failed},
			wantCreate: true,
			wantErr:    "create " + testTag + " from " + testSource,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var calls [][]string
			run := func(_ context.Context, args ...string) (string, error) {
				calls = append(calls, args)
				if args[0] == "inspect" {
					return tt.inspect.out, tt.inspect.err
				}
				return tt.create.out, tt.create.err
			}
			var out bytes.Buffer
			err := tagOnce(context.Background(), run, testTag, testSource, &out)
			switch {
			case tt.wantErr == "" && err != nil:
				t.Fatalf("tagOnce() = %v, want nil", err)
			case tt.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tt.wantErr)):
				t.Fatalf("tagOnce() = %v, want an error containing %q", err, tt.wantErr)
			}
			if !strings.Contains(out.String(), tt.wantOut) {
				t.Errorf("output %q, want it to contain %q", out.String(), tt.wantOut)
			}
			created := len(calls) == 2
			if created != tt.wantCreate {
				t.Fatalf("calls %q: creation ran = %v, want %v", calls, created, tt.wantCreate)
			}
			if created && strings.Join(calls[1], " ") != "create --tag "+testTag+" "+testSource {
				t.Errorf("creation called with %q", calls[1])
			}
		})
	}
}
