package main

import (
	"bytes"
	"context"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == "server" {
		stop := make(chan os.Signal, 1)
		signal.Notify(stop, os.Interrupt)
		<-stop
		return
	}
	os.Exit(m.Run())
}

// syncBuffer is a bytes.Buffer that a test can read while the code under test still writes to it.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	for range 200 {
		if cond() {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("timed out waiting for a condition")
}

func TestGithubURL(t *testing.T) {
	t.Parallel()
	for remote, want := range map[string]string{
		"git@github.com:o/r.git":             "https://github.com/o/r",
		"https://github.com/o/r":             "https://github.com/o/r",
		"https://github.com/o/r.git":         "https://github.com/o/r",
		"ssh://git@github.com/o/r.git":       "https://github.com/o/r",
		"git@gitlab.example:o/r.git":         "",
		"https://github.com/o/r/extra/paths": "",
	} {
		got, err := githubURL(remote)
		if (err == nil) != (want != "") || got != want {
			t.Errorf("githubURL(%q) = %q, %v, want %q", remote, got, err, want)
		}
	}
}

func TestRunDispatchesAndRejects(t *testing.T) {
	t.Parallel()
	var out, errOut bytes.Buffer
	for name, args := range map[string][]string{
		"no command":      nil,
		"unknown command": {"deploy"},
		"stage no site":   {"stage"},
		"vendor no site":  {"vendor"},
		"check no site":   {"check"},
		"serve no site":   {"serve"},
		"bad flag":        {"stage", "-nope"},
	} {
		if err := run(t.Context(), args, &out, &errOut); err == nil {
			t.Errorf("%s: run() = nil, want an error", name)
		}
	}
}

func TestRunStageAndCheckEndToEnd(t *testing.T) {
	t.Parallel()
	root := writeRepo(t, baseRepo())
	site := filepath.Join(t.TempDir(), "site")
	var out bytes.Buffer
	args := []string{
		"stage", "-root", root, "-site", site, "-base", "/b", "-repo-url", "https://github.com/o/r", "-commit", "c1",
		"-theme", "example.com/theme@v1.0.0",
	}
	if err := run(t.Context(), args, &out, &out); err != nil {
		t.Fatalf("run(stage) = %v", err)
	}
	if !strings.Contains(out.String(), "staged 6 pages and 1 images") {
		t.Errorf("output = %q", out.String())
	}
	if err := run(t.Context(), []string{"check", "-public", t.TempDir()}, &out, &out); err != nil {
		t.Errorf("run(check) of an empty site = %v", err)
	}
}

func TestStageOptionsDefaultsFromTheEnvironment(t *testing.T) {
	t.Setenv("GITHUB_SHA", "deadbeef")
	t.Setenv("GITHUB_REPOSITORY", "owner/name")
	o := stageOptions{}
	if err := o.fillDefaults(t.Context()); err != nil || o.Commit != "deadbeef" || o.RepoURL != "https://github.com/owner/name" {
		t.Errorf("fillDefaults() = %v, %+v", err, o)
	}
	t.Setenv("GITHUB_SHA", "")
	t.Setenv("GITHUB_REPOSITORY", "")
	o = stageOptions{Root: t.TempDir()}
	if err := o.fillDefaults(t.Context()); err == nil || o.Commit != "main" {
		t.Errorf("fillDefaults() outside a repository = %v, commit %q, want an error and main", err, o.Commit)
	}
	o = stageOptions{RepoURL: "https://github.com/o/r", Commit: "x"}
	if err := o.fillDefaults(t.Context()); err != nil {
		t.Errorf("fillDefaults() with both given = %v", err)
	}
}

func TestFingerprintChangesWithTheSources(t *testing.T) {
	t.Parallel()
	root := writeRepo(t, map[string]string{"a.md": "# A\n", "node_modules/x/y.md": "ignored", "main.go": "ignored"})
	first := fingerprint(root)
	if fingerprint(root) != first {
		t.Fatal("fingerprint changed without an edit")
	}
	if err := os.WriteFile(filepath.Join(root, "node_modules", "x", "y.md"), []byte("changed, but not watched"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "main.go"), []byte("package main // not a source of the site"), 0o600); err != nil {
		t.Fatal(err)
	}
	if fingerprint(root) != first {
		t.Error("fingerprint changed for a file that is not a source")
	}
	if err := os.WriteFile(filepath.Join(root, "a.md"), []byte("# A, edited\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if fingerprint(root) == first {
		t.Error("fingerprint did not change after an edit of a page")
	}
}

func TestServeRestagesOnAChangeAndStopsWithItsContext(t *testing.T) {
	t.Parallel()
	root := writeRepo(t, baseRepo())
	site := filepath.Join(t.TempDir(), "site")
	// The test binary stands in for hugo: TestMain keeps it up until it is interrupted.
	hugo, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	var out syncBuffer
	done := make(chan error, 1)
	go func() {
		done <- runServe(ctx, opts(root, site), hugo, nil, &out, &out)
	}()
	waitFor(t, func() bool { _, err := os.Stat(filepath.Join(site, "content", "_index.md")); return err == nil })
	time.Sleep(1100 * time.Millisecond) // the file times of the sources must differ from the first look
	if err := os.WriteFile(filepath.Join(root, "guides", "setup.md"), []byte("# Setup\n\nChanged.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool {
		return strings.Contains(readFile(t, filepath.Join(site, "content", "use", "guides", "setup.md")), "Changed.")
	})
	if err := os.WriteFile(filepath.Join(root, "guides", "setup.md"), []byte("no heading\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return strings.Contains(out.String(), "serving the previous site") })
	cancel()
	if err := <-done; err != nil {
		t.Errorf("runServe() = %v, want a clean stop", err)
	}
}
