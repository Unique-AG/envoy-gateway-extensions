package main

import (
	"slices"
	"strings"
	"testing"
	"time"

	helmsemver "github.com/Masterminds/semver/v3"
	"github.com/google/go-containerregistry/pkg/name"
)

// commit starts with 0, so a version that carried it as a bare numeric identifier would be invalid SemVer.
const commit = "0a1b2c3d4e5f60718293a4b5c6d7e8f901234567"

func TestSnapshotVersion(t *testing.T) {
	t.Parallel()
	day := time.Date(2026, 12, 12, 23, 30, 0, 0, time.FixedZone("east", 2*3600))
	tests := []struct {
		name     string
		released string
		initial  string
		run      int
		commit   string
		want     string
		wantErr  string
	}{
		{name: "before the first release", initial: "0.1.0", run: 7, want: "0.1.0-dev.20261212.7.g0a1b2c3"},
		{name: "after a release", released: "0.3.9", initial: "0.1.0", run: 17, want: "0.3.10-dev.20261212.17.g0a1b2c3"},
		{
			name: "after general availability", released: "1.0.0", initial: "0.1.0", run: 1,
			want: "1.0.1-dev.20261212.1.g0a1b2c3",
		},
		{name: "released pre-release", released: "1.0.0-rc.1", initial: "0.1.0", wantErr: "released version"},
		{name: "broken initial version", initial: "0.1", wantErr: "initial version"},
		{name: "negative run", initial: "0.1.0", run: -1, wantErr: "negative"},
		{name: "short commit", initial: "0.1.0", commit: "0a1b2c3", wantErr: "no full lower-case sha"},
		{name: "upper-case commit", initial: "0.1.0", commit: strings.ToUpper(commit), wantErr: "no full lower-case sha"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if tt.commit == "" {
				tt.commit = commit
			}
			got, err := snapshotVersion(tt.released, tt.initial, day, tt.run, tt.commit)
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("snapshotVersion() error = %v, want %q", err, tt.wantErr)
				}
				return
			}
			if err != nil || got != tt.want {
				t.Fatalf("snapshotVersion() = %q, %v; want %q", got, err, tt.want)
			}
			if err := validVersion(got); err != nil {
				t.Errorf("snapshot %q: %v", got, err)
			}
			if !snapshotTag.MatchString(got) {
				t.Errorf("snapshot %q does not match the retention pattern", got)
			}
		})
	}
}

// TestSnapshotVersionConsumers checks a snapshot as the image tag, the Helm chart version and its order among the
// releases and the other snapshots; Helm parses chart versions with Masterminds semver, strictly.
func TestSnapshotVersionConsumers(t *testing.T) {
	t.Parallel()
	day := time.Date(2026, 12, 12, 0, 0, 0, 0, time.UTC)
	snapshot := func(released string, at time.Time, run int, sha string) string {
		t.Helper()
		v, err := snapshotVersion(released, "0.1.0", at, run, sha)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	// In the order SemVer must sort them: a later run sorts higher whatever its commit, a release above its snapshots.
	ordered := []string{
		"0.2.0",
		snapshot("0.2.0", day, 9, "f"+commit[1:]),
		snapshot("0.2.0", day, 10, commit),
		snapshot("0.2.0", day.AddDate(0, 0, 1), 11, "e"+commit[1:]),
		"0.2.1",
		snapshot("0.2.1", day.AddDate(0, 0, 1), 12, commit),
		"0.3.0",
	}
	parsed := make([]*helmsemver.Version, 0, len(ordered))
	for _, v := range ordered {
		sv, err := helmsemver.StrictNewVersion(v)
		if err != nil {
			t.Fatalf("%q is no chart version Helm accepts: %v", v, err)
		}
		parsed = append(parsed, sv)
		if _, err := name.NewTag("ghcr.io/example/svc:"+v, name.StrictValidation); err != nil {
			t.Errorf("%q is no OCI tag: %v", v, err)
		}
	}
	shuffled := slices.Clone(parsed)
	slices.Reverse(shuffled)
	slices.SortFunc(shuffled, func(a, b *helmsemver.Version) int { return a.Compare(b) })
	for i, v := range shuffled {
		if v.Original() != ordered[i] {
			t.Errorf("position %d sorts as %q, want %q", i, v.Original(), ordered[i])
		}
	}
}

func TestVersionShapes(t *testing.T) {
	t.Parallel()
	tests := []struct {
		version  string
		valid    bool
		snapshot bool
	}{
		{version: "0.1.0", valid: true},
		{version: "10.20.30", valid: true},
		{version: "0.2.0-dev.20261212.17.g0a1b2c3", valid: true, snapshot: true},
		{version: "0.2.0-dev.20261212.17", valid: true},
		{version: "0.2.0-dev.20261212.17.0a1b2c3", valid: true},
		{version: "0.2.0-dev.20261212.17.01234567"},
		{version: "0.2.0-dev.20261212.17.gabc", valid: true},
		{version: "0.2.0-rc.1", valid: true},
		{version: "v0.1.0"},
		{version: "0.1"},
		{version: "01.1.0"},
		{version: "0.1.0+abc"},
		{version: "0.1.0-dev.01"},
		{version: "0.2.0-dev.2026121.17.g0a1b2c3", valid: true},
	}
	for _, tt := range tests {
		t.Run(tt.version, func(t *testing.T) {
			t.Parallel()
			if got := validVersion(tt.version) == nil; got != tt.valid {
				t.Errorf("validVersion(%q) passes = %v, want %v", tt.version, got, tt.valid)
			}
			if got := snapshotTag.MatchString(tt.version); got != tt.snapshot {
				t.Errorf("snapshot pattern matches %q = %v, want %v", tt.version, got, tt.snapshot)
			}
		})
	}
}
