package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"compress/zlib"
	"encoding/binary"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// odc builds an old-format cpio archive of regular files, with the trailer.
func odc(files map[string]string) []byte {
	var b bytes.Buffer
	entry := func(name string, mode int, content string) {
		fmt.Fprintf(&b, "070707%06o%06o%06o%06o%06o%06o%06o%011o%06o%011o%s\x00%s",
			0, 0, mode, 0, 0, 1, 0, 0, len(name)+1, len(content), name, content)
	}
	entry(".", 0o040755, "")
	for name, content := range files {
		entry(name, 0o100755, content)
	}
	entry("TRAILER!!!", 0, "")
	return b.Bytes()
}

// pkg builds a xar archive with a Payload that is a gzip-compressed cpio archive, as a macOS installer package does.
func pkg(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var payload bytes.Buffer
	gz := gzip.NewWriter(&payload)
	_, _ = gz.Write(odc(files))
	_ = gz.Close()
	toc := fmt.Sprintf(`<xar><toc>`+
		`<file><name>PackageInfo</name><data><offset>0</offset><length>4</length><encoding style="application/x-gzip"/></data></file>`+
		`<file><name>Payload</name><data><offset>4</offset><length>%d</length><encoding style="application/octet-stream"/></data></file>`+
		`</toc></xar>`, payload.Len())
	var zt bytes.Buffer
	zw := zlib.NewWriter(&zt)
	_, _ = zw.Write([]byte(toc))
	_ = zw.Close()
	header := make([]byte, 28)
	copy(header, "xar!")
	binary.BigEndian.PutUint16(header[4:], 28)
	binary.BigEndian.PutUint16(header[6:], 1)
	binary.BigEndian.PutUint64(header[8:], uint64(zt.Len())) //nolint:gosec // G115: a length is not negative.
	var out bytes.Buffer
	out.Write(header)
	out.Write(zt.Bytes())
	out.WriteString("info")
	out.Write(payload.Bytes())
	return out.Bytes()
}

func TestPkgBinary(t *testing.T) {
	t.Parallel()
	good := pkg(t, map[string]string{"./hugo": "hugo binary", "./._hugo": "metadata"})
	got, err := pkgBinary(good, "hugo")
	if err != nil || string(got) != "hugo binary" {
		t.Fatalf("pkgBinary() = %q, %v, want the binary", got, err)
	}
	truncated := good[:len(good)-40]
	tests := []struct {
		name string
		data []byte
		want string
	}{
		{"missing file", pkg(t, map[string]string{"./other": "x"}), "no file hugo"},
		{"not a xar", []byte("not a package at all, but long enough to hold a header"), "not a xar"},
		{"short", []byte("xar!"), "not a xar"},
		{"header beyond the file", append([]byte("xar!\x00\x1c\x00\x01\x00\x00\x00\x00\x00\x00\xff\xff"), make([]byte, 20)...), "inconsistent"},
		{"payload cut off", truncated, "outside the archive"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if _, err := pkgBinary(tc.data, "hugo"); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("pkgBinary() error = %v, want it to contain %q", err, tc.want)
			}
		})
	}
}

func TestXarFileRejectsACompressedEntry(t *testing.T) {
	t.Parallel()
	data := pkg(t, map[string]string{"./hugo": "x"})
	if _, err := xarFile(data, "PackageInfo"); err == nil || !strings.Contains(err.Error(), "only a stored entry") {
		t.Fatalf("xarFile() error = %v, want a refusal of the compressed entry", err)
	}
	if _, err := xarFile(data, "Bom"); err == nil || !strings.Contains(err.Error(), "no Bom") {
		t.Fatalf("xarFile() error = %v, want a missing-entry error", err)
	}
}

func TestCPIOMemberRejectsBrokenArchives(t *testing.T) {
	t.Parallel()
	good := odc(map[string]string{"./hugo": "x"})
	tests := []struct {
		name string
		data []byte
		want string
	}{
		{"wrong magic", append([]byte("070701"), good[6:]...), "not an odc"},
		{"bad number", append(append(append([]byte{}, good[:18]...), []byte("zzzzzz")...), good[24:]...), "cpio header field"},
		{"entry beyond the end", good[:161], "outside the archive"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if _, err := cpioMember(tc.data, "hugo"); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("cpioMember() error = %v, want it to contain %q", err, tc.want)
			}
		})
	}
}

func TestDigestFromAPI(t *testing.T) {
	t.Parallel()
	body := []byte(`{"assets":[{"name":"a.tar.gz","digest":"sha256:` + sum("a") + `"},` +
		`{"name":"b.tar.gz","digest":"md5:abc"},{"name":"c.tar.gz"}]}`)
	if got, err := digestFromAPI(body, "a.tar.gz"); err != nil || got != sum("a") {
		t.Fatalf("digestFromAPI(a) = %q, %v", got, err)
	}
	for _, name := range []string{"b.tar.gz", "c.tar.gz", "d.tar.gz"} {
		if _, err := digestFromAPI(body, name); err == nil {
			t.Errorf("digestFromAPI(%s) = nil, want an error", name)
		}
	}
	if _, err := digestFromAPI([]byte("<html>"), "a"); err == nil {
		t.Error("digestFromAPI(html) = nil, want an error")
	}
}

func TestExtractTreeRefusesLinksAndEscapes(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	_ = tw.WriteHeader(&tar.Header{Name: "dart-sass/link", Typeflag: tar.TypeSymlink, Linkname: "/etc/passwd"})
	_ = tw.Close()
	_ = gz.Close()
	if err := extractTree(buf.Bytes(), "dart-sass", filepath.Join(t.TempDir(), "dart-sass")); err == nil ||
		!strings.Contains(err.Error(), "neither a file nor a folder") {
		t.Fatalf("extractTree() error = %v, want a refusal of the link", err)
	}

	buf.Reset()
	gz = gzip.NewWriter(&buf)
	tw = tar.NewWriter(gz)
	_ = tw.WriteHeader(&tar.Header{Name: "dart-sass/../../escape", Typeflag: tar.TypeReg, Size: 1})
	_, _ = tw.Write([]byte("x"))
	_ = tw.Close()
	_ = gz.Close()
	parent := t.TempDir()
	if err := extractTree(buf.Bytes(), "dart-sass", filepath.Join(parent, "dart-sass")); err != nil {
		t.Fatalf("extractTree() = %v, want the escaping member skipped", err)
	}
	if _, err := os.Stat(filepath.Join(parent, "..", "escape")); err == nil {
		t.Fatal("a member escaped the target folder")
	}
}

func TestHugoAndSassAssets(t *testing.T) {
	t.Parallel()
	mac := platform{goos: "darwin", goarch: "arm64"}
	linux := platform{goos: "linux", goarch: "amd64"}
	tests := []struct {
		name string
		got  asset
		want asset
	}{
		{"hugo mac", hugoAsset("v0.166.0", mac), asset{
			file: "v0.166.0/hugo_extended_0.166.0_darwin-universal.pkg", sums: "v0.166.0/hugo_0.166.0_checksums.txt", pkg: true,
		}},
		{"hugo linux", hugoAsset("v0.166.0", platform{goos: "linux", goarch: "arm64"}), asset{
			file: "v0.166.0/hugo_extended_0.166.0_linux-arm64.tar.gz", sums: "v0.166.0/hugo_0.166.0_checksums.txt", member: "hugo",
		}},
		{"sass mac", sassAsset("1.109.0", mac), asset{
			file: "1.109.0/dart-sass-1.109.0-macos-arm64.tar.gz", sumsAPI: true, tree: "dart-sass",
			sums: "https://api.github.com/repos/sass/dart-sass/releases/tags/1.109.0",
		}},
		{"sass linux", sassAsset("1.109.0", linux), asset{
			file: "1.109.0/dart-sass-1.109.0-linux-x64.tar.gz", sumsAPI: true, tree: "dart-sass",
			sums: "https://api.github.com/repos/sass/dart-sass/releases/tags/1.109.0",
		}},
	}
	for _, tc := range tests {
		if tc.got != tc.want {
			t.Errorf("%s: got %+v, want %+v", tc.name, tc.got, tc.want)
		}
	}
}

// toolRelease serves a Hugo-like .pkg and a Dart-Sass-like tree with their checksums.
func toolRelease(t *testing.T) *release {
	t.Helper()
	rel := &release{files: map[string][]byte{}}
	hugoPkg := pkg(t, map[string]string{"./hugo": "hugo binary"})
	rel.files["/v1.0.0/hugo_extended_1.0.0_darwin-universal.pkg"] = hugoPkg
	rel.files["/v1.0.0/hugo_1.0.0_checksums.txt"] = []byte(
		sum(string(hugoPkg)) + "  hugo_extended_1.0.0_darwin-universal.pkg\n")
	sassTar := tarGz(map[string]string{"dart-sass/sass": "launcher", "dart-sass/src/dart": "runtime"})
	rel.files["/1.0.0/dart-sass-1.0.0-macos-arm64.tar.gz"] = sassTar
	rel.files["/api/1.0.0"] = []byte(`{"assets":[{"name":"dart-sass-1.0.0-macos-arm64.tar.gz","digest":"sha256:` +
		sum(string(sassTar)) + `"}]}`)
	return rel
}

func TestRunInstallsAPackageAndATree(t *testing.T) {
	t.Parallel()
	rel := toolRelease(t)
	srv := httptest.NewServer(rel)
	t.Cleanup(srv.Close)
	sassFor := func(version string, p platform) asset {
		a := sassAsset(version, p)
		a.sums = srv.URL + "/api/" + version
		return a
	}
	tools := []tool{
		{name: "hugo", pin: "HUGO_VERSION", base: srv.URL, asset: hugoAsset},
		{name: "sass", pin: "DART_SASS_VERSION", base: srv.URL, bare: true, asset: sassFor},
	}
	in := newInstaller(t, srv.Client())
	in.platform = platform{goos: "darwin", goarch: "arm64"}
	pins := filepath.Join(t.TempDir(), "tools.env")
	writeFile(t, pins, "HUGO_VERSION=v1.0.0\nDART_SASS_VERSION=1.0.0\n")
	if err := run(t.Context(), pins, in, tools); err != nil {
		t.Fatalf("run: %v", err)
	}
	assertFile(t, filepath.Join(in.dir, "hugo"), "hugo binary", 0o755)
	assertFile(t, filepath.Join(in.dir, "dart-sass", "src", "dart"), "runtime", 0o755)
	assertFile(t, filepath.Join(in.dir, "sass"), "launcher", 0o755)
	if target, err := os.Readlink(filepath.Join(in.dir, "sass")); err != nil || target != filepath.Join("dart-sass", "sass") {
		t.Fatalf("sass link = %q, %v", target, err)
	}
	before := rel.requests.Load()
	if err := run(t.Context(), pins, in, tools); err != nil {
		t.Fatalf("second run: %v", err)
	}
	if got := rel.requests.Load() - before; got != 0 {
		t.Fatalf("second run made %d requests, want 0", got)
	}
	// A broken link (a cache restored without the tree) means a new download.
	if err := os.RemoveAll(filepath.Join(in.dir, "dart-sass")); err != nil {
		t.Fatal(err)
	}
	if err := run(t.Context(), pins, in, tools); err != nil {
		t.Fatalf("run after losing the tree: %v", err)
	}
	assertFile(t, filepath.Join(in.dir, "sass"), "launcher", 0o755)
}

func TestRunValidatesBareAndPrefixedPins(t *testing.T) {
	t.Parallel()
	in := newInstaller(t, nil)
	pins := filepath.Join(t.TempDir(), "tools.env")
	tools := []tool{
		{name: "hugo", pin: "HUGO_VERSION", asset: hugoAsset},
		{name: "sass", pin: "DART_SASS_VERSION", bare: true, asset: sassAsset},
	}
	for _, content := range []string{
		"HUGO_VERSION=0.166.0\nDART_SASS_VERSION=1.109.0\n",
		"HUGO_VERSION=v0.166.0\nDART_SASS_VERSION=v1.109.0\n",
	} {
		writeFile(t, pins, content)
		if err := run(t.Context(), pins, in, tools); err == nil || !strings.Contains(err.Error(), "version") {
			t.Errorf("run(%q) error = %v, want a version error", content, err)
		}
	}
}
