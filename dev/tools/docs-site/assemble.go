package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// nextVersion is the name of the version that is built from the main branch.
const nextVersion = "next"

// releaseTag is a release tag: vX.Y.Z and nothing else, so the -dev snapshot versions never match.
var releaseTag = regexp.MustCompile(`^v(0|[1-9]\d*)\.(0|[1-9]\d*)\.(0|[1-9]\d*)$`)

type assembleOptions struct {
	Root     string // the repository, with its tags and the main ref
	Out      string // the folder that receives the site, emptied first
	SiteRoot string // path the site is served under, with one folder per version below it
	Ref      string // the main branch ref: next is built from it, and only tags merged into it are released
	Make     string // the make binary
}

func assembleFlags(fs *flag.FlagSet) *assembleOptions {
	o := &assembleOptions{}
	fs.StringVar(&o.Root, "root", ".", "the repository root")
	fs.StringVar(&o.Out, "out", "", "the folder that receives the assembled site")
	fs.StringVar(&o.SiteRoot, "site-root", "/", "path the site is served under")
	fs.StringVar(&o.Ref, "ref", "origin/main", "the main branch ref")
	fs.StringVar(&o.Make, "make", "make", "the make binary")
	return o
}

// siteVersion is one version of the site.
type siteVersion struct {
	Name     string // the folder and the label: "next" or "X.Y.Z"
	Ref      string // what is built: the main ref or the tag
	Commit   string // the commit that links to unpublished files point at
	Released bool
}

// buildFunc builds one version into out/<name> and gives it the Hugo configuration file at config.
type buildFunc func(ctx context.Context, v siteVersion, config string) error

func runAssemble(ctx context.Context, o assembleOptions, out, errOut io.Writer) error {
	if o.Out == "" {
		return errors.New("-out is required")
	}
	var err error
	if o.Root, err = filepath.Abs(o.Root); err != nil {
		return fmt.Errorf("resolve -root: %w", err)
	}
	if o.Out, err = filepath.Abs(o.Out); err != nil {
		return fmt.Errorf("resolve -out: %w", err)
	}
	work, err := os.MkdirTemp("", "docs-pages-")
	if err != nil {
		return fmt.Errorf("create a work folder: %w", err)
	}
	defer os.RemoveAll(work)
	return assemble(ctx, o, work, makeBuilder(o, work, out, errOut), out)
}

// assemble builds next and every release into o.Out and writes the page at the root that leads to the latest. A
// version that fails to build fails the run, so the previously deployed site stays as it is.
func assemble(ctx context.Context, o assembleOptions, work string, build buildFunc, out io.Writer) error {
	versions, err := listVersions(ctx, o)
	if err != nil {
		return err
	}
	if err := os.RemoveAll(o.Out); err != nil {
		return fmt.Errorf("empty %s: %w", o.Out, err)
	}
	if err := os.MkdirAll(o.Out, 0o750); err != nil {
		return fmt.Errorf("create %s: %w", o.Out, err)
	}
	siteRoot := normalizeBase(o.SiteRoot)
	for _, v := range versions {
		config := filepath.Join(work, "hugo-"+v.Name+".yaml")
		if err := os.WriteFile(config, versionConfig(v, versions, siteRoot), 0o600); err != nil {
			return fmt.Errorf("write the configuration of %s: %w", v.Name, err)
		}
		fmt.Fprintf(out, "docs-site: building %s from %s\n", v.Name, v.Ref)
		if err := build(ctx, v, config); err != nil {
			return fmt.Errorf("build %s: %w", v.Name, err)
		}
		if _, err := os.Stat(filepath.Join(o.Out, v.Name, "index.html")); err != nil {
			return fmt.Errorf("the build of %s left no home page: %w", v.Name, err)
		}
	}
	target := nextVersion
	if len(versions) > 1 {
		target = versions[1].Name
	}
	if err := os.WriteFile(filepath.Join(o.Out, "index.html"), redirectPage(target), 0o600); err != nil {
		return fmt.Errorf("write the redirect page: %w", err)
	}
	fmt.Fprintf(out, "assembled %d versions into %s, the root leads to %s\n", len(versions), o.Out, target)
	return nil
}

// listVersions is next followed by the releases, the highest first.
func listVersions(ctx context.Context, o assembleOptions) ([]siteVersion, error) {
	commit, err := git(ctx, o.Root, "rev-parse", "--verify", o.Ref+"^{commit}")
	if err != nil {
		return nil, fmt.Errorf("resolve %s: %w", o.Ref, err)
	}
	versions := []siteVersion{{Name: nextVersion, Ref: o.Ref, Commit: commit}}
	// Only tags that are part of main count: a tag of another branch is not a release of this one.
	tags, err := git(ctx, o.Root, "tag", "--merged", o.Ref, "--list", "v*")
	if err != nil {
		return nil, fmt.Errorf("list the tags merged into %s: %w", o.Ref, err)
	}
	for _, name := range releaseNames(strings.Fields(tags)) {
		tag := "refs/tags/v" + name
		commit, err := git(ctx, o.Root, "rev-parse", "--verify", tag+"^{commit}")
		if err != nil {
			return nil, fmt.Errorf("resolve %s: %w", tag, err)
		}
		versions = append(versions, siteVersion{Name: name, Ref: tag, Commit: commit, Released: true})
	}
	return versions, nil
}

func git(ctx context.Context, dir string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", dir}, args...)...) //nolint:gosec // G204: fixed git subcommands, the folder is the -root flag.
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return strings.TrimSpace(string(out)), nil
}

// releaseNames turns the release tags among tags into their versions, the highest first.
func releaseNames(tags []string) []string {
	var names []string
	for _, t := range tags {
		if releaseTag.MatchString(t) && !slices.Contains(names, t[1:]) {
			names = append(names, t[1:])
		}
	}
	slices.SortFunc(names, func(a, b string) int { return compareSemver(b, a) })
	return names
}

// compareSemver orders two X.Y.Z versions numerically.
func compareSemver(a, b string) int {
	as, bs := strings.Split(a, "."), strings.Split(b, ".")
	for i := range as {
		x, _ := strconv.Atoi(as[i])
		y, _ := strconv.Atoi(bs[i])
		if x != y {
			return x - y
		}
	}
	return 0
}

// versionConfig is the Hugo configuration that makes one build a version of the whole site: the version menu lists
// all of them, and the edit links point at the tag, so an archived page never edits a later one.
func versionConfig(v siteVersion, all []siteVersion, siteRoot string) []byte {
	q := func(s string) string { b, _ := json.Marshal(s); return string(b) } // a JSON string is a YAML string
	var b bytes.Buffer
	b.WriteString("params:\n")
	fmt.Fprintf(&b, "  version: %s\n  version_menu: %s\n", q(v.Name), q(v.Name))
	if v.Released {
		fmt.Fprintf(&b, "  github_branch: %s\n", q("v"+v.Name))
		if latest := all[1]; latest.Name != v.Name {
			fmt.Fprintf(&b, "  archived_version: true\n  url_latest_version: %s\n", q(siteRoot+latest.Name+"/"))
		}
	}
	b.WriteString("  versions:\n")
	for _, o := range all {
		fmt.Fprintf(&b, "    - {version: %s, name: %s, url: %s, pagelinks: false}\n", q(o.Name), q(o.Name), q(siteRoot+o.Name+"/"))
	}
	return b.Bytes()
}

// redirectPage sends a reader of the root to a version, with a path relative to itself so it needs no host or base.
func redirectPage(version string) []byte {
	return fmt.Appendf(nil, `<!DOCTYPE html>
<html lang="en">
<head>
<meta charset="utf-8">
<title>Envoy Gateway Extensions</title>
<meta http-equiv="refresh" content="0; url=./%[1]s/">
</head>
<body>
<p>The documentation is at <a href="./%[1]s/">%[1]s</a>.</p>
</body>
</html>
`, version)
}

// makeBuilder builds a version in a checkout of its own ref, with that checkout's make/docs.mk, so a released
// version is rebuilt exactly as it was released.
func makeBuilder(o assembleOptions, work string, out, errOut io.Writer) buildFunc {
	return func(ctx context.Context, v siteVersion, config string) (err error) {
		dir := filepath.Join(work, "src-"+v.Name)
		if _, err := git(ctx, o.Root, "worktree", "add", "--detach", dir, v.Ref); err != nil {
			return err
		}
		defer func() {
			if _, rmErr := git(context.WithoutCancel(ctx), o.Root, "worktree", "remove", "--force", dir); rmErr != nil && err == nil {
				err = rmErr
			}
		}()
		cmd := exec.CommandContext(ctx, o.Make, "-C", dir, "docs/check", //nolint:gosec // G204: the make binary is the -make flag.
			"DOCS_BASE="+normalizeBase(o.SiteRoot)+v.Name+"/",
			"DOCS_SITE_ROOT="+normalizeBase(o.SiteRoot),
			"DOCS_PUBLIC="+filepath.Join(o.Out, v.Name),
			"DOCS_COMMIT="+v.Commit,
			"DOCS_EXTRA_CONFIG="+config)
		cmd.Stdout, cmd.Stderr = out, errOut
		if err := cmd.Run(); err != nil {
			return fmt.Errorf("make docs/check: %w", err)
		}
		return nil
	}
}
