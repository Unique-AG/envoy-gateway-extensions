package sitemanifest

import (
	"bytes"
	"errors"
	"slices"
	"strings"
	"testing"
)

type fakeRepo struct {
	files []string
	docs  []string
}

func (f fakeRepo) Exists(name string) bool { return slices.Contains(f.files, name) }
func (f fakeRepo) DocsMarkdown() []string  { return f.docs }

const valid = `
version: 1
navigation:
- {key: start, title: Get started, page: docs/README.md}
- {key: build, title: Build, page: docs/concepts/flow.md, groups: [{key: sandbox, title: Sandbox, page: dev/sandbox/README.md, order: 2}, {key: tests, title: Tests, summary: The tests, order: 3}]}
pages:
- {path: README.md, audience: contributors, kind: concept, order: 10, summary: What it is}
- {path: docs/README.md, nav: start, audience: contributors, kind: reference, order: 20, summary: The landing page}
- {path: docs/concepts/flow.md, nav: build, audience: operators, kind: concept, order: 30, summary: How a request flows, watches: [dev/sandbox]}
- {path: dev/sandbox/README.md, nav: build, group: sandbox, audience: contributors, kind: reference, order: 40, summary: The sandbox, title: Plain sandbox, linkTitle: Sandbox}
- {path: test/e2e/README.md, nav: build, group: tests, audience: contributors, kind: reference, order: 1, summary: The suite}
- {path: docs/Upper Case.md, nav: build, audience: contributors, kind: reference, order: 4, summary: Notes}
`

func parse(t *testing.T, text string) Manifest {
	t.Helper()
	m, err := Parse([]byte(text))
	if err != nil {
		t.Fatal(err)
	}
	return m
}

var allFiles = fakeRepo{
	files: []string{"README.md", "docs/README.md", "docs/concepts/flow.md", "dev/sandbox/README.md", "dev/sandbox", "test/e2e/README.md", "docs/Upper Case.md"},
	docs:  []string{"docs/README.md", "docs/concepts/flow.md", "docs/Upper Case.md", Index},
}

func TestParseRejectsUnknownKeys(t *testing.T) {
	t.Parallel()
	if _, err := Parse([]byte("version: 1\npages:\n  - {path: a.md, colour: red}\n")); err == nil {
		t.Error("an unknown key was accepted")
	}
}

func TestValidateAcceptsAValidManifest(t *testing.T) {
	t.Parallel()
	// The generated index of maintainers is under docs/ without being listed, and that is fine.
	if got := parse(t, valid).Validate(allFiles); len(got) != 0 {
		t.Errorf("Validate() = %v, want none", got)
	}
}

func TestValidateReportsEachProblem(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name, manifest, want string
		repo                 fakeRepo
	}{
		{"version", "version: 2\n", "version is 2", allFiles},
		{"missing file", "version: 1\npages:\n  - {path: x.md, audience: operators, kind: concept}\n", "page x.md: no such file", allFiles},
		{"not markdown", "version: 1\npages:\n  - {path: x.txt, audience: operators, kind: concept}\n", "not a clean relative path", allFiles},
		{"escaping path", "version: 1\npages:\n  - {path: ../x.md, audience: operators, kind: concept}\n", "not a clean relative path", allFiles},
		{"audience", "version: 1\npages:\n  - {path: README.md, audience: users, kind: concept}\n", `audience "users" is not one of`, allFiles},
		{"kind", "version: 1\npages:\n  - {path: README.md, audience: operators, kind: essay}\n", `kind "essay" is not one of`, allFiles},
		{"twice", "version: 1\npages:\n  - {path: README.md, audience: operators, kind: concept}\n  - {path: README.md, audience: operators, kind: concept}\n", "README.md: listed twice", allFiles},
		{"summary", "version: 1\npages:\n  - {path: README.md, audience: operators, kind: concept, summary: \"a | b\"}\n", "summary holds a '|'", allFiles},
		{"title", "version: 1\npages:\n  - {path: README.md, audience: operators, kind: concept, title: \"a\\nb\"}\n", "title and linkTitle are one line each", allFiles},
		{"watch", "version: 1\npages:\n  - {path: README.md, audience: operators, kind: concept, watches: [nowhere]}\n", `watched path "nowhere" does not exist`, allFiles},
		{"unlisted", "version: 1\npages:\n  - {path: README.md, audience: operators, kind: concept}\n", "docs/README.md: not in the manifest", allFiles},
		{"unpublished page", "version: 1\nunpublished: [README.md]\npages:\n  - {path: README.md, audience: operators, kind: concept}\n", "unpublished README.md: is also a page", allFiles},
		{"unpublished missing", "version: 1\nunpublished: [docs/gone.md]\n", "unpublished docs/gone.md: no such file", allFiles},
		{"unpublished not markdown", "version: 1\nunpublished: [../x.txt]\n", "not a clean relative path to a Markdown file", allFiles},
		{"section twice", "version: 1\nnavigation:\n  - {key: a, title: A}\n  - {key: a, title: B}\n", "section a: listed twice", allFiles},
		{"section key", "version: 1\nnavigation:\n  - {key: Use It, title: A}\n", `section "Use It": the key is lower-case`, allFiles},
		{"section title", "version: 1\nnavigation:\n  - {key: a}\n", "section a: needs a title", allFiles},
		{"section without page", "version: 1\nnavigation:\n  - {key: a, title: A}\n", "section a: needs the page that opens it", allFiles},
		{"section page elsewhere", "version: 1\nnavigation:\n  - {key: a, title: A, page: README.md}\n", `section a: its page "README.md" must be a page with nav "a"`, allFiles},
		{"group twice", "version: 1\nnavigation:\n  - {key: a, title: A, groups: [{key: g, title: G, summary: S}, {key: g, title: H, summary: S}]}\n", "group a/g: listed twice", allFiles},
		{"group without page or summary", "version: 1\nnavigation:\n  - {key: a, title: A, groups: [{key: g, title: G}]}\n", "group a/g: needs a page or a summary", allFiles},
		{"group page elsewhere", "version: 1\nnavigation:\n  - {key: a, title: A, groups: [{key: g, title: G, page: docs/README.md}]}\npages:\n  - {path: docs/README.md, nav: a, audience: operators, kind: concept}\n", `group a/g: its page "docs/README.md" must be a page with nav "a" and group "g"`, allFiles},
		{"home in a section", "version: 1\nnavigation:\n  - {key: a, title: A}\npages:\n  - {path: README.md, nav: a, audience: operators, kind: concept}\n", "page README.md: the home page is in no section", allFiles},
		{"no section", "version: 1\npages:\n  - {path: docs/README.md, audience: operators, kind: concept}\n", `page docs/README.md: nav "" is not a section`, allFiles},
		{"unknown group", "version: 1\nnavigation:\n  - {key: a, title: A}\npages:\n  - {path: docs/README.md, nav: a, group: g, audience: operators, kind: concept}\n", `page docs/README.md: group "g" is not a group of section a`, allFiles},
		{"same site path", "version: 1\nnavigation:\n  - {key: a, title: A}\npages:\n  - {path: docs/README.md, nav: a, audience: operators, kind: concept}\n  - {path: x/docs.md, nav: a, audience: operators, kind: concept}\n", "page x/docs.md: has the site path /a/docs/ of docs/README.md", allFiles},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := parse(t, tc.manifest).Validate(tc.repo)
			if !slices.ContainsFunc(got, func(s string) bool { return strings.Contains(s, tc.want) }) {
				t.Errorf("Validate() = %v, want a problem containing %q", got, tc.want)
			}
		})
	}
}

func TestLookups(t *testing.T) {
	t.Parallel()
	m := parse(t, valid)
	if p, ok := m.Page("docs/concepts/flow.md"); !ok || p.Audience != "operators" {
		t.Errorf("Page() = %+v, %v", p, ok)
	}
	if _, ok := m.Page("nope.md"); ok {
		t.Error("Page found a page that is not listed")
	}
}

func TestLocate(t *testing.T) {
	t.Parallel()
	m := parse(t, valid)
	for page, want := range map[string]Location{
		"README.md":             {Index: true},
		"docs/README.md":        {Path: "start", Index: true},
		"docs/concepts/flow.md": {Path: "build", Index: true},
		"dev/sandbox/README.md": {Path: "build/sandbox", Index: true},
		"test/e2e/README.md":    {Path: "build/tests/e2e"},
		"docs/Upper Case.md":    {Path: "build/upper case"},
	} {
		if got := m.Locate(page); got != want {
			t.Errorf("Locate(%q) = %+v, want %+v", page, got, want)
		}
	}
}

func TestRenderIndex(t *testing.T) {
	t.Parallel()
	got, err := parse(t, valid).RenderIndex(func(p string) (string, error) { return "Title of " + p, nil })
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"### Operators\n\n| Page | Kind | What it covers |\n| --- | --- | --- |\n| [Title of docs/concepts/flow.md](concepts/flow.md) | concept | How a request flows |\n",
		"### Contributors",
		"| [Title of README.md](../README.md) | concept | What it is |\n| [Title of docs/README.md](README.md) | reference | The landing page |\n| [Plain sandbox](../dev/sandbox/README.md) | reference | The sandbox |\n",
		"| Concepts (explain) | [Title of README.md](../README.md), [Title of docs/concepts/flow.md](concepts/flow.md) |\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("index lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "Title of dev/sandbox") {
		t.Errorf("a page with a manifest title is listed by its heading:\n%s", got)
	}
	if strings.Contains(got, "Application teams") || strings.Contains(got, "Tutorials") {
		t.Errorf("index lists an empty group:\n%s", got)
	}
}

func TestRenderIndexPropagatesTitleErrors(t *testing.T) {
	t.Parallel()
	boom := errors.New("boom")
	if _, err := parse(t, valid).RenderIndex(func(string) (string, error) { return "", boom }); !errors.Is(err, boom) {
		t.Errorf("error = %v, want %v", err, boom)
	}
}

func TestReplaceIndex(t *testing.T) {
	t.Parallel()
	doc := "# Docs\n\n" + IndexBegin + "\nold\n" + IndexEnd + "\n\nafter\n"
	got, err := ReplaceIndex([]byte(doc), "new\n")
	if err != nil {
		t.Fatal(err)
	}
	if want := "# Docs\n\n" + IndexBegin + "\n\nnew\n\n" + IndexEnd + "\n\nafter\n"; string(got) != want {
		t.Errorf("ReplaceIndex() = %q, want %q", got, want)
	}
	again, err := ReplaceIndex(got, "new\n")
	if err != nil || !bytes.Equal(again, got) {
		t.Errorf("ReplaceIndex is not idempotent: %q, %v", again, err)
	}
	if _, err := ReplaceIndex([]byte("no markers"), "x"); err == nil {
		t.Error("missing markers were accepted")
	}
	if _, err := ReplaceIndex([]byte(IndexEnd+"\n"+IndexBegin), "x"); err == nil {
		t.Error("markers in the wrong order were accepted")
	}
}
