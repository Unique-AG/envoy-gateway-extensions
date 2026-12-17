package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func TestNewPlatform(t *testing.T) {
	t.Parallel()
	for _, ok := range [][2]string{{"darwin", "amd64"}, {"darwin", "arm64"}, {"linux", "amd64"}, {"linux", "arm64"}} {
		if _, err := newPlatform(ok[0], ok[1]); err != nil {
			t.Errorf("newPlatform(%s, %s) = %v, want nil", ok[0], ok[1], err)
		}
	}
	for _, bad := range [][2]string{{"windows", "amd64"}, {"linux", "386"}, {"freebsd", "arm64"}} {
		if _, err := newPlatform(bad[0], bad[1]); err == nil {
			t.Errorf("newPlatform(%s, %s) = nil, want an error", bad[0], bad[1])
		}
	}
}

func TestAssets(t *testing.T) {
	t.Parallel()
	mac := platform{goos: "darwin", goarch: "arm64"}
	linux := platform{goos: "linux", goarch: "amd64"}
	tests := []struct {
		name string
		got  asset
		want asset
	}{
		{"kind", kindAsset("v0.33.0", linux), asset{
			file: "v0.33.0/kind-linux-amd64", sums: "v0.33.0/kind-linux-amd64.sha256sum",
		}},
		{"tilt linux", tiltAsset("v0.37.8", linux), asset{
			file: "v0.37.8/tilt.0.37.8.linux.x86_64.tar.gz", sums: "v0.37.8/checksums.txt", member: "tilt",
		}},
		{"tilt mac", tiltAsset("v0.37.8", mac), asset{
			file: "v0.37.8/tilt.0.37.8.mac.arm64.tar.gz", sums: "v0.37.8/checksums.txt", member: "tilt",
		}},
		{"helm", helmAsset("v4.3.1", mac), asset{
			file: "helm-v4.3.1-darwin-arm64.tar.gz", sums: "helm-v4.3.1-darwin-arm64.tar.gz.sha256sum",
			member: "darwin-arm64/helm",
		}},
		{"kubectl", kubectlAsset("v1.37.4", mac), asset{
			file: "v1.37.4/bin/darwin/arm64/kubectl", sums: "v1.37.4/bin/darwin/arm64/kubectl.sha256",
		}},
		{"helm-unittest mac", helmUnittestAsset("v1.3.0", mac), asset{
			file: "v1.3.0/helm-unittest-macos-arm64-1.3.0.tgz", sums: "v1.3.0/helm-unittest-checksum.sha",
			member: "untt-macos-arm64",
		}},
		{"helm-unittest linux", helmUnittestAsset("v1.3.0", linux), asset{
			file: "v1.3.0/helm-unittest-linux-amd64-1.3.0.tgz", sums: "v1.3.0/helm-unittest-checksum.sha",
			member: "untt-linux-amd64",
		}},
	}
	for _, tc := range tests {
		if tc.got != tc.want {
			t.Errorf("%s: got %+v, want %+v", tc.name, tc.got, tc.want)
		}
	}
}

func TestChecksumFor(t *testing.T) {
	t.Parallel()
	a, b := strings.Repeat("a", 64), strings.Repeat("b", 64)
	tests := []struct {
		name, sums, file, want, wantErr string
	}{
		{name: "bare digest", sums: a + "\n", file: "kubectl", want: a},
		{name: "sha256sum line", sums: a + "  kind-linux-amd64\n", file: "kind-linux-amd64", want: a},
		{name: "list", sums: a + "  x.tar.gz\n" + b + "  y.tar.gz\n", file: "y.tar.gz", want: b},
		{name: "binary mode marker", sums: b + " *y.tar.gz\n", file: "y.tar.gz", want: b},
		{name: "build directory", sums: a + " *./_dist/x.tgz\n" + b + " *./_dist/y.tgz\n", file: "y.tgz", want: b},
		{name: "missing", sums: a + "  x.tar.gz\n" + b + "  z.tar.gz\n", file: "y.tar.gz", wantErr: "no checksum"},
		{name: "not a sha256", sums: "abc  y.tar.gz\n", file: "y.tar.gz", wantErr: "not a sha256"},
	}
	for _, tc := range tests {
		got, err := checksumFor([]byte(tc.sums), tc.file)
		switch {
		case tc.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErr)):
			t.Errorf("%s: checksumFor() = %q, %v, want an error containing %q", tc.name, got, err, tc.wantErr)
		case tc.wantErr == "" && (err != nil || got != tc.want):
			t.Errorf("%s: checksumFor() = %q, %v, want %q", tc.name, got, err, tc.want)
		}
	}
}

func TestReadPins(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	good := filepath.Join(dir, "good.env")
	writeFile(t, good, "# comment\n\n# renovate: datasource=x\nKIND_VERSION=v0.33.0\n")
	pins, err := readPins(good)
	if err != nil || pins["KIND_VERSION"] != "v0.33.0" || len(pins) != 1 {
		t.Fatalf("readPins() = %v, %v", pins, err)
	}
	bad := filepath.Join(dir, "bad.env")
	writeFile(t, bad, "KIND_VERSION v0.33.0\n")
	if _, err := readPins(bad); err == nil || !strings.Contains(err.Error(), "bad.env:1") {
		t.Fatalf("readPins() = %v, want a line error", err)
	}
}

// release is a fake download server for one raw binary (kind layout) and one .tar.gz (helm layout).
type release struct {
	files    map[string][]byte
	requests atomic.Int32
}

func (r *release) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	r.requests.Add(1)
	data, ok := r.files[req.URL.Path]
	if !ok {
		http.NotFound(w, req)
		return
	}
	_, _ = w.Write(data)
}

func (r *release) publish(version, kindBin, helmBin string) {
	kindFile := "/" + version + "/kind-linux-arm64"
	r.files[kindFile] = []byte(kindBin)
	r.files[kindFile+".sha256sum"] = []byte(sum(kindBin) + "  kind-linux-arm64\n")
	helmFile := "/helm-" + version + "-linux-arm64.tar.gz"
	archive := tarGz(map[string]string{"linux-arm64/README.md": "readme", "linux-arm64/helm": helmBin})
	r.files[helmFile] = archive
	r.files[helmFile+".sha256sum"] = []byte(sum(string(archive)) + "  helm-" + version + "-linux-arm64.tar.gz\n")
}

func testTools(base string) []tool {
	return []tool{
		{name: "kind", pin: "KIND_VERSION", base: base, asset: kindAsset},
		{name: "helm", pin: "HELM_VERSION", base: base, asset: helmAsset},
	}
}

func newInstaller(t *testing.T, client *http.Client) installer {
	t.Helper()
	return installer{
		dir: filepath.Join(t.TempDir(), "bin"), platform: platform{goos: "linux", goarch: "arm64"},
		client: client, out: io.Discard,
	}
}

func TestRunInstallsSkipsAndReplaces(t *testing.T) {
	t.Parallel()
	rel := &release{files: map[string][]byte{}}
	rel.publish("v1.0.0", "kind one", "helm one")
	rel.publish("v1.1.0", "kind two", "helm two")
	srv := httptest.NewServer(rel)
	t.Cleanup(srv.Close)
	in := newInstaller(t, srv.Client())
	pins := filepath.Join(t.TempDir(), "tools.env")

	writeFile(t, pins, "KIND_VERSION=v1.0.0\nHELM_VERSION=v1.0.0\n")
	if err := run(t.Context(), pins, in, testTools(srv.URL)); err != nil {
		t.Fatalf("first run: %v", err)
	}
	assertFile(t, filepath.Join(in.dir, "kind"), "kind one", 0o755)
	assertFile(t, filepath.Join(in.dir, "helm"), "helm one", 0o755)
	assertFile(t, filepath.Join(in.dir, ".kind.version"), "v1.0.0 linux/arm64 sha256:"+sum("kind one")+"\n", 0o644)
	assertFile(t, filepath.Join(in.dir, ".helm.version"), "v1.0.0 linux/arm64 sha256:"+sum("helm one")+"\n", 0o644)

	before := rel.requests.Load()
	if err := run(t.Context(), pins, in, testTools(srv.URL)); err != nil {
		t.Fatalf("second run: %v", err)
	}
	if got := rel.requests.Load() - before; got != 0 {
		t.Fatalf("second run with unchanged pins made %d requests, want 0", got)
	}

	writeFile(t, pins, "KIND_VERSION=v1.1.0\nHELM_VERSION=v1.0.0\n")
	if err := run(t.Context(), pins, in, testTools(srv.URL)); err != nil {
		t.Fatalf("run after a pin change: %v", err)
	}
	assertFile(t, filepath.Join(in.dir, "kind"), "kind two", 0o755)
	assertFile(t, filepath.Join(in.dir, "helm"), "helm one", 0o755)
	assertFile(t, filepath.Join(in.dir, ".kind.version"), "v1.1.0 linux/arm64 sha256:"+sum("kind two")+"\n", 0o644)
	if entries, _ := filepath.Glob(filepath.Join(in.dir, ".*.tmp-*")); len(entries) != 0 {
		t.Fatalf("temporary files left behind: %v", entries)
	}
}

func TestRunReinstallsAMissingBinary(t *testing.T) {
	t.Parallel()
	rel := &release{files: map[string][]byte{}}
	rel.publish("v1.0.0", "kind one", "helm one")
	srv := httptest.NewServer(rel)
	t.Cleanup(srv.Close)
	in := newInstaller(t, srv.Client())
	pins := filepath.Join(t.TempDir(), "tools.env")
	writeFile(t, pins, "KIND_VERSION=v1.0.0\nHELM_VERSION=v1.0.0\n")
	if err := run(t.Context(), pins, in, testTools(srv.URL)); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(in.dir, "kind")); err != nil {
		t.Fatal(err)
	}
	if err := run(t.Context(), pins, in, testTools(srv.URL)); err != nil {
		t.Fatal(err)
	}
	assertFile(t, filepath.Join(in.dir, "kind"), "kind one", 0o755)
}

// A restored cache can hold a stamp that names the pinned version next to a binary that changed since; the stamp's
// sha256 catches it, and only that tool is downloaded again.
func TestRunReplacesACachedBinaryThatDoesNotMatchItsStamp(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		bin   string
		stamp string
	}{
		{name: "tampered binary, valid stamp", bin: "kind tampered"},
		{name: "stamp without sha256", stamp: "v1.0.0 linux/arm64\n"},
		{name: "stamp with another sha256", stamp: "v1.0.0 linux/arm64 sha256:" + sum("kind other") + "\n"},
		{name: "stamp with a malformed sha256", stamp: "v1.0.0 linux/arm64 sha256:abc\n"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			rel := &release{files: map[string][]byte{}}
			rel.publish("v1.0.0", "kind one", "helm one")
			srv := httptest.NewServer(rel)
			t.Cleanup(srv.Close)
			in := newInstaller(t, srv.Client())
			pins := filepath.Join(t.TempDir(), "tools.env")
			writeFile(t, pins, "KIND_VERSION=v1.0.0\nHELM_VERSION=v1.0.0\n")
			if err := run(t.Context(), pins, in, testTools(srv.URL)); err != nil {
				t.Fatalf("first run: %v", err)
			}
			if tc.bin != "" {
				writeFile(t, filepath.Join(in.dir, "kind"), tc.bin)
			}
			if tc.stamp != "" {
				writeFile(t, filepath.Join(in.dir, ".kind.version"), tc.stamp)
			}

			before := rel.requests.Load()
			if err := run(t.Context(), pins, in, testTools(srv.URL)); err != nil {
				t.Fatalf("second run: %v", err)
			}
			// The checksum file and the binary of kind; helm still matches its stamp.
			if got := rel.requests.Load() - before; got != 2 {
				t.Errorf("second run made %d requests, want 2 (kind only)", got)
			}
			assertFile(t, filepath.Join(in.dir, "kind"), "kind one", 0o755)
			assertFile(t, filepath.Join(in.dir, ".kind.version"), "v1.0.0 linux/arm64 sha256:"+sum("kind one")+"\n", 0o644)
		})
	}
}

func TestRunFailsOnChecksumMismatch(t *testing.T) {
	t.Parallel()
	rel := &release{files: map[string][]byte{}}
	rel.publish("v1.0.0", "kind one", "helm one")
	// A tampered binary: the published checksum no longer matches the download.
	rel.files["/v1.0.0/kind-linux-arm64"] = []byte("kind tampered")
	srv := httptest.NewServer(rel)
	t.Cleanup(srv.Close)
	in := newInstaller(t, srv.Client())
	pins := filepath.Join(t.TempDir(), "tools.env")
	writeFile(t, pins, "KIND_VERSION=v1.0.0\nHELM_VERSION=v1.0.0\n")

	err := run(t.Context(), pins, in, testTools(srv.URL))
	if err == nil || !strings.Contains(err.Error(), "checksum mismatch") {
		t.Fatalf("run() = %v, want a checksum mismatch", err)
	}
	for _, name := range []string{"kind", ".kind.version"} {
		if _, err := os.Stat(filepath.Join(in.dir, name)); !os.IsNotExist(err) {
			t.Errorf("%s exists after a failed verification (stat: %v)", name, err)
		}
	}
}

func TestRunRejectsBadPins(t *testing.T) {
	t.Parallel()
	in := newInstaller(t, http.DefaultClient)
	dir := t.TempDir()
	tests := []struct{ name, pins, wantErr string }{
		{"missing pin", "KIND_VERSION=v1.0.0\n", "no HELM_VERSION"},
		{"path in version", "KIND_VERSION=../v1.0.0\nHELM_VERSION=v1.0.0\n", "not a vMAJOR.MINOR.PATCH"},
	}
	for _, tc := range tests {
		pins := filepath.Join(dir, strings.ReplaceAll(tc.name, " ", "-")+".env")
		writeFile(t, pins, tc.pins)
		err := run(t.Context(), pins, in, testTools("http://127.0.0.1:0"))
		if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
			t.Errorf("%s: run() = %v, want an error containing %q", tc.name, err, tc.wantErr)
		}
	}
}

func TestFetchRetriesServerErrors(t *testing.T) {
	t.Parallel()
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path != "/x" {
			http.NotFound(w, req)
			return
		}
		if calls.Add(1) < 3 {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		_, _ = w.Write([]byte("ok"))
	}))
	t.Cleanup(srv.Close)
	in := newInstaller(t, srv.Client())
	data, err := in.fetch(t.Context(), srv.URL+"/x")
	if err != nil || string(data) != "ok" || calls.Load() != 3 {
		t.Fatalf("fetch() = %q, %v after %d calls, want ok after 3", data, err, calls.Load())
	}
	if _, err := in.fetch(t.Context(), srv.URL+"/missing"); err == nil {
		t.Fatal("fetch() of a 404 = nil, want an error")
	}
}

func TestExtractMissingMember(t *testing.T) {
	t.Parallel()
	if _, err := extract(tarGz(map[string]string{"other": "x"}), "helm"); err == nil {
		t.Fatal("extract() = nil, want an error for a missing member")
	}
	if _, err := extract([]byte("not gzip"), "helm"); err == nil {
		t.Fatal("extract() = nil, want an error for a broken archive")
	}
}

func sum(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

func tarGz(files map[string]string) []byte {
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for name, content := range files {
		_ = tw.WriteHeader(&tar.Header{Name: name, Mode: 0o755, Size: int64(len(content)), Typeflag: tar.TypeReg})
		_, _ = tw.Write([]byte(content))
	}
	_ = tw.Close()
	_ = gz.Close()
	return buf.Bytes()
}

func writeFile(t *testing.T, name, content string) {
	t.Helper()
	if err := os.WriteFile(name, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func assertFile(t *testing.T, name, content string, mode os.FileMode) {
	t.Helper()
	info, err := os.Stat(name)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != mode {
		t.Errorf("%s: mode %v, want %v", name, info.Mode().Perm(), mode)
	}
	data, err := os.ReadFile(name) //nolint:gosec // G304: a file of the test's temporary directory.
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != content {
		t.Errorf("%s = %q, want %q", name, data, content)
	}
}
