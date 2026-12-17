// Command images-multiarch fails when an image pinned by digest in a tracked file of the repository is not a
// multi-platform index that holds every required platform, so the sandbox and the checks run natively on Intel and
// Apple silicon machines alike. It asks the registries through docker buildx imagetools (no login needed for public
// images). Usage: go run ./images-multiarch [-platforms 'linux/amd64 linux/arm64'] <repository root>
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"regexp"
	"sort"
	"strings"
	"time"
)

var (
	// name[:tag]@digest on one line: Dockerfile, settings.env, make/*.mk, manifests and Go constants.
	inlineRef = regexp.MustCompile(`[a-z0-9][a-z0-9._-]*(?::[0-9]+)?(?:/[a-z0-9._-]+)*(?::[A-Za-z0-9._-]+)?@sha256:[a-f0-9]{64}`)
	// Helm values: the repository on one line, after an optional registry line, and tag@digest on a following one
	// (comment lines may sit between).
	splitRef = regexp.MustCompile(`(?:registry: (\S+)\n[ \t]*)?repository: (\S+)\n(?:[ \t]*#.*\n)*[ \t]*tag: ([^@\s]+@sha256:[a-f0-9]{64})`)
)

// pin is an image reference pinned by digest and where it was found.
type pin struct {
	ref   string
	where string
}

// findPins returns the digest-pinned image references of one file. A tag@digest that belongs to a repository line
// is reported once, joined with that repository and the registry line above it, if any.
func findPins(name string, data []byte) []pin {
	var pins []pin
	split := splitRef.FindAllSubmatchIndex(data, -1)
	covered := make([][2]int, 0, len(split))
	for _, m := range split {
		ref := string(data[m[4]:m[5]]) + ":" + string(data[m[6]:m[7]])
		if m[2] >= 0 {
			ref = string(data[m[2]:m[3]]) + "/" + ref
		}
		pins = append(pins, pin{ref: ref, where: location(name, data, m[6])})
		covered = append(covered, [2]int{m[6], m[7]})
	}
	for _, m := range inlineRef.FindAllIndex(data, -1) {
		if inside(m[0], covered) {
			continue
		}
		pins = append(pins, pin{ref: string(data[m[0]:m[1]]), where: location(name, data, m[0])})
	}
	return pins
}

func inside(offset int, spans [][2]int) bool {
	for _, s := range spans {
		if offset >= s[0] && offset < s[1] {
			return true
		}
	}
	return false
}

func location(name string, data []byte, offset int) string {
	return fmt.Sprintf("%s:%d", name, bytes.Count(data[:offset], []byte("\n"))+1)
}

// manifest is the part of an image index (or of a single-platform manifest) that the check reads.
type manifest struct {
	MediaType string `json:"mediaType"`
	Manifests []struct {
		Platform *struct {
			OS           string `json:"os"`
			Architecture string `json:"architecture"`
		} `json:"platform"`
	} `json:"manifests"`
}

// checkPlatforms returns an error unless raw is an image index that lists every platform of required (os/arch).
func checkPlatforms(raw []byte, required []string) error {
	var m manifest
	if err := json.Unmarshal(raw, &m); err != nil {
		return fmt.Errorf("parse manifest: %w", err)
	}
	if len(m.Manifests) == 0 {
		return fmt.Errorf("single-platform manifest (%s), pin the multi-platform index digest instead", m.MediaType)
	}
	have := map[string]bool{}
	for _, e := range m.Manifests {
		if e.Platform != nil {
			have[e.Platform.OS+"/"+e.Platform.Architecture] = true
		}
	}
	var missing []string
	for _, p := range required {
		if !have[p] {
			missing = append(missing, p)
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("index lacks %s", strings.Join(missing, ", "))
	}
	return nil
}

func inspect(ctx context.Context, ref string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	var stderr bytes.Buffer
	//nolint:gosec // G204: fixed docker subcommand; ref is one argument taken from a tracked file, no shell runs.
	cmd := exec.CommandContext(ctx, "docker", "buildx", "imagetools", "inspect", "--raw", ref)
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("docker buildx imagetools inspect: %w: %s", err, strings.TrimSpace(stderr.String()))
	}
	return out, nil
}

func trackedFiles(ctx context.Context, root string) ([]string, error) {
	//nolint:gosec // G204: fixed git subcommand; root is one argument given by the caller, no shell runs.
	out, err := exec.CommandContext(ctx, "git", "-C", root, "ls-files", "-z").Output()
	if err != nil {
		return nil, fmt.Errorf("git ls-files: %w", err)
	}
	return strings.Split(strings.TrimSuffix(string(out), "\x00"), "\x00"), nil
}

func run(ctx context.Context, root string, required []string) error {
	files, err := trackedFiles(ctx, root)
	if err != nil {
		return err
	}
	// Reads stay inside the repository, also for a tracked symbolic link.
	repo, err := os.OpenRoot(root)
	if err != nil {
		return fmt.Errorf("open %s: %w", root, err)
	}
	defer repo.Close()
	found := map[string][]string{}
	for _, f := range files {
		data, err := repo.ReadFile(f)
		if errors.Is(err, fs.ErrNotExist) {
			continue // deleted in the working tree, not yet in the index
		}
		if err != nil {
			return fmt.Errorf("read %s: %w", f, err)
		}
		for _, p := range findPins(f, data) {
			found[p.ref] = append(found[p.ref], p.where)
		}
	}
	if len(found) == 0 {
		return errors.New("no digest-pinned image found; the patterns no longer match the repository")
	}
	refs := make([]string, 0, len(found))
	for r := range found {
		refs = append(refs, r)
	}
	sort.Strings(refs)
	failed := 0
	for _, r := range refs {
		raw, err := inspect(ctx, r)
		if err == nil {
			err = checkPlatforms(raw, required)
		}
		if err != nil {
			failed++
			fmt.Printf("FAIL %s (%s): %v\n", r, strings.Join(found[r], ", "), err)
			continue
		}
		fmt.Printf("ok   %s\n", r)
	}
	if failed > 0 {
		return fmt.Errorf("%d of %d pinned images are not multi-platform with %s", failed, len(refs),
			strings.Join(required, " and "))
	}
	fmt.Printf("images-multiarch: all %d pinned images provide %s\n", len(refs), strings.Join(required, " and "))
	return nil
}

func main() {
	platforms := flag.String("platforms", "linux/amd64 linux/arm64", "required platforms (os/arch), space-separated")
	flag.Parse()
	required := strings.Fields(*platforms)
	if flag.NArg() != 1 || len(required) == 0 {
		fmt.Fprintln(os.Stderr, "usage: images-multiarch [-platforms 'linux/amd64 linux/arm64'] <repository root>")
		os.Exit(2)
	}
	if err := run(context.Background(), flag.Arg(0), required); err != nil {
		fmt.Fprintln(os.Stderr, "images-multiarch:", err)
		os.Exit(1)
	}
}
