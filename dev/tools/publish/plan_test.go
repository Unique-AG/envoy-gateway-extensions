package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestDecide(t *testing.T) {
	t.Parallel()
	day := time.Date(2026, 12, 12, 0, 0, 0, 0, time.UTC)
	tests := []struct {
		name     string
		manifest string
		config   string
		changed  string
		remote   string
		snapshot bool
		gitErr   error
		want     plan
		wantErr  string
	}{
		{
			name: "release commit with an untagged version", manifest: `{".": "0.2.0"}`,
			changed: ".release-please-manifest.json\n",
			want:    plan{kind: "release", version: "0.2.0", tag: "v0.2.0"},
		},
		{
			name: "release commit in a dry run", manifest: `{".": "0.2.0"}`, snapshot: true,
			changed: ".release-please-manifest.json\n",
			want:    plan{kind: "snapshot", version: "0.2.1-dev.20261212.5.g0a1b2c3"},
		},
		{
			name: "release commit whose tag exists", manifest: `{".": "0.2.0"}`,
			changed: ".release-please-manifest.json\n", remote: "abc\trefs/tags/v0.2.0\n",
			want: plan{kind: "snapshot", version: "0.2.1-dev.20261212.5.g0a1b2c3"},
		},
		{
			name: "ordinary commit after a release", manifest: `{".": "0.2.0"}`,
			want: plan{kind: "snapshot", version: "0.2.1-dev.20261212.5.g0a1b2c3"},
		},
		{
			name: "before the first release", manifest: `{}`,
			want: plan{kind: "snapshot", version: "0.1.0-dev.20261212.5.g0a1b2c3"},
		},
		{name: "broken manifest", manifest: `{".": 1}`, wantErr: "parse"},
		{name: "manifest with a pre-release", manifest: `{".": "0.2.0-rc.1"}`, wantErr: "not a release version"},
		{name: "no initial version", manifest: `{}`, config: `{}`, wantErr: "no initial-version"},
		{name: "git fails", manifest: `{".": "0.2.0"}`, gitErr: errors.New("no parent"), wantErr: "compare the manifest"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			manifest := filepath.Join(dir, ".release-please-manifest.json")
			config := filepath.Join(dir, "release-please-config.json")
			if tt.config == "" {
				tt.config = `{"initial-version": "0.1.0"}`
			}
			writeFile(t, manifest, tt.manifest)
			writeFile(t, config, tt.config)
			git := func(_ context.Context, args ...string) (string, error) {
				if tt.gitErr != nil {
					return "", tt.gitErr
				}
				switch args[0] {
				case "diff":
					return tt.changed, nil
				case "rev-parse":
					return commit + "\n", nil
				}
				return tt.remote, nil
			}
			got, err := decide(context.Background(), git, planInput{
				manifest: manifest, config: config, run: 5, at: day, remote: "origin", snapshot: tt.snapshot,
			})
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("decide() error = %v, want %q", err, tt.wantErr)
				}
				return
			}
			if err != nil || got != tt.want {
				t.Fatalf("decide() = %+v, %v; want %+v", got, err, tt.want)
			}
		})
	}
}

func TestPlanWrite(t *testing.T) {
	t.Parallel()
	var b bytes.Buffer
	if err := (plan{kind: "release", version: "0.2.0", tag: "v0.2.0"}).write(&b); err != nil {
		t.Fatal(err)
	}
	if want := "kind=release\nversion=0.2.0\ntag=v0.2.0\n"; b.String() != want {
		t.Errorf("write() = %q, want %q", b.String(), want)
	}
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}
