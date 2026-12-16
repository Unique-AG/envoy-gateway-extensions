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
sections:
- {path: dev, title: Development, order: 20}
pages:
- {path: README.md, audience: contributors, kind: concept, order: 10, summary: What it is}
- {path: docs/README.md, audience: contributors, kind: reference, order: 20, summary: The landing page}
- {path: docs/concepts/flow.md, audience: operators, kind: concept, order: 30, summary: How a request flows, watches: [dev/sandbox]}
- {path: dev/sandbox/README.md, audience: contributors, kind: reference, order: 40, summary: The sandbox, title: Plain sandbox, linkTitle: Sandbox}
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
	files: []string{"README.md", "docs/README.md", "docs/concepts/flow.md", "dev/sandbox/README.md", "dev/sandbox"},
	docs:  []string{"docs/README.md", "docs/concepts/flow.md", Index},
}

func TestParseRejectsUnknownKeys(t *testing.T) {
	t.Parallel()
	if _, err := Parse([]byte("version: 1\npages:\n  - {path: a.md, colour: red}\n")); err == nil {
		t.Error("an unknown key was accepted")
	}
}

func TestValidateAcceptsAValidManifest(t *testing.T) {
	t.Parallel()
	// docs/concepts has no README and no section, so the valid manifest above must list one. The generated index of
	// maintainers is under docs/ without being listed, and that is fine.
	m := parse(t, valid)
	got := m.Validate(allFiles)
	want := "directory docs/concepts holds pages but has neither a README.md page nor a sections entry"
	if len(got) != 1 || got[0] != want {
		t.Fatalf("Validate() = %v, want only %q", got, want)
	}
	m.Sections = append(m.Sections, Section{Path: "docs/concepts", Title: "Concepts"})
	if got := m.Validate(allFiles); len(got) != 0 {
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
		{"section with README", "version: 1\nsections:\n  - {path: docs, title: Docs}\npages:\n  - {path: docs/README.md, audience: operators, kind: concept}\n", "section docs: the page docs/README.md already is its index", allFiles},
		{"section twice", "version: 1\nsections:\n  - {path: a, title: A}\n  - {path: a, title: B}\n", "section a: listed twice", allFiles},
		{"section title", "version: 1\nsections:\n  - {path: a}\n", "needs a clean relative directory and a title", allFiles},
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
	if s, ok := m.Section("dev"); !ok || s.Title != "Development" {
		t.Errorf("Section() = %+v, %v", s, ok)
	}
	if _, ok := m.Section("nope"); ok {
		t.Error("Section found a section that is not listed")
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
