package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"time"
)

// rootPackage is the one release-please package: the whole repository.
const rootPackage = "."

// gitRunner runs git with args in the repository and returns its standard output.
type gitRunner func(ctx context.Context, args ...string) (string, error)

// planInput is what a publication is decided from.
type planInput struct {
	manifest, config string
	run              int
	at               time.Time
	remote           string
	// snapshot plans a snapshot even for a release commit, as a dry run does: its version is its own, so it never
	// stages under the version a real run of the same commit publishes.
	snapshot bool
}

// plan is the outcome: a release of the version the release pull request wrote, or a snapshot.
type plan struct {
	kind, version, tag string
}

func (p plan) write(w io.Writer) error {
	lines := fmt.Sprintf("kind=%s\nversion=%s\ntag=%s\n", p.kind, p.version, p.tag)
	if _, err := io.WriteString(w, lines); err != nil {
		return fmt.Errorf("write the plan: %w", err)
	}
	return nil
}

// decide makes a release when the commit changed the manifest, which only the merge of a release pull request does,
// and the version has no tag yet; a later commit never releases an untagged version, so a release is always built
// from the commit its changelog describes. Everything else is a snapshot of the next version.
func decide(ctx context.Context, git gitRunner, in planInput) (plan, error) {
	released, err := manifestVersion(in.manifest)
	if err != nil {
		return plan{}, err
	}
	if released != "" && !in.snapshot {
		changed, err := git(ctx, "diff", "--name-only", "HEAD^", "HEAD", "--", in.manifest)
		if err != nil {
			return plan{}, fmt.Errorf("compare the manifest with the parent commit: %w", err)
		}
		tag := "v" + released
		if strings.TrimSpace(changed) != "" {
			remote, err := git(ctx, "ls-remote", "--tags", in.remote, "refs/tags/"+tag)
			if err != nil {
				return plan{}, fmt.Errorf("look up the tag %s: %w", tag, err)
			}
			if strings.TrimSpace(remote) == "" {
				return plan{kind: "release", version: released, tag: tag}, nil
			}
		}
	}
	initial, err := initialVersion(in.config)
	if err != nil {
		return plan{}, err
	}
	head, err := git(ctx, "rev-parse", "HEAD")
	if err != nil {
		return plan{}, fmt.Errorf("read the checked-out commit: %w", err)
	}
	v, err := snapshotVersion(released, initial, in.at, in.run, strings.TrimSpace(head))
	if err != nil {
		return plan{}, err
	}
	return plan{kind: "snapshot", version: v}, nil
}

// manifestVersion returns the released version of the root package, or "" before the first release.
func manifestVersion(path string) (string, error) {
	var manifest map[string]string
	if err := readJSON(path, &manifest); err != nil {
		return "", err
	}
	v := manifest[rootPackage]
	if v == "" {
		return "", nil
	}
	if _, _, _, err := releaseVersion(v); err != nil {
		return "", fmt.Errorf("%s: %w", path, err)
	}
	return v, nil
}

// initialVersion returns the first version release-please gives the root package.
func initialVersion(path string) (string, error) {
	var config struct {
		Initial string `json:"initial-version"`
	}
	if err := readJSON(path, &config); err != nil {
		return "", err
	}
	if config.Initial == "" {
		return "", fmt.Errorf("%s: no initial-version", path)
	}
	return config.Initial, nil
}

func readJSON(path string, v any) error {
	data, err := os.ReadFile(path) //nolint:gosec // G304: the release-please files are named by the caller (make).
	if err != nil {
		return fmt.Errorf("read %s: %w", path, err)
	}
	if err := json.Unmarshal(data, v); err != nil {
		return fmt.Errorf("parse %s: %w", path, err)
	}
	return nil
}

// execGit runs the git CLI in the current directory.
func execGit(ctx context.Context, args ...string) (string, error) {
	var stderr strings.Builder
	//nolint:gosec // G204: fixed git binary; the arguments are single values from flags, no shell runs.
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			return "", fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
		}
		return "", fmt.Errorf("git %s: %w", strings.Join(args, " "), err)
	}
	return string(out), nil
}
