package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const testManifest = `version: 1
sections:
- {path: guides, title: Guides, order: 2}
pages:
- {path: README.md, audience: contributors, kind: concept, order: 1, summary: Start here}
- {path: docs/README.md, audience: contributors, kind: reference, order: 3, summary: Index}
- {path: docs/Page One.md, audience: contributors, kind: how-to, order: 1, summary: One, watches: [src]}
- {path: guides/setup.md, audience: operators, kind: how-to, order: 1, summary: Set up, title: Set up a service, linkTitle: Setup}
`

// writeRepo writes files below a new temporary repository root and returns it.
func writeRepo(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	for name, content := range files {
		full := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(full), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func baseRepo() map[string]string {
	return map[string]string{
		"docs/site.yaml": testManifest,
		"README.md": "# Home\n\n[![Badge](https://img.example/b.svg)](https://example.com)\n\n" +
			"See [the index](docs/README.md), [page one](docs/Page%20One.md#details) and [setup](guides/setup.md).\n" +
			"A [script](src/tool.go), the [src folder](src), the [docs folder](docs/) and ![diagram](docs/img/flow.svg).\n",
		"docs/README.md":      "# Documentation\n\nBack to [home](../README.md#home).\n",
		"docs/Page One.md":    "# Page one\n\n## Details\n\nSee [details](#details) and `[not a link](missing.md)`.\n",
		"docs/img/flow.svg":   "<svg/>",
		"guides/setup.md":     "# Setup\n\nText.\n",
		"src/tool.go":         "package tool\n",
		"docs/hugo/hugo.yaml": "title: Test\n",
	}
}

func opts(root, site string) stageOptions {
	return stageOptions{
		Root: root, Site: site, BasePath: "/base", RepoURL: "https://github.com/o/r/", Commit: "abc123",
		Theme: "example.com/theme@v1.2.3",
	}
}

func readFile(t *testing.T, name string) string {
	t.Helper()
	data, err := os.ReadFile(name) //nolint:gosec // G304: a file of the test's temporary directory.
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestStageBuildsTheProject(t *testing.T) {
	t.Parallel()
	root := writeRepo(t, baseRepo())
	site := filepath.Join(t.TempDir(), "site")
	pages, images, err := stage(opts(root, site))
	if err != nil {
		t.Fatalf("stage() = %v", err)
	}
	if pages != 4 || images != 1 {
		t.Errorf("stage() = %d pages, %d images, want 4 and 1", pages, images)
	}
	home := readFile(t, filepath.Join(site, "content", "_index.md"))
	for _, want := range []string{
		"title: \"Home\"", "cascade:\n  type: docs", "source: \"README.md\"",
		"[the index](/base/docs/)", "[page one](/base/docs/page one/#details)",
		"[setup](/base/guides/setup/)", "[script](https://github.com/o/r/blob/abc123/src/tool.go)",
		"[src folder](https://github.com/o/r/tree/abc123/src)", "[docs folder](/base/docs/)",
		"![diagram](/base/docs/img/flow.svg)", "Badge", // the remote badge image is replaced by its alt text
	} {
		if !strings.Contains(home, want) {
			t.Errorf("content/_index.md lacks %q:\n%s", want, home)
		}
	}
	if strings.Contains(home, "img.example") {
		t.Errorf("content/_index.md still requests a remote image:\n%s", home)
	}
	docs := readFile(t, filepath.Join(site, "content", "docs", "_index.md"))
	if !strings.Contains(docs, "[home](/base/#home)") || !strings.Contains(docs, "weight: 3") ||
		!strings.Contains(docs, "menu:\n  main:\n    weight: 3") {
		t.Errorf("content/docs/_index.md:\n%s", docs)
	}
	one := readFile(t, filepath.Join(site, "content", "docs", "Page One.md"))
	if !strings.Contains(one, "[details](#details)") || !strings.Contains(one, "`[not a link](missing.md)`") {
		t.Errorf("content/docs/Page One.md:\n%s", one)
	}
	setup := readFile(t, filepath.Join(site, "content", "guides", "setup.md"))
	for _, want := range []string{`title: "Set up a service"`, `linkTitle: "Setup"`, `description: "Set up"`} {
		if !strings.Contains(setup, want) {
			t.Errorf("content/guides/setup.md lacks %q:\n%s", want, setup)
		}
	}
	if strings.Contains(one, "linkTitle") || !strings.Contains(one, `title: "Page one"`) || !strings.Contains(one, `description: "One"`) {
		t.Errorf("a page without title and linkTitle keeps its heading and has no link title:\n%s", one)
	}
	if got := readFile(t, filepath.Join(site, "content", "guides", "_index.md")); !strings.Contains(got, `title: "Guides"`) ||
		!strings.Contains(got, "weight: 2") {
		t.Errorf("section index:\n%s", got)
	}
	if got := readFile(t, filepath.Join(site, "static", "docs", "img", "flow.svg")); got != "<svg/>" {
		t.Errorf("static image = %q", got)
	}
	if got := readFile(t, filepath.Join(site, "hugo.yaml")); got != "title: Test\n" {
		t.Errorf("overlay hugo.yaml = %q", got)
	}
	if got := readFile(t, filepath.Join(site, "go.mod")); !strings.Contains(got, "require example.com/theme v1.2.3") {
		t.Errorf("go.mod = %q", got)
	}
}

func TestStageReportsEveryProblem(t *testing.T) {
	t.Parallel()
	files := baseRepo()
	files["docs/Page One.md"] = "# Page one\n\n## Details\n\n[gone](nowhere.md) [anchor](#nothing) [other](../README.md#nothing)\n" +
		"[out](../../../etc/passwd)\n"
	files["guides/setup.md"] = "No heading here.\n"
	_, _, err := stage(opts(writeRepo(t, files), filepath.Join(t.TempDir(), "site")))
	if err == nil {
		t.Fatal("stage() = nil, want the problems")
	}
	for _, want := range []string{
		"guides/setup.md: has no level-1 heading",
		"docs/Page One.md:5: link nowhere.md: no such file or directory",
		"docs/Page One.md:5: link #nothing: no heading with that anchor",
		"docs/Page One.md:5: link ../README.md#nothing: no heading with anchor #nothing in README.md",
		"docs/Page One.md:6: link ../../../etc/passwd leaves the repository",
	} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error lacks %q:\n%v", want, err)
		}
	}
}

func TestStageRejectsAnUnlistedPageAndBadSettings(t *testing.T) {
	t.Parallel()
	files := baseRepo()
	files["docs/forgotten.md"] = "# Forgotten\n"
	site := filepath.Join(t.TempDir(), "site")
	if _, _, err := stage(opts(writeRepo(t, files), site)); err == nil || !strings.Contains(err.Error(), "docs/forgotten.md: not in the manifest") {
		t.Errorf("stage() with an unlisted page = %v", err)
	}
	for name, mutate := range map[string]func(*stageOptions){
		"no commit": func(o *stageOptions) { o.Commit = "" },
		"no repo":   func(o *stageOptions) { o.RepoURL = "" },
		"bad theme": func(o *stageOptions) { o.Theme = "theme" },
	} {
		o := opts(writeRepo(t, baseRepo()), site)
		mutate(&o)
		if _, _, err := stage(o); err == nil {
			t.Errorf("%s: stage() = nil, want an error", name)
		}
	}
	if _, _, err := stage(opts(filepath.Join(t.TempDir(), "missing"), site)); err == nil {
		t.Error("stage() of a missing root = nil, want an error")
	}
	if _, _, err := stage(opts(t.TempDir(), site)); err == nil {
		t.Error("stage() without a manifest = nil, want an error")
	}
}

func TestStageRejectsAnOverlayThatCollides(t *testing.T) {
	t.Parallel()
	files := baseRepo()
	files["docs/hugo/content/_index.md"] = "x"
	if _, _, err := stage(opts(writeRepo(t, files), filepath.Join(t.TempDir(), "site"))); err == nil ||
		!strings.Contains(err.Error(), "collides") {
		t.Errorf("stage() = %v, want a collision", err)
	}
}

func TestStageIsIdempotentAndRemovesStaleFiles(t *testing.T) {
	t.Parallel()
	root := writeRepo(t, baseRepo())
	site := filepath.Join(t.TempDir(), "site")
	if _, _, err := stage(opts(root, site)); err != nil {
		t.Fatal(err)
	}
	// What other steps keep in the project, and a file the previous staging left behind.
	for name, content := range map[string]string{
		"static/vendor/lunr/lunr.min.js": "lunr", "node_modules/bootstrap/x": "b", "go.sum": "sum",
		"public/index.html": "built", "content/old/page.md": "stale", "static/stale.svg": "stale",
	} {
		full := filepath.Join(site, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(full), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	pageFile := filepath.Join(site, "content", "guides", "setup.md")
	before, err := os.Stat(pageFile)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := stage(opts(root, site)); err != nil {
		t.Fatal(err)
	}
	for _, kept := range []string{"static/vendor/lunr/lunr.min.js", "node_modules/bootstrap/x", "go.sum", "public/index.html"} {
		if _, err := os.Stat(filepath.Join(site, kept)); err != nil {
			t.Errorf("%s was removed: %v", kept, err)
		}
	}
	for _, gone := range []string{"content/old", "content/old/page.md", "static/stale.svg"} {
		if _, err := os.Stat(filepath.Join(site, gone)); err == nil {
			t.Errorf("%s was kept", gone)
		}
	}
	after, err := os.Stat(pageFile)
	if err != nil {
		t.Fatal(err)
	}
	if !after.ModTime().Equal(before.ModTime()) {
		t.Error("an unchanged page was written again")
	}
}

func TestPageURLsAndContentPaths(t *testing.T) {
	t.Parallel()
	s := &stager{opts: stageOptions{BasePath: "/x/"}}
	for name, want := range map[string]string{
		"README.md": "/x/", "docs/README.md": "/x/docs/", "docs/Some Page.md": "/x/docs/some page/", "A.md": "/x/a/",
	} {
		if got := s.pageURL(name); got != want {
			t.Errorf("pageURL(%q) = %q, want %q", name, got, want)
		}
	}
	for name, want := range map[string]string{"README.md": "_index.md", "a/README.md": "a/_index.md", "a/b.md": "a/b.md"} {
		if got := contentPath(name); got != want {
			t.Errorf("contentPath(%q) = %q, want %q", name, got, want)
		}
	}
	for in, want := range map[string]string{"": "/", "/": "/", "docs": "/docs/", "/a/b/": "/a/b/"} {
		if got := normalizeBase(in); got != want {
			t.Errorf("normalizeBase(%q) = %q, want %q", in, got, want)
		}
	}
	for name, want := range map[string]bool{"README.md": false, "A.md": true, "docs/README.md": true, "docs": true, "a/b.md": false, "a/b/README.md": false} {
		if got := topLevel(name); got != want {
			t.Errorf("topLevel(%q) = %v, want %v", name, got, want)
		}
	}
}
