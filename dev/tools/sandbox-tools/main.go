// Command sandbox-tools installs the sandbox CLIs at the versions pinned in a KEY=VALUE file
// (dev/sandbox/config/tools.env) into one directory (.tools/bin), each download checked against the sha256 its project
// publishes.
// A stamp next to every binary records its version, platform and sha256: a re-run with unchanged pins re-hashes the
// binary and is otherwise a no-op; a changed pin or a binary that no longer matches its stamp is downloaded again.
// Usage: go run ./sandbox-tools -pins <tools.env> -dir <bin directory>
package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"
)

// maxDownload bounds every download and every extracted binary; the largest (kubectl, Tilt) are near 100 MiB.
const maxDownload = 512 << 20

var (
	versionPattern = regexp.MustCompile(`^v\d+\.\d+\.\d+$`)
	sha256Pattern  = regexp.MustCompile(`^[a-f0-9]{64}$`)
)

// platform is a supported GOOS/GOARCH pair.
type platform struct {
	goos, goarch string
}

func newPlatform(goos, goarch string) (platform, error) {
	if (goos != "darwin" && goos != "linux") || (goarch != "amd64" && goarch != "arm64") {
		return platform{}, fmt.Errorf("unsupported platform %s/%s: macOS and Linux on amd64 or arm64 only", goos, goarch)
	}
	return platform{goos: goos, goarch: goarch}, nil
}

// asset is one release download: its path below the tool's base URL, the path of the published checksum file and,
// for a .tar.gz, the archive member that holds the binary (empty for a plain binary).
type asset struct {
	file, sums, member string
}

// tool is a CLI binary, the key of its version in the pins file and where its project publishes it.
type tool struct {
	name  string
	pin   string
	base  string
	asset func(version string, p platform) asset
}

func defaultTools() []tool {
	return []tool{
		{name: "kind", pin: "KIND_VERSION", base: "https://github.com/kubernetes-sigs/kind/releases/download", asset: kindAsset},
		{name: "tilt", pin: "TILT_VERSION", base: "https://github.com/tilt-dev/tilt/releases/download", asset: tiltAsset},
		{name: "helm", pin: "HELM_VERSION", base: "https://get.helm.sh", asset: helmAsset},
		{name: "kubectl", pin: "KUBECTL_VERSION", base: "https://dl.k8s.io/release", asset: kubectlAsset},
		{
			name: "helm-unittest", pin: "HELM_UNITTEST_VERSION",
			base: "https://github.com/helm-unittest/helm-unittest/releases/download", asset: helmUnittestAsset,
		},
	}
}

func kindAsset(version string, p platform) asset {
	file := fmt.Sprintf("%s/kind-%s-%s", version, p.goos, p.goarch)
	return asset{file: file, sums: file + ".sha256sum"}
}

// Tilt names macOS "mac" and amd64 "x86_64"; one checksums.txt lists every archive of a release.
func tiltAsset(version string, p platform) asset {
	goos := map[string]string{"darwin": "mac", "linux": "linux"}[p.goos]
	goarch := map[string]string{"amd64": "x86_64", "arm64": "arm64"}[p.goarch]
	file := fmt.Sprintf("%s/tilt.%s.%s.%s.tar.gz", version, strings.TrimPrefix(version, "v"), goos, goarch)
	return asset{file: file, sums: version + "/checksums.txt", member: "tilt"}
}

func helmAsset(version string, p platform) asset {
	file := fmt.Sprintf("helm-%s-%s-%s.tar.gz", version, p.goos, p.goarch)
	return asset{file: file, sums: file + ".sha256sum", member: p.goos + "-" + p.goarch + "/helm"}
}

func kubectlAsset(version string, p platform) asset {
	file := fmt.Sprintf("%s/bin/%s/%s/kubectl", version, p.goos, p.goarch)
	return asset{file: file, sums: file + ".sha256"}
}

// helm-unittest names macOS "macos" and ships the plugin's binary, which runs on its own without Helm.
func helmUnittestAsset(version string, p platform) asset {
	goos := map[string]string{"darwin": "macos", "linux": "linux"}[p.goos]
	file := fmt.Sprintf("%s/helm-unittest-%s-%s-%s.tgz", version, goos, p.goarch, strings.TrimPrefix(version, "v"))
	return asset{file: file, sums: version + "/helm-unittest-checksum.sha", member: "untt-" + goos + "-" + p.goarch}
}

// readPins returns the KEY=VALUE lines of a pins file; blank lines and # comments are skipped.
func readPins(name string) (map[string]string, error) {
	data, err := os.ReadFile(name) //nolint:gosec // G304: the pins file is named by the caller (make/tools.mk).
	if err != nil {
		return nil, fmt.Errorf("read pins: %w", err)
	}
	pins := map[string]string{}
	for i, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			return nil, fmt.Errorf("%s:%d: not KEY=VALUE: %q", name, i+1, line)
		}
		pins[key] = value
	}
	return pins, nil
}

// checksumFor returns the sha256 that a published checksum file gives for the file name: a "<sha256>  <name>" line
// (sha256sum format, as kind, Tilt and Helm publish it; helm-unittest prefixes the name with its build directory) or
// the bare digest alone (kubectl).
func checksumFor(sums []byte, name string) (string, error) {
	lines := strings.Split(strings.TrimSpace(string(sums)), "\n")
	for _, line := range lines {
		f := strings.Fields(line)
		if (len(f) == 1 && len(lines) == 1) || (len(f) == 2 && path.Base(strings.TrimPrefix(f[1], "*")) == name) {
			if !sha256Pattern.MatchString(f[0]) {
				return "", fmt.Errorf("checksum of %s is not a sha256: %q", name, f[0])
			}
			return f[0], nil
		}
	}
	return "", fmt.Errorf("no checksum for %s in the published checksum file", name)
}

// extract returns the content of one regular file of a .tar.gz archive.
func extract(archive []byte, member string) ([]byte, error) {
	gz, err := gzip.NewReader(bytes.NewReader(archive))
	if err != nil {
		return nil, fmt.Errorf("open archive: %w", err)
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return nil, fmt.Errorf("archive has no %s", member)
		}
		if err != nil {
			return nil, fmt.Errorf("read archive: %w", err)
		}
		if hdr.Typeflag != tar.TypeReg || strings.TrimPrefix(hdr.Name, "./") != member {
			continue
		}
		data, err := io.ReadAll(io.LimitReader(tr, maxDownload+1))
		if err != nil {
			return nil, fmt.Errorf("read %s from archive: %w", member, err)
		}
		if len(data) > maxDownload {
			return nil, fmt.Errorf("%s in archive exceeds %d bytes", member, maxDownload)
		}
		return data, nil
	}
}

// writeAtomic writes a file through a temporary file in the same directory and a rename, so an interrupted run never
// leaves a partial binary or stamp behind.
func writeAtomic(name string, data []byte, mode os.FileMode) error {
	tmp, err := os.CreateTemp(filepath.Dir(name), "."+filepath.Base(name)+".tmp-*")
	if err != nil {
		return fmt.Errorf("create temporary file: %w", err)
	}
	defer os.Remove(tmp.Name()) // a no-op after the rename
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return fmt.Errorf("write %s: %w", tmp.Name(), err)
	}
	if err := tmp.Chmod(mode); err != nil {
		tmp.Close()
		return fmt.Errorf("chmod %s: %w", tmp.Name(), err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close %s: %w", tmp.Name(), err)
	}
	if err := os.Rename(tmp.Name(), name); err != nil {
		return fmt.Errorf("rename to %s: %w", name, err)
	}
	return nil
}

// installer puts verified binaries for one platform into dir.
type installer struct {
	dir       string
	platform  platform
	client    *http.Client
	retryWait time.Duration
	out       io.Writer
}

// fetch downloads a URL; transport errors and 5xx answers are retried twice.
func (in installer) fetch(ctx context.Context, url string) ([]byte, error) {
	var lastErr error
	for attempt := range 3 {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return nil, fmt.Errorf("download %s: %w", url, ctx.Err())
			case <-time.After(in.retryWait):
			}
		}
		data, retry, err := in.fetchOnce(ctx, url)
		if err == nil {
			return data, nil
		}
		lastErr = err
		if !retry {
			break
		}
	}
	return nil, lastErr
}

func (in installer) fetchOnce(ctx context.Context, url string) (data []byte, retry bool, err error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, http.NoBody)
	if err != nil {
		return nil, false, fmt.Errorf("download %s: %w", url, err)
	}
	resp, err := in.client.Do(req)
	if err != nil {
		return nil, true, fmt.Errorf("download %s: %w", url, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, resp.StatusCode >= 500, fmt.Errorf("download %s: %s", url, resp.Status)
	}
	data, err = io.ReadAll(io.LimitReader(resp.Body, maxDownload+1))
	if err != nil {
		return nil, true, fmt.Errorf("download %s: %w", url, err)
	}
	if len(data) > maxDownload {
		return nil, false, fmt.Errorf("download %s: exceeds %d bytes", url, maxDownload)
	}
	return data, false, nil
}

// install puts one tool at the given version into dir, or does nothing when its stamp names that version and the
// binary still has the sha256 the stamp recorded (a restored cache can carry a stamp next to a changed binary).
func (in installer) install(ctx context.Context, t tool, version string) error {
	bin := filepath.Join(in.dir, t.name)
	stamp := filepath.Join(in.dir, "."+t.name+".version")
	want := version + " " + in.platform.goos + "/" + in.platform.goarch
	current, err := upToDate(bin, stamp, want)
	if err != nil {
		return fmt.Errorf("%s %s: %w", t.name, version, err)
	}
	if current {
		fmt.Fprintf(in.out, "%-13s %s up to date (sha256 verified)\n", t.name, version)
		return nil
	}
	a := t.asset(version, in.platform)
	sums, err := in.fetch(ctx, t.base+"/"+a.sums)
	if err != nil {
		return err
	}
	sum, err := checksumFor(sums, path.Base(a.file))
	if err != nil {
		return fmt.Errorf("%s %s: %w", t.name, version, err)
	}
	data, err := in.fetch(ctx, t.base+"/"+a.file)
	if err != nil {
		return err
	}
	if got := sha256.Sum256(data); hex.EncodeToString(got[:]) != sum {
		return fmt.Errorf("%s %s: checksum mismatch for %s: published %s, downloaded %s",
			t.name, version, path.Base(a.file), sum, hex.EncodeToString(got[:]))
	}
	if a.member != "" {
		if data, err = extract(data, a.member); err != nil {
			return fmt.Errorf("%s %s: %w", t.name, version, err)
		}
	}
	// The binary first: a run interrupted before the stamp is written downloads it again.
	if err := writeAtomic(bin, data, 0o755); err != nil {
		return err
	}
	binSum := sha256.Sum256(data)
	if err := writeAtomic(stamp, []byte(want+" sha256:"+hex.EncodeToString(binSum[:])+"\n"), 0o644); err != nil {
		return err
	}
	fmt.Fprintf(in.out, "%-13s %s installed (sha256 verified)\n", t.name, version)
	return nil
}

// upToDate reports whether the stamp is "<want> sha256:<hex>" and the binary hashes to that sha256. A missing, older
// or different stamp, or a missing binary, means a fresh download; a file that exists but cannot be read is an error.
func upToDate(bin, stamp, want string) (bool, error) {
	got, err := os.ReadFile(stamp) //nolint:gosec // G304: path inside the bin directory.
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("read %s: %w", stamp, err)
	}
	prefix, sum, ok := strings.Cut(strings.TrimSuffix(string(got), "\n"), " sha256:")
	if !ok || prefix != want || !sha256Pattern.MatchString(sum) {
		return false, nil
	}
	f, err := os.Open(bin) //nolint:gosec // G304: path inside the bin directory.
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("open %s: %w", bin, err)
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return false, fmt.Errorf("hash %s: %w", bin, err)
	}
	return hex.EncodeToString(h.Sum(nil)) == sum, nil
}

func run(ctx context.Context, pinsFile string, in installer, tools []tool) error {
	pins, err := readPins(pinsFile)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(in.dir, 0o750); err != nil {
		return fmt.Errorf("create %s: %w", in.dir, err)
	}
	// Every pin is checked before the first download, so a bad pins file changes nothing.
	for _, t := range tools {
		version, ok := pins[t.pin]
		if !ok {
			return fmt.Errorf("%s: no %s", pinsFile, t.pin)
		}
		if !versionPattern.MatchString(version) {
			return fmt.Errorf("%s: %s=%q is not a vMAJOR.MINOR.PATCH version", pinsFile, t.pin, version)
		}
	}
	for _, t := range tools {
		if err := in.install(ctx, t, pins[t.pin]); err != nil {
			return err
		}
	}
	return nil
}

func main() {
	pins := flag.String("pins", "", "KEY=VALUE file with KIND_VERSION, TILT_VERSION, HELM_VERSION, KUBECTL_VERSION and HELM_UNITTEST_VERSION")
	dir := flag.String("dir", "", "directory that receives the binaries")
	flag.Parse()
	if *pins == "" || *dir == "" || flag.NArg() != 0 {
		fmt.Fprintln(os.Stderr, "usage: sandbox-tools -pins <tools.env> -dir <bin directory>")
		os.Exit(2)
	}
	p, err := newPlatform(runtime.GOOS, runtime.GOARCH)
	if err == nil {
		in := installer{
			dir: *dir, platform: p, client: &http.Client{Timeout: 5 * time.Minute},
			retryWait: 3 * time.Second, out: os.Stdout,
		}
		err = run(context.Background(), *pins, in, defaultTools())
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "sandbox-tools:", err)
		os.Exit(1)
	}
}
