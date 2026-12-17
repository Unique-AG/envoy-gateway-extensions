package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"time"
)

// rootPackage is the one release-please package: the whole repository.
const rootPackage = "."

// gitRunner runs git with args in the repository and returns its standard output.
type gitRunner func(ctx context.Context, args ...string) (string, error)

// The kinds of a publication: a release of the version the release pull request wrote, or a snapshot.
const (
	kindRelease  = "release"
	kindSnapshot = "snapshot"
)

// planInput is what a publication is decided from.
type planInput struct {
	manifest, config string
	run              int
	at               time.Time
	remote           string
	// kind is what the workflow that runs the plan publishes; a release run fails unless the commit is a release.
	kind string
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

// decide plans what in.kind asks for. A snapshot is always the pre-release of the next version, also on a release
// commit (a dry run), so it never stages under the version the release publishes. A release needs the merge of the
// release pull request: a commit that changed the manifest, whose subject is the title release-please gives that pull
// request, and a version without a tag yet, so a release is built once and from the commit its changelog describes.
func decide(ctx context.Context, git gitRunner, in planInput) (plan, error) {
	released, err := manifestVersion(in.manifest)
	if err != nil {
		return plan{}, err
	}
	switch in.kind {
	case kindRelease:
		return releasePlan(ctx, git, in, released)
	case kindSnapshot:
	default:
		return plan{}, fmt.Errorf("kind %q: want %s or %s", in.kind, kindRelease, kindSnapshot)
	}
	c, err := readConfig(in.config)
	if err != nil {
		return plan{}, err
	}
	if c.Initial == "" {
		return plan{}, fmt.Errorf("%s: no initial-version", in.config)
	}
	head, err := git(ctx, "rev-parse", "HEAD")
	if err != nil {
		return plan{}, fmt.Errorf("read the checked-out commit: %w", err)
	}
	v, err := snapshotVersion(released, c.Initial, in.at, in.run, strings.TrimSpace(head))
	if err != nil {
		return plan{}, err
	}
	return plan{kind: kindSnapshot, version: v}, nil
}

// releasePlan fails with the reason when HEAD is no merge of a release pull request whose version is still untagged.
func releasePlan(ctx context.Context, git gitRunner, in planInput, released string) (plan, error) {
	if released == "" {
		return plan{}, fmt.Errorf("%s names no released version: no release pull request was merged", in.manifest)
	}
	changed, err := git(ctx, "diff", "--name-only", "HEAD^", "HEAD", "--", in.manifest)
	if err != nil {
		return plan{}, fmt.Errorf("compare the manifest with the parent commit: %w", err)
	}
	if strings.TrimSpace(changed) == "" {
		return plan{}, fmt.Errorf("this commit did not change %s, so it is no merge of a release pull request", in.manifest)
	}
	c, err := readConfig(in.config)
	if err != nil {
		return plan{}, err
	}
	pattern := c.TitlePattern
	title := strings.ReplaceAll(pattern, "${version}", released)
	if strings.Contains(title, "${") || title == pattern {
		return plan{}, fmt.Errorf("%s: pull-request-title-pattern %q needs ${version} and no other placeholder",
			in.config, pattern)
	}
	subject, err := git(ctx, "log", "-1", "--format=%s", "HEAD")
	if err != nil {
		return plan{}, fmt.Errorf("read the commit subject: %w", err)
	}
	// The squash merge appends the pull request number to the title.
	merge := regexp.MustCompile(`^` + regexp.QuoteMeta(title) + `( \(#\d+\))?$`)
	if subject = strings.TrimSpace(subject); !merge.MatchString(subject) {
		return plan{}, fmt.Errorf("the commit subject %q is not the release pull request title %q", subject, title)
	}
	tag := "v" + released
	remote, err := git(ctx, "ls-remote", "--tags", in.remote, "refs/tags/"+tag)
	if err != nil {
		return plan{}, fmt.Errorf("look up the tag %s: %w", tag, err)
	}
	if strings.TrimSpace(remote) != "" {
		return plan{}, fmt.Errorf("the tag %s exists already: %s is released", tag, released)
	}
	return plan{kind: kindRelease, version: released, tag: tag}, nil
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

// config holds the settings of release-please-config.json that a plan reads.
type config struct {
	Initial      string `json:"initial-version"`
	TitlePattern string `json:"pull-request-title-pattern"`
}

// readConfig reads the settings of the release-please configuration that a plan uses.
func readConfig(path string) (config, error) {
	var c config
	err := readJSON(path, &c)
	return c, err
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
