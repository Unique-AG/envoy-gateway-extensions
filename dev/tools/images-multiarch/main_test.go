package main

import (
	"strings"
	"testing"
)

// The digests are built at run time, so the guard does not find them in this file.
var (
	digestA = "sha256:" + strings.Repeat("a", 64)
	digestB = "sha256:" + strings.Repeat("b", 64)
)

func TestFindPins(t *testing.T) {
	t.Parallel()
	data := strings.Join([]string{
		"# syntax=docker/dockerfile:1@" + digestA,
		"FROM --platform=$BUILDPLATFORM golang:1.27@" + digestA + " AS build",
		"KIND_NODE_IMAGE=kindest/node:v1.37.0@" + digestB,
		`const ProbeImage = "busybox:1.37.0@` + digestA + `"`,
		"    image:",
		"      repository: docker.io/kong/kong",
		"      # pinned to the index digest",
		"      tag: 3.9.5@" + digestB,
		"image: localhost:5000/team/app@" + digestA,
		"tag: v1.2.3 # not pinned",
		"  image:",
		"    registry: quay.io",
		"    repository: prometheus/prometheus",
		"    tag: v3.17.0@" + digestA,
	}, "\n")
	want := []pin{
		{ref: "docker.io/kong/kong:3.9.5@" + digestB, where: "f:8"},
		{ref: "quay.io/prometheus/prometheus:v3.17.0@" + digestA, where: "f:14"},
		{ref: "docker/dockerfile:1@" + digestA, where: "f:1"},
		{ref: "golang:1.27@" + digestA, where: "f:2"},
		{ref: "kindest/node:v1.37.0@" + digestB, where: "f:3"},
		{ref: "busybox:1.37.0@" + digestA, where: "f:4"},
		{ref: "localhost:5000/team/app@" + digestA, where: "f:9"},
	}
	got := findPins("f", []byte(data))
	if len(got) != len(want) {
		t.Fatalf("findPins() = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("pin %d = %v, want %v", i, got[i], want[i])
		}
	}
}

func TestCheckPlatforms(t *testing.T) {
	t.Parallel()
	required := []string{"linux/amd64", "linux/arm64"}
	tests := []struct {
		name    string
		raw     string
		wantErr string
	}{
		{
			name: "index with both platforms",
			raw: `{"mediaType":"application/vnd.oci.image.index.v1+json","manifests":[` +
				`{"platform":{"os":"linux","architecture":"amd64"}},` +
				`{"platform":{"os":"linux","architecture":"arm64","variant":"v8"}},` +
				`{"platform":{"os":"unknown","architecture":"unknown"}}]}`,
		},
		{
			name: "index without arm64",
			raw: `{"mediaType":"application/vnd.docker.distribution.manifest.list.v2+json","manifests":[` +
				`{"platform":{"os":"linux","architecture":"amd64"}}]}`,
			wantErr: "index lacks linux/arm64",
		},
		{
			name:    "single-platform manifest",
			raw:     `{"mediaType":"application/vnd.oci.image.manifest.v1+json","config":{},"layers":[]}`,
			wantErr: "single-platform manifest",
		},
		{
			name:    "not JSON",
			raw:     `not json`,
			wantErr: "parse manifest",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			err := checkPlatforms([]byte(tc.raw), required)
			switch {
			case tc.wantErr == "" && err != nil:
				t.Fatalf("checkPlatforms() = %v, want nil", err)
			case tc.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErr)):
				t.Fatalf("checkPlatforms() = %v, want an error containing %q", err, tc.wantErr)
			}
		})
	}
}
