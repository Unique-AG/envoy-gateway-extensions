package main

import (
	"strings"
	"testing"
	"time"
)

func TestSnapshotVersion(t *testing.T) {
	t.Parallel()
	day := time.Date(2026, 12, 12, 23, 30, 0, 0, time.FixedZone("east", 2*3600))
	tests := []struct {
		name     string
		released string
		initial  string
		run      int
		want     string
		wantErr  string
	}{
		{name: "before the first release", initial: "0.1.0", run: 7, want: "0.1.0-dev.20261212.7"},
		{name: "after a release", released: "0.3.9", initial: "0.1.0", run: 17, want: "0.3.10-dev.20261212.17"},
		{name: "after general availability", released: "1.0.0", initial: "0.1.0", run: 1, want: "1.0.1-dev.20261212.1"},
		{name: "released pre-release", released: "1.0.0-rc.1", initial: "0.1.0", wantErr: "released version"},
		{name: "broken initial version", initial: "0.1", wantErr: "initial version"},
		{name: "negative run", initial: "0.1.0", run: -1, wantErr: "negative"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, err := snapshotVersion(tt.released, tt.initial, day, tt.run)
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

func TestVersionShapes(t *testing.T) {
	t.Parallel()
	tests := []struct {
		version  string
		valid    bool
		snapshot bool
	}{
		{version: "0.1.0", valid: true},
		{version: "10.20.30", valid: true},
		{version: "0.2.0-dev.20261212.17", valid: true, snapshot: true},
		{version: "0.2.0-rc.1", valid: true},
		{version: "v0.1.0"},
		{version: "0.1"},
		{version: "01.1.0"},
		{version: "0.1.0+abc"},
		{version: "0.1.0-dev.01"},
		{version: "0.2.0-dev.2026121.17", valid: true},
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
