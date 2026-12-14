package main

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRunArguments(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		args    []string
		wantErr string
	}{
		{name: "no command", args: nil, wantErr: flag.ErrHelp.Error()},
		{name: "unknown command", args: []string{"tag"}, wantErr: `unknown command "tag"`},
		{name: "promote without an artifact", args: []string{"promote", "-dry-run"}, wantErr: "required flag"},
		{name: "promote without a target", args: []string{"promote", "-artifact", "x@" + testDigest}, wantErr: "<public tag>"},
		{name: "digest with an extra argument", args: []string{"digest", "-ref", "x:1", "y"}, wantErr: "unexpected arguments"},
		{name: "stamp without digest", args: []string{"stamp", "-out", "o", "-version", "0.1.0", "-image-chart", "svc"}, wantErr: "required flag"},
		{name: "staging prune without a selection", args: []string{"prune-staging", "-repository", "ghcr.io/x/y"}, wantErr: "required flag"},
		{name: "plan with a bad date", args: []string{"plan", "-date", "12.12.2026"}, wantErr: "-date"},
		{name: "verify-tested without a sha", args: []string{"verify-tested", "-repository", "example/repo"}, wantErr: "required flag"},
		{name: "unknown owner type", args: []string{"prune-snapshots", "-repository", "ghcr.io/x/y", "-owner-type", "teams"}, wantErr: "orgs or users"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			err := run(context.Background(), tt.args, &bytes.Buffer{})
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("run(%q) = %v, want %q", tt.args, err, tt.wantErr)
			}
		})
	}
}

func TestRunStamp(t *testing.T) {
	t.Parallel()
	out := filepath.Join(t.TempDir(), "out")
	var b bytes.Buffer
	err := run(context.Background(), []string{
		"stamp", "-charts", testCharts(t), "-out", out, "-version", "0.3.0",
		"-image-chart", "svc", "-image-digest", testDigest,
	}, &b)
	if err != nil || b.String() != "svc\numbrella\n" {
		t.Fatalf("run(stamp) = %v, printed %q", err, b.String())
	}
}

func TestRunPruneDryRunNeedsNoToken(t *testing.T) {
	t.Setenv("GITHUB_TOKEN", "")
	fake := &fakePackages{packages: map[string][]packageVersion{
		"svc": {version(1, 60*24*time.Hour, "0.1.1-dev.20261001.1.g0a1b2c3"), version(2, time.Hour, "0.1.1-dev.20261212.2.g0a1b2c3")},
	}}
	srv := httptest.NewServer(fake)
	t.Cleanup(srv.Close)
	args := []string{"prune-snapshots", "-api", srv.URL, "-repository", "ghcr.io/example/svc", "-keep", "1", "-dry-run"}
	// The fake answers 401 without the test token, which shows that the dry run reached the API.
	if err := run(context.Background(), args, &bytes.Buffer{}); err == nil || !strings.Contains(err.Error(), "401") {
		t.Fatalf("run(prune-snapshots) = %v, want the API's 401", err)
	}
	args = []string{"prune-staging", "-repository", "ghcr.io/example/svc", "-tag", "0.2.0"}
	if err := run(context.Background(), args, &bytes.Buffer{}); err == nil || !strings.Contains(err.Error(), "GITHUB_TOKEN") {
		t.Fatalf("run(prune-staging) without a token = %v", err)
	}
	if !errors.Is(run(context.Background(), nil, &bytes.Buffer{}), flag.ErrHelp) {
		t.Error("run() without a command is no help request")
	}
}
