package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha512"
	"encoding/base64"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

func npmTarball(files map[string]string) []byte {
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for name, content := range files {
		_ = tw.WriteHeader(&tar.Header{Name: "package/" + name, Mode: 0o644, Size: int64(len(content)), Typeflag: tar.TypeReg})
		_, _ = tw.Write([]byte(content))
	}
	_ = tw.Close()
	_ = gz.Close()
	return buf.Bytes()
}

// fakeRegistry serves the metadata and tarball of every vendored package at one version.
func fakeRegistry(t *testing.T, version, corrupt string) (*httptest.Server, *int) {
	t.Helper()
	contents := map[string]map[string]string{
		"bootstrap":                     {"scss/a.scss": "a", "dist/js/bootstrap.bundle.js": "js", "LICENSE": "l", "other.txt": "skipped"},
		"@fortawesome/fontawesome-free": {"scss/b.scss": "b", "webfonts/f.woff2": "f", "LICENSE.txt": "l"},
		"mermaid": {
			"dist/mermaid.esm.min.mjs": "m", "dist/chunks/mermaid.esm.min/c.mjs": "c", "dist/other.js": "skipped", "LICENSE": "l",
		},
		"lunr": {"lunr.min.js": "lunr", "LICENSE": "l"},
	}
	requests := 0
	mux := http.NewServeMux()
	var srv *httptest.Server
	for name, files := range contents {
		tarball := npmTarball(files)
		sum := sha512.Sum512(tarball)
		integrity := "sha512-" + base64.StdEncoding.EncodeToString(sum[:])
		if name == corrupt {
			integrity = "sha512-" + base64.StdEncoding.EncodeToString(make([]byte, 64))
		}
		mux.HandleFunc("/"+name+"/"+version, func(w http.ResponseWriter, _ *http.Request) {
			requests++
			fmt.Fprintf(w, `{"dist":{"tarball":"%s/tarballs/%s.tgz","integrity":"%s"}}`, srv.URL, strings.ReplaceAll(name, "/", "_"), integrity)
		})
		mux.HandleFunc("/tarballs/"+strings.ReplaceAll(name, "/", "_")+".tgz", func(w http.ResponseWriter, _ *http.Request) {
			requests++
			_, _ = w.Write(tarball)
		})
	}
	srv = httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv, &requests
}

var testPackages = []string{"bootstrap@1.2.3", "@fortawesome/fontawesome-free@1.2.3", "mermaid@1.2.3", "lunr@1.2.3"}

func TestVendorInstallsTheWantedFilesOnce(t *testing.T) {
	t.Parallel()
	srv, requests := fakeRegistry(t, "1.2.3", "")
	c := vendorClient{http: srv.Client(), registry: srv.URL}
	site := t.TempDir()
	if err := c.vendor(t.Context(), site, testPackages, io.Discard); err != nil {
		t.Fatalf("vendor() = %v", err)
	}
	for name, want := range map[string]string{
		"node_modules/bootstrap/scss/a.scss":                          "a",
		"node_modules/bootstrap/dist/js/bootstrap.bundle.js":          "js",
		"node_modules/@fortawesome/fontawesome-free/webfonts/f.woff2": "f",
		"static/vendor/mermaid/mermaid.esm.min.mjs":                   "m",
		"static/vendor/mermaid/chunks/mermaid.esm.min/c.mjs":          "c",
		"static/vendor/lunr/lunr.min.js":                              "lunr",
	} {
		if got := readFile(t, filepath.Join(site, filepath.FromSlash(name))); got != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}
	for _, skipped := range []string{"node_modules/bootstrap/other.txt", "static/vendor/mermaid/other.js"} {
		if _, err := filepath.Glob(filepath.Join(site, skipped)); err != nil {
			t.Fatal(err)
		}
		if m, _ := filepath.Glob(filepath.Join(site, skipped)); len(m) != 0 {
			t.Errorf("%s was installed", skipped)
		}
	}
	before := *requests
	if err := c.vendor(t.Context(), site, testPackages, io.Discard); err != nil {
		t.Fatalf("second vendor() = %v", err)
	}
	if *requests != before {
		t.Errorf("second vendor() made %d requests, want 0", *requests-before)
	}
}

func TestVendorRefusesWhatDoesNotVerify(t *testing.T) {
	t.Parallel()
	srv, _ := fakeRegistry(t, "1.2.3", "lunr")
	c := vendorClient{http: srv.Client(), registry: srv.URL}
	if err := c.vendor(t.Context(), t.TempDir(), testPackages, io.Discard); err == nil || !strings.Contains(err.Error(), "integrity mismatch") {
		t.Errorf("vendor() with a corrupt tarball = %v, want an integrity mismatch", err)
	}
	for name, pkgs := range map[string][]string{
		"unversioned":  {"bootstrap"},
		"bad version":  {"bootstrap@latest"},
		"missing one":  testPackages[:3],
		"unknown one":  append([]string{"left-pad@1.0.0"}, testPackages...),
		"not in index": {"bootstrap@9.9.9", "@fortawesome/fontawesome-free@1.2.3", "mermaid@1.2.3", "lunr@1.2.3"},
	} {
		if err := c.vendor(t.Context(), t.TempDir(), pkgs, io.Discard); err == nil {
			t.Errorf("%s: vendor() = nil, want an error", name)
		}
	}
}

func TestVendorRefusesATarballOutsideTheRegistryAndAMissingFile(t *testing.T) {
	t.Parallel()
	mux := http.NewServeMux()
	mux.HandleFunc("/bootstrap/1.2.3", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"dist":{"tarball":"https://evil.example/b.tgz","integrity":"sha512-AAAA"}}`))
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	c := vendorClient{http: srv.Client(), registry: srv.URL}
	if err := c.install(t.Context(), t.TempDir(), vendoredPackages[0], "1.2.3", io.Discard); err == nil || !strings.Contains(err.Error(), "not on the registry") {
		t.Errorf("install() = %v, want a refusal of the foreign tarball", err)
	}
	if _, err := unpackPackage(npmTarball(map[string]string{"scss/a.scss": "a"}), vendoredPackages[0], t.TempDir()); err == nil ||
		!strings.Contains(err.Error(), "the package has no") {
		t.Errorf("unpackPackage() = %v, want a missing-file error", err)
	}
	if _, err := unpackPackage([]byte("not gzip"), vendoredPackages[0], t.TempDir()); err == nil {
		t.Error("unpackPackage() of garbage = nil, want an error")
	}
	if err := runVendor(t.Context(), "", nil, io.Discard); err == nil {
		t.Error("runVendor() without a site = nil, want an error")
	}
}
