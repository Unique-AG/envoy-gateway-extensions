package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

func TestDecide(t *testing.T) {
	t.Parallel()
	day := time.Date(2026, 12, 12, 0, 0, 0, 0, time.UTC)
	const (
		manifestChanged = ".release-please-manifest.json\n"
		releaseTitle    = "chore(release): release 0.2.0"
		snapshot        = "0.2.1-dev.20261212.5.g0a1b2c3"
	)
	tests := []struct {
		name     string
		kind     string
		manifest string
		config   string
		changed  string
		subject  string
		remote   string
		gitErr   error
		want     plan
		wantErr  string
	}{
		{
			name: "release merge with an untagged version", kind: kindRelease, manifest: `{".": "0.2.0"}`,
			changed: manifestChanged, subject: releaseTitle + " (#12)",
			want: plan{kind: kindRelease, version: "0.2.0", tag: "v0.2.0"},
		},
		{
			name: "release merge without the pull request number", kind: kindRelease, manifest: `{".": "0.2.0"}`,
			changed: manifestChanged, subject: releaseTitle,
			want: plan{kind: kindRelease, version: "0.2.0", tag: "v0.2.0"},
		},
		{
			name: "release run on a hand-made manifest change", kind: kindRelease, manifest: `{".": "0.2.0"}`,
			changed: manifestChanged, subject: "fix(release): correct the manifest (#13)",
			wantErr: "not the release pull request title",
		},
		{
			name: "release run on a title for another version", kind: kindRelease, manifest: `{".": "0.2.0"}`,
			changed: manifestChanged, subject: "chore(release): release 0.2.1 (#12)",
			wantErr: "not the release pull request title",
		},
		{
			name: "release run on a commit that left the manifest", kind: kindRelease, manifest: `{".": "0.2.0"}`,
			subject: releaseTitle, wantErr: "did not change",
		},
		{
			name: "release run whose tag exists", kind: kindRelease, manifest: `{".": "0.2.0"}`,
			changed: manifestChanged, subject: releaseTitle, remote: "abc\trefs/tags/v0.2.0\n",
			wantErr: "exists already",
		},
		{
			name: "release run before the first release", kind: kindRelease, manifest: `{}`,
			wantErr: "names no released version",
		},
		{
			name: "release run with a title pattern without the version", kind: kindRelease, manifest: `{".": "0.2.0"}`,
			config:  `{"initial-version": "0.1.0", "pull-request-title-pattern": "chore(release): release"}`,
			changed: manifestChanged, subject: releaseTitle, wantErr: "needs ${version}",
		},
		{
			name: "release run with a git failure", kind: kindRelease, manifest: `{".": "0.2.0"}`,
			gitErr: errors.New("no parent"), wantErr: "compare the manifest",
		},
		{
			name: "snapshot of the release merge in a dry run", kind: kindSnapshot, manifest: `{".": "0.2.0"}`,
			changed: manifestChanged, subject: releaseTitle,
			want: plan{kind: kindSnapshot, version: snapshot},
		},
		{
			name: "snapshot after a release", kind: kindSnapshot, manifest: `{".": "0.2.0"}`,
			want: plan{kind: kindSnapshot, version: snapshot},
		},
		{
			name: "snapshot before the first release", kind: kindSnapshot, manifest: `{}`,
			want: plan{kind: kindSnapshot, version: "0.1.0-dev.20261212.5.g0a1b2c3"},
		},
		{
			name: "snapshot with a git failure", kind: kindSnapshot, manifest: `{}`, gitErr: errors.New("no repository"),
			wantErr: "read the checked-out commit",
		},
		{name: "unknown kind", kind: "nightly", manifest: `{}`, wantErr: `kind "nightly"`},
		{name: "broken manifest", kind: kindSnapshot, manifest: `{".": 1}`, wantErr: "parse"},
		{
			name: "manifest with a pre-release", kind: kindSnapshot, manifest: `{".": "0.2.0-rc.1"}`,
			wantErr: "not a release version",
		},
		{name: "no initial version", kind: kindSnapshot, manifest: `{}`, config: `{}`, wantErr: "no initial-version"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			manifest := filepath.Join(dir, ".release-please-manifest.json")
			config := filepath.Join(dir, "release-please-config.json")
			if tt.config == "" {
				tt.config = `{"initial-version": "0.1.0", "pull-request-title-pattern": "chore(release): release ${version}"}`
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
				case "log":
					return tt.subject + "\n", nil
				}
				return tt.remote, nil
			}
			got, err := decide(context.Background(), git, planInput{
				manifest: manifest, config: config, run: 5, at: day, remote: "origin", kind: tt.kind,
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

// TestSnapshotWorkflowLeavesTheReleaseMerge keeps the subject prefix the snapshot workflow skips equal to the start of
// the title release-please gives the release pull request, which the release plan requires.
func TestSnapshotWorkflowLeavesTheReleaseMerge(t *testing.T) {
	t.Parallel()
	root := filepath.Join("..", "..", "..")
	workflow, err := os.ReadFile(filepath.Join("..", "..", "..", ".github", "workflows", "snapshot.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`!startsWith\(github\.event\.head_commit\.message, '([^']+)'\)`).FindSubmatch(workflow)
	if m == nil {
		t.Fatal("snapshot.yaml: no condition on the commit subject")
	}
	c, err := readConfig(filepath.Join(root, "release-please-config.json"))
	if err != nil {
		t.Fatal(err)
	}
	prefix, _, found := strings.Cut(c.TitlePattern, "${version}")
	if !found || prefix != string(m[1]) {
		t.Errorf("snapshot.yaml skips subjects starting with %q, release-please titles %q", m[1], c.TitlePattern)
	}
}
