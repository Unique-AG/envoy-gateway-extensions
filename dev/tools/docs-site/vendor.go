package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha512"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"
)

// maxPackage bounds a downloaded package; the largest (Mermaid) is a few megabytes.
const maxPackage = 64 << 20

// npmRegistry is the only host packages are fetched from; a tarball link of the metadata must stay on it.
const npmRegistry = "https://registry.npmjs.org"

// vendored says which files of an npm package the site needs and where they go in the Hugo project: Docsy mounts
// Bootstrap and Font Awesome from node_modules, and the site serves Mermaid and lunr itself from static/vendor, so no
// page requests a third-party host. Everything else in a package is left out.
type vendored struct {
	name    string
	dest    string   // folder of the Hugo project
	strip   string   // prefix removed from the package paths
	include []string // package paths: a folder (trailing slash) or a file
}

var vendoredPackages = []vendored{
	{name: "bootstrap", dest: "node_modules/bootstrap", include: []string{"scss/", "dist/js/bootstrap.bundle.js", "LICENSE"}},
	{
		name: "@fortawesome/fontawesome-free", dest: "node_modules/@fortawesome/fontawesome-free",
		include: []string{"scss/", "webfonts/", "LICENSE.txt"},
	},
	{
		name: "mermaid", dest: "static/vendor/mermaid", strip: "dist/",
		include: []string{"dist/mermaid.esm.min.mjs", "dist/chunks/mermaid.esm.min/", "LICENSE"},
	},
	{name: "lunr", dest: "static/vendor/lunr", include: []string{"lunr.min.js", "LICENSE"}},
}

// vendorClient fetches from the npm registry; a field so a test can point it at a fake registry.
type vendorClient struct {
	http     *http.Client
	registry string
}

func runVendor(ctx context.Context, site string, pkgs []string, out io.Writer) error {
	if site == "" {
		return errors.New("-site is required")
	}
	c := vendorClient{http: &http.Client{Timeout: 2 * time.Minute}, registry: npmRegistry}
	return c.vendor(ctx, site, pkgs, out)
}

// vendor installs each package@version into the Hugo project, checking the tarball against the integrity the
// registry records for that version. A package whose stamp already names the version is not fetched again.
func (c vendorClient) vendor(ctx context.Context, site string, pkgs []string, out io.Writer) error {
	want := map[string]string{}
	for _, p := range pkgs {
		at := strings.LastIndex(p, "@")
		if at <= 0 || !barePatternVersion(p[at+1:]) {
			return fmt.Errorf("package %q is not name@MAJOR.MINOR.PATCH", p)
		}
		want[p[:at]] = p[at+1:]
	}
	for _, v := range vendoredPackages {
		if _, ok := want[v.name]; !ok {
			return fmt.Errorf("no version given for %s", v.name)
		}
	}
	if len(want) != len(vendoredPackages) {
		return errors.New("a package was given that the site does not vendor")
	}
	for _, v := range vendoredPackages {
		if err := c.install(ctx, site, v, want[v.name], out); err != nil {
			return fmt.Errorf("%s@%s: %w", v.name, want[v.name], err)
		}
	}
	return nil
}

func barePatternVersion(v string) bool {
	parts := strings.Split(v, ".")
	if len(parts) != 3 {
		return false
	}
	for _, p := range parts {
		if p == "" || strings.Trim(p, "0123456789") != "" {
			return false
		}
	}
	return true
}

func (c vendorClient) install(ctx context.Context, site string, v vendored, version string, out io.Writer) error {
	dest := filepath.Join(site, filepath.FromSlash(v.dest))
	stamp := filepath.Join(dest, ".vendored")
	if got, err := os.ReadFile(stamp); err == nil && strings.HasPrefix(string(got), version+" ") { //nolint:gosec // G304: inside the site folder.
		fmt.Fprintf(out, "%-32s %s up to date\n", v.name, version)
		return nil
	}
	var meta struct {
		Dist struct {
			Tarball   string `json:"tarball"`
			Integrity string `json:"integrity"`
		} `json:"dist"`
	}
	body, err := c.get(ctx, c.registry+"/"+v.name+"/"+version)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(body, &meta); err != nil {
		return fmt.Errorf("read the registry metadata: %w", err)
	}
	if !strings.HasPrefix(meta.Dist.Tarball, c.registry+"/") {
		return fmt.Errorf("tarball %q is not on the registry", meta.Dist.Tarball)
	}
	want, ok := strings.CutPrefix(meta.Dist.Integrity, "sha512-")
	if !ok {
		return fmt.Errorf("the registry gives no sha512 integrity (%q)", meta.Dist.Integrity)
	}
	tarball, err := c.get(ctx, meta.Dist.Tarball)
	if err != nil {
		return err
	}
	if got := sha512.Sum512(tarball); base64.StdEncoding.EncodeToString(got[:]) != want {
		return fmt.Errorf("integrity mismatch: the registry records sha512-%s for the tarball", want)
	}
	if err := os.RemoveAll(dest); err != nil { //nolint:gosec // G703: the site folder is named by the make recipe.
		return fmt.Errorf("remove %s: %w", dest, err)
	}
	n, err := unpackPackage(tarball, v, dest)
	if err != nil {
		return err
	}
	if err := os.WriteFile(stamp, []byte(version+" sha512-"+want+"\n"), 0o600); err != nil { //nolint:gosec // G703: as above.
		return fmt.Errorf("write %s: %w", stamp, err)
	}
	fmt.Fprintf(out, "%-32s %s installed, %d files (integrity verified)\n", v.name, version, n)
	return nil
}

func (c vendorClient) get(ctx context.Context, u string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, http.NoBody)
	if err != nil {
		return nil, fmt.Errorf("download %s: %w", u, err)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("download %s: %w", u, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("download %s: %s", u, resp.Status)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxPackage+1))
	if err != nil {
		return nil, fmt.Errorf("download %s: %w", u, err)
	}
	if len(data) > maxPackage {
		return nil, fmt.Errorf("download %s: exceeds %d bytes", u, maxPackage)
	}
	return data, nil
}

// unpackPackage writes the wanted files of an npm tarball (every path below "package/") into dest and returns how
// many it wrote. A wanted path that is missing is an error: the package layout changed.
func unpackPackage(tarball []byte, v vendored, dest string) (int, error) {
	gz, err := gzip.NewReader(bytes.NewReader(tarball))
	if err != nil {
		return 0, fmt.Errorf("open tarball: %w", err)
	}
	defer gz.Close()
	if err := os.MkdirAll(dest, 0o750); err != nil { //nolint:gosec // G703: as above.
		return 0, fmt.Errorf("create %s: %w", dest, err)
	}
	root, err := os.OpenRoot(dest)
	if err != nil {
		return 0, fmt.Errorf("open %s: %w", dest, err)
	}
	defer root.Close()
	found := map[string]bool{}
	count := 0
	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return 0, fmt.Errorf("read tarball: %w", err)
		}
		rel, ok := strings.CutPrefix(path.Clean(hdr.Name), "package/")
		if !ok || hdr.Typeflag != tar.TypeReg {
			continue
		}
		for _, inc := range v.include {
			if rel != inc && (!strings.HasSuffix(inc, "/") || !strings.HasPrefix(rel, inc)) {
				continue
			}
			found[inc] = true
			name := strings.TrimPrefix(rel, v.strip)
			if err := writeTreeFile(root, name, tr); err != nil {
				return 0, fmt.Errorf("write %s: %w", name, err)
			}
			count++
			break
		}
	}
	for _, inc := range v.include {
		if !found[inc] {
			return 0, fmt.Errorf("the package has no %s", inc)
		}
	}
	return count, nil
}

func writeTreeFile(root *os.Root, name string, r io.Reader) error {
	if dir := path.Dir(name); dir != "." {
		if err := root.MkdirAll(dir, 0o750); err != nil {
			return fmt.Errorf("create folder: %w", err)
		}
	}
	f, err := root.OpenFile(name, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return fmt.Errorf("create file: %w", err)
	}
	n, err := io.Copy(f, io.LimitReader(r, maxPackage+1))
	if err == nil && n > maxPackage {
		err = fmt.Errorf("exceeds %d bytes", maxPackage)
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return fmt.Errorf("write: %w", err)
	}
	return nil
}
