package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

const testDigest = "sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

// testCharts writes a service chart and an umbrella chart that depends on it, shaped like the repository's.
func testCharts(t *testing.T) string {
	t.Helper()
	src := t.TempDir()
	writeFile(t, filepath.Join(src, "svc", "Chart.yaml"), `apiVersion: v2
name: svc
version: 0.1.0 # x-release-please-version
appVersion: 0.1.0 # x-release-please-version
`)
	writeFile(t, filepath.Join(src, "svc", "values.yaml"), lines(
		"image:",
		"  repository: ghcr.io/example/svc",
		"  # Defaults to the appVersion.",
		`  tag: ""`,
		`  digest: ""`,
		"replicaCount: 2",
	))
	writeFile(t, filepath.Join(src, "svc", "templates", "deployment.yaml"), "kind: Deployment\n")
	writeFile(t, filepath.Join(src, "umbrella", "Chart.yaml"), lines(
		"apiVersion: v2",
		"name: umbrella",
		"version: 0.1.0",
		"appVersion: 0.1.0",
		"dependencies:",
		"  # The alias keeps the values key in lowerCamelCase.",
		"  - name: svc",
		"    alias: svcAlias",
		"    version: 0.1.0 # x-release-please-version",
		"    repository: file://../svc",
		"  - name: other",
		"    version: 1.2.3",
		"    repository: oci://ghcr.io/example/charts",
	))
	writeFile(t, filepath.Join(src, "umbrella", "values.yaml"), "svcAlias: {}\n")
	writeFile(t, filepath.Join(src, "umbrella", "Chart.lock"), "dependencies: []\n")
	writeFile(t, filepath.Join(src, "umbrella", "charts", "svc-0.1.0.tgz"), "packed")
	writeFile(t, filepath.Join(src, "notes", "README.md"), "not a chart\n")
	return src
}

func TestStamp(t *testing.T) {
	t.Parallel()
	src := testCharts(t)
	out := filepath.Join(t.TempDir(), "stamped")
	charts, err := stamp(stampInput{
		src: src, out: out, version: "0.2.1-dev.20261212.5.g0a1b2c3", imageChart: "svc",
		repository: "ghcr.io/example/staging/svc", digest: testDigest,
	})
	if err != nil {
		t.Fatalf("stamp() = %v", err)
	}
	if strings.Join(charts, ",") != "svc,umbrella" {
		t.Errorf("stamped charts %q, want svc,umbrella", charts)
	}
	var svc struct {
		Version    string `yaml:"version"`
		AppVersion string `yaml:"appVersion"`
	}
	readYAML(t, filepath.Join(out, "svc", "Chart.yaml"), &svc)
	if svc.Version != "0.2.1-dev.20261212.5.g0a1b2c3" || svc.AppVersion != "0.2.1-dev.20261212.5.g0a1b2c3" {
		t.Errorf("service chart version %q, appVersion %q", svc.Version, svc.AppVersion)
	}
	var values struct {
		Image    struct{ Repository, Tag, Digest string } `yaml:"image"`
		Replicas int                                      `yaml:"replicaCount"`
	}
	readYAML(t, filepath.Join(out, "svc", "values.yaml"), &values)
	if values.Image.Repository != "ghcr.io/example/staging/svc" || values.Image.Tag != "0.2.1-dev.20261212.5.g0a1b2c3" ||
		values.Image.Digest != testDigest || values.Replicas != 2 {
		t.Errorf("stamped values %+v", values)
	}
	var umbrella struct {
		Version      string                           `yaml:"version"`
		Dependencies []struct{ Name, Version string } `yaml:"dependencies"`
	}
	readYAML(t, filepath.Join(out, "umbrella", "Chart.yaml"), &umbrella)
	if umbrella.Version != "0.2.1-dev.20261212.5.g0a1b2c3" || umbrella.Dependencies[0].Version != "0.2.1-dev.20261212.5.g0a1b2c3" ||
		umbrella.Dependencies[1].Version != "1.2.3" {
		t.Errorf("stamped umbrella chart %+v", umbrella)
	}
	for _, gone := range []string{"umbrella/Chart.lock", "umbrella/charts", "notes"} {
		if _, err := os.Stat(filepath.Join(out, gone)); !os.IsNotExist(err) {
			t.Errorf("%s is in the stamped copy", gone)
		}
	}
	for path, comment := range map[string]string{
		"svc/values.yaml":     "# Defaults to the appVersion.",
		"umbrella/Chart.yaml": "# The alias keeps the values key in lowerCamelCase.",
		"svc/Chart.yaml":      "# x-release-please-version",
	} {
		data, err := os.ReadFile(filepath.Join(out, path)) //nolint:gosec // G304: a file of the test's temporary directory.
		if err != nil || !strings.Contains(string(data), comment) {
			t.Errorf("%s lost the comment %q: %v\n%s", path, comment, err, data)
		}
	}
	data, err := os.ReadFile(filepath.Join(src, "svc", "Chart.yaml")) //nolint:gosec // G304: a file of the test's temporary directory.
	if err != nil || !strings.Contains(string(data), "version: 0.1.0") {
		t.Errorf("the source chart changed: %v\n%s", err, data)
	}
	if _, err := os.Stat(filepath.Join(out, "svc", "templates", "deployment.yaml")); err != nil {
		t.Errorf("templates not copied: %v", err)
	}
}

func TestStampKeepsTheRepository(t *testing.T) {
	t.Parallel()
	out := filepath.Join(t.TempDir(), "stamped")
	if _, err := stamp(stampInput{src: testCharts(t), out: out, version: "0.2.0", imageChart: "svc", digest: testDigest}); err != nil {
		t.Fatalf("stamp() = %v", err)
	}
	var values struct {
		Image struct{ Repository string } `yaml:"image"`
	}
	readYAML(t, filepath.Join(out, "svc", "values.yaml"), &values)
	if values.Image.Repository != "ghcr.io/example/svc" {
		t.Errorf("repository %q, want the chart's own", values.Image.Repository)
	}
}

func TestStampRejects(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		in      stampInput
		wantErr string
	}{
		{name: "build metadata", in: stampInput{version: "0.2.0+abc", imageChart: "svc", digest: testDigest}, wantErr: "SemVer"},
		{name: "short digest", in: stampInput{version: "0.2.0", imageChart: "svc", digest: "sha256:abc"}, wantErr: "digest"},
		{name: "unknown image chart", in: stampInput{version: "0.2.0", imageChart: "nope", digest: testDigest}, wantErr: "no chart nope"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			tt.in.src, tt.in.out = testCharts(t), filepath.Join(t.TempDir(), "out")
			if _, err := stamp(tt.in); err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("stamp() = %v, want an error containing %q", err, tt.wantErr)
			}
		})
	}
}

func TestStampNeedsTheImageKeys(t *testing.T) {
	t.Parallel()
	src := testCharts(t)
	writeFile(t, filepath.Join(src, "svc", "values.yaml"), "image:\n  repository: ghcr.io/example/svc\n")
	_, err := stamp(stampInput{src: src, out: filepath.Join(t.TempDir(), "out"), version: "0.2.0", imageChart: "svc", digest: testDigest})
	if err == nil || !strings.Contains(err.Error(), "no key image.tag") {
		t.Fatalf("stamp() = %v, want a missing image.tag", err)
	}
}

// lines joins YAML lines; a raw string would indent them with spaces, which the editorconfig of Go files forbids.
func lines(l ...string) string { return strings.Join(l, "\n") + "\n" }

func readYAML(t *testing.T, path string, v any) {
	t.Helper()
	data, err := os.ReadFile(path) //nolint:gosec // G304: a file of the test's temporary directory.
	if err != nil {
		t.Fatal(err)
	}
	if err := yaml.Unmarshal(data, v); err != nil {
		t.Fatalf("%s: %v", path, err)
	}
}
