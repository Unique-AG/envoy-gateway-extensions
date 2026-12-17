package main

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestReleaseNamesKeepsOnlyReleasesHighestFirst(t *testing.T) {
	t.Parallel()
	got := releaseNames([]string{
		"v0.0.9", "v0.0.10", "v1.0.0", "v0.0.10", "v0.1.0", "v0.0.2-dev.1", "v0.0.2-rc.1", "v1.0", "v01.0.0", "vfoo", "0.3.0", "v1.0.0+build",
	})
	want := []string{"1.0.0", "0.1.0", "0.0.10", "0.0.9"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("releaseNames() = %v, want %v", got, want)
	}
	if got := releaseNames(nil); len(got) != 0 {
		t.Errorf("releaseNames(nil) = %v, want none", got)
	}
}

// gitRepo creates a repository with the main branch and returns a helper that runs git in it, with no user or
// system configuration so the test depends on nothing of the machine.
func gitRepo(t *testing.T) (root string, run func(args ...string) string) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	root = t.TempDir()
	run = func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", root}, args...)...) //nolint:gosec // G204: test helper with fixed git arguments.
		cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null",
			"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	run("init", "-b", "main")
	return root, run
}

// releaseHistory is a main branch with releases, snapshot tags and a tag that main does not contain.
func releaseHistory(t *testing.T) (root, head string) {
	t.Helper()
	root, run := gitRepo(t)
	run("commit", "--allow-empty", "-m", "one")
	run("tag", "v0.0.1")
	run("tag", "v0.0.9")
	run("switch", "-c", "other")
	run("commit", "--allow-empty", "-m", "other")
	run("tag", "v0.0.20")
	run("switch", "main")
	run("commit", "--allow-empty", "-m", "two")
	run("tag", "v0.0.10")
	run("tag", "v0.0.11-dev.1")
	run("tag", "vnext")
	run("commit", "--allow-empty", "-m", "three")
	return root, run("rev-parse", "HEAD")
}

// fakeBuilder writes the home page of a version the way a build does and records the configuration it was given.
func fakeBuilder(out string, configs map[string]string) buildFunc {
	return func(_ context.Context, v siteVersion, config string) error {
		data, err := os.ReadFile(config) //nolint:gosec // G304: the configuration file the code under test wrote.
		if err != nil {
			return err
		}
		configs[v.Name] = string(data)
		if err := os.MkdirAll(filepath.Join(out, v.Name), 0o750); err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(out, v.Name, "index.html"), []byte(v.Name+" "+v.Commit), 0o600)
	}
}

func TestAssembleBuildsNextAndTheMergedReleases(t *testing.T) {
	t.Parallel()
	root, head := releaseHistory(t)
	out := filepath.Join(t.TempDir(), "site")
	o := assembleOptions{Root: root, Out: out, SiteRoot: "/site", Ref: "main"}
	configs := map[string]string{}
	if err := assemble(t.Context(), o, t.TempDir(), fakeBuilder(out, configs), &strings.Builder{}); err != nil {
		t.Fatalf("assemble() = %v", err)
	}
	if len(configs) != 4 {
		t.Fatalf("built %d versions, want next, 0.0.10, 0.0.9 and 0.0.1: no snapshot, no other branch, no stray tag", len(configs))
	}
	if next := readFile(t, filepath.Join(out, "next", "index.html")); next != "next "+head {
		t.Errorf("next = %q; want it built at the head of main %s", next, head)
	}
	if page := readFile(t, filepath.Join(out, "index.html")); !strings.Contains(page, `content="0; url=./0.0.10/"`) {
		t.Errorf("root page = %q; want a relative redirect to the highest release", page)
	}
	for _, want := range []string{
		`{version: "next", name: "next", url: "/site/next/", pagelinks: false}`,
		`{version: "0.0.10", name: "0.0.10", url: "/site/0.0.10/", pagelinks: false}`,
		`{version: "0.0.9", name: "0.0.9", url: "/site/0.0.9/", pagelinks: false}`,
		`{version: "0.0.1", name: "0.0.1", url: "/site/0.0.1/", pagelinks: false}`,
	} {
		if !strings.Contains(configs["0.0.9"], want) {
			t.Errorf("configuration of 0.0.9 lacks %s:\n%s", want, configs["0.0.9"])
		}
	}
	for _, unwanted := range []string{"dev.1", "0.0.20", "0.0.11", "vnext"} {
		if strings.Contains(configs["next"], unwanted) {
			t.Errorf("%s is in the version list:\n%s", unwanted, configs["next"])
		}
	}
	if c := configs["0.0.10"]; strings.Contains(c, "archived_version") || !strings.Contains(c, `github_branch: "v0.0.10"`) {
		t.Errorf("the latest release is archived or does not edit its tag:\n%s", c)
	}
	if c := configs["0.0.1"]; !strings.Contains(c, "archived_version: true") || !strings.Contains(c, `url_latest_version: "/site/0.0.10/"`) {
		t.Errorf("an older release does not point at the latest:\n%s", c)
	}
	if c := configs["next"]; strings.Contains(c, "archived_version") || strings.Contains(c, "github_branch") {
		t.Errorf("next is archived or has another edit branch than main:\n%s", c)
	}
}

func TestAssembleWithoutReleasesLeadsToNext(t *testing.T) {
	t.Parallel()
	root, run := gitRepo(t)
	run("commit", "--allow-empty", "-m", "one")
	run("tag", "v0.0.2-dev.1")
	out := filepath.Join(t.TempDir(), "site")
	configs := map[string]string{}
	o := assembleOptions{Root: root, Out: out, SiteRoot: "/", Ref: "main"}
	if err := assemble(t.Context(), o, t.TempDir(), fakeBuilder(out, configs), &strings.Builder{}); err != nil {
		t.Fatalf("assemble() = %v", err)
	}
	if len(configs) != 1 {
		t.Errorf("built %d versions, want only next", len(configs))
	}
	if page := readFile(t, filepath.Join(out, "index.html")); !strings.Contains(page, `url=./next/"`) {
		t.Errorf("root page = %q; want a redirect to next", page)
	}
}

func TestAssembleFailsWhenAVersionFails(t *testing.T) {
	t.Parallel()
	root, _ := releaseHistory(t)
	out := filepath.Join(t.TempDir(), "site")
	o := assembleOptions{Root: root, Out: out, SiteRoot: "/", Ref: "main"}
	build := func(ctx context.Context, v siteVersion, config string) error {
		if v.Name == "0.0.9" {
			return errors.New("hugo failed")
		}
		return fakeBuilder(out, map[string]string{})(ctx, v, config)
	}
	err := assemble(t.Context(), o, t.TempDir(), build, &strings.Builder{})
	if err == nil || !strings.Contains(err.Error(), "build 0.0.9: hugo failed") {
		t.Errorf("assemble() = %v, want the failed version named", err)
	}
	if _, err := os.Stat(filepath.Join(out, "index.html")); err == nil {
		t.Error("a root page was written although a version failed")
	}
}

func TestAssembleFailsWhenABuildLeavesNoHomePage(t *testing.T) {
	t.Parallel()
	root, _ := releaseHistory(t)
	o := assembleOptions{Root: root, Out: filepath.Join(t.TempDir(), "site"), SiteRoot: "/", Ref: "main"}
	err := assemble(t.Context(), o, t.TempDir(), func(context.Context, siteVersion, string) error { return nil }, &strings.Builder{})
	if err == nil || !strings.Contains(err.Error(), "left no home page") {
		t.Errorf("assemble() = %v, want a missing home page", err)
	}
}

func TestAssembleNeedsTheMainRefAndAnOutFolder(t *testing.T) {
	t.Parallel()
	root, _ := releaseHistory(t)
	o := assembleOptions{Root: root, Out: t.TempDir(), SiteRoot: "/", Ref: "origin/main"}
	if err := assemble(t.Context(), o, t.TempDir(), nil, &strings.Builder{}); err == nil {
		t.Error("assemble() without the main ref = nil, want an error")
	}
	if err := runAssemble(t.Context(), assembleOptions{}, &strings.Builder{}, &strings.Builder{}); err == nil {
		t.Error("runAssemble() without -out = nil, want an error")
	}
}

func TestRedirectPageIsRelative(t *testing.T) {
	t.Parallel()
	page := string(redirectPage("1.2.3"))
	if !strings.Contains(page, `<meta http-equiv="refresh" content="0; url=./1.2.3/">`) || !strings.Contains(page, `<a href="./1.2.3/">`) {
		t.Errorf("redirectPage() = %s", page)
	}
}
