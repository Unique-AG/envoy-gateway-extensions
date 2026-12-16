// Package sitemanifest reads docs/site.yaml, the list of published pages. The staging tool builds the site from it and
// repo-check keeps the generated index of docs/INDEX.md in step with it, so both read the file the same way.
package sitemanifest

import (
	"bytes"
	"fmt"
	"path"
	"slices"
	"sort"
	"strings"

	"sigs.k8s.io/yaml"
)

// File is the manifest's path in the repository, and Index the file that carries the generated tables. Index is a
// file for maintainers and is never published, so the manifest does not list it.
const (
	File  = "docs/site.yaml"
	Index = "docs/INDEX.md"
)

// The generated tables of Index lie between these two lines.
const (
	IndexBegin = "<!-- site-index:begin (generated from docs/site.yaml by make policy/pins; do not edit) -->"
	IndexEnd   = "<!-- site-index:end -->"
)

// Audiences and kinds in the order the index lists them, with the heading each gets.
var (
	audiences = []labelled{
		{"application-teams", "Application teams"},
		{"operators", "Operators"},
		{"contributors", "Contributors"},
	}
	kinds = []labelled{
		{"tutorial", "Tutorials (learn by doing)"},
		{"how-to", "How-to guides (solve a task)"},
		{"reference", "Reference (look up)"},
		{"concept", "Concepts (explain)"},
		{"decision", "Decisions (why)"},
	}
)

type labelled struct{ key, label string }

func (l labelled) is(key string) bool { return l.key == key }

// Manifest is docs/site.yaml.
type Manifest struct {
	Version  int       `json:"version"`
	Sections []Section `json:"sections"`
	Pages    []Page    `json:"pages"`
	// Unpublished are Markdown files below docs/ that stay in the repository and are not part of the site.
	Unpublished []string `json:"unpublished"`
}

// Section titles a directory of published pages that has no README.md page of its own.
type Section struct {
	Path  string `json:"path"`
	Title string `json:"title"`
	Order int    `json:"order"`
}

// Page is one published Markdown file. Watches are the repository paths whose change makes the page stale. Title
// replaces the page's first heading as its title on the site (the heading stays what GitHub shows), and LinkTitle is
// the shorter name of the page in menus and lists; both are optional.
type Page struct {
	Path      string   `json:"path"`
	Audience  string   `json:"audience"`
	Kind      string   `json:"kind"`
	Order     int      `json:"order"`
	Summary   string   `json:"summary"`
	Title     string   `json:"title"`
	LinkTitle string   `json:"linkTitle"`
	Watches   []string `json:"watches"`
}

// Parse reads the manifest and rejects unknown keys.
func Parse(data []byte) (Manifest, error) {
	var m Manifest
	if err := yaml.UnmarshalStrict(data, &m); err != nil {
		return Manifest{}, fmt.Errorf("parse %s: %w", File, err)
	}
	return m, nil
}

// Repository is what Validate needs to know about the files.
type Repository interface {
	// Exists reports whether a file or directory exists.
	Exists(name string) bool
	// DocsMarkdown lists the Markdown files below docs/.
	DocsMarkdown() []string
}

// Validate returns every reason the manifest cannot be published as it is, in a stable order.
func (m Manifest) Validate(r Repository) []string {
	var problems []string
	add := func(format string, args ...any) { problems = append(problems, fmt.Sprintf(format, args...)) }
	if m.Version != 1 {
		add("version is %d, this tool reads version 1", m.Version)
	}
	listed := map[string]bool{}
	for _, p := range m.Pages {
		validatePage(p, listed, r, add)
		listed[p.Path] = true
	}
	kept := map[string]bool{}
	for _, name := range m.Unpublished {
		switch {
		case !cleanRelative(name) || path.Ext(name) != ".md":
			add("unpublished %q: not a clean relative path to a Markdown file", name)
		case listed[name]:
			add("unpublished %s: is also a page", name)
		case !r.Exists(name):
			add("unpublished %s: no such file", name)
		}
		kept[name] = true
	}
	for _, name := range r.DocsMarkdown() {
		if !listed[name] && !kept[name] && name != Index {
			add("%s: not in the manifest; list it as a page or as unpublished, or move it out of docs/", name)
		}
	}
	sections := map[string]bool{}
	for _, s := range m.Sections {
		switch {
		case !cleanRelative(s.Path) || s.Title == "":
			add("section %q: needs a clean relative directory and a title", s.Path)
		case listed[path.Join(s.Path, "README.md")]:
			add("section %s: the page %s/README.md already is its index", s.Path, s.Path)
		case sections[s.Path]:
			add("section %s: listed twice", s.Path)
		}
		sections[s.Path] = true
	}
	for _, d := range m.directories() {
		if !listed[path.Join(d, "README.md")] && !sections[d] {
			add("directory %s holds pages but has neither a README.md page nor a sections entry", d)
		}
	}
	sort.Strings(problems)
	return problems
}

// validatePage reports every problem of one manifest page; listed holds the pages seen before it.
func validatePage(p Page, listed map[string]bool, r Repository, add func(string, ...any)) {
	switch {
	case !cleanRelative(p.Path) || path.Ext(p.Path) != ".md":
		add("page %q: not a clean relative path to a Markdown file", p.Path)
		return
	case listed[p.Path]:
		add("page %s: listed twice", p.Path)
	case !r.Exists(p.Path):
		add("page %s: no such file", p.Path)
	}
	if !slices.ContainsFunc(audiences, func(l labelled) bool { return l.is(p.Audience) }) {
		add("page %s: audience %q is not one of %s", p.Path, p.Audience, keys(audiences))
	}
	if !slices.ContainsFunc(kinds, func(l labelled) bool { return l.is(p.Kind) }) {
		add("page %s: kind %q is not one of %s", p.Path, p.Kind, keys(kinds))
	}
	if strings.ContainsAny(p.Summary, "|\n") {
		add("page %s: summary holds a '|' or a line break, which breaks the index table", p.Path)
	}
	if strings.ContainsAny(p.Title+p.LinkTitle, "\n") {
		add("page %s: title and linkTitle are one line each", p.Path)
	}
	for _, w := range p.Watches {
		if !cleanRelative(w) || !r.Exists(w) {
			add("page %s: watched path %q does not exist", p.Path, w)
		}
	}
}

// directories returns every directory above a published page, the repository root excluded.
func (m Manifest) directories() []string {
	set := map[string]bool{}
	for _, p := range m.Pages {
		for d := path.Dir(p.Path); d != "." && d != "/"; d = path.Dir(d) {
			set[d] = true
		}
	}
	out := make([]string, 0, len(set))
	for d := range set {
		out = append(out, d)
	}
	sort.Strings(out)
	return out
}

func cleanRelative(p string) bool {
	return p != "" && p == path.Clean(p) && !path.IsAbs(p) && p != ".." && !strings.HasPrefix(p, "../")
}

func keys(l []labelled) string {
	out := make([]string, len(l))
	for i, e := range l {
		out[i] = e.key
	}
	return strings.Join(out, ", ")
}

// Page returns the manifest entry of a file.
func (m Manifest) Page(name string) (Page, bool) {
	for _, p := range m.Pages {
		if p.Path == name {
			return p, true
		}
	}
	return Page{}, false
}

// Section returns the section entry of a directory.
func (m Manifest) Section(dir string) (Section, bool) {
	for _, s := range m.Sections {
		if s.Path == dir {
			return s, true
		}
	}
	return Section{}, false
}

// RenderIndex returns the tables of the index, which belong between IndexBegin and IndexEnd: one table per
// audience with its pages, then one line per kind, each in the order of the manifest (which is the reading order the
// authors chose; "order" only places a page among its siblings in the navigation). title gives the title of a page
// that sets none of its own in the manifest.
func (m Manifest) RenderIndex(title func(page string) (string, error)) (string, error) {
	pages := m.Pages
	link := func(p Page) (string, error) {
		t := p.Title
		if t == "" {
			var err error
			if t, err = title(p.Path); err != nil {
				return "", err
			}
		}
		return fmt.Sprintf("[%s](%s)", t, relativeLink(path.Dir(Index), p.Path)), nil
	}
	var b strings.Builder
	b.WriteString("## By audience\n")
	for _, a := range audiences {
		rows := slices.DeleteFunc(slices.Clone(pages), func(p Page) bool { return p.Audience != a.key })
		if len(rows) == 0 {
			continue
		}
		fmt.Fprintf(&b, "\n### %s\n\n| Page | Kind | What it covers |\n| --- | --- | --- |\n", a.label)
		for _, p := range rows {
			l, err := link(p)
			if err != nil {
				return "", err
			}
			fmt.Fprintf(&b, "| %s | %s | %s |\n", l, p.Kind, p.Summary)
		}
	}
	b.WriteString("\n## By kind\n\n| Kind | Pages |\n| --- | --- |\n")
	for _, k := range kinds {
		var links []string
		for _, p := range pages {
			if p.Kind != k.key {
				continue
			}
			l, err := link(p)
			if err != nil {
				return "", err
			}
			links = append(links, l)
		}
		if len(links) > 0 {
			fmt.Fprintf(&b, "| %s | %s |\n", k.label, strings.Join(links, ", "))
		}
	}
	return b.String(), nil
}

// relativeLink returns the link from a file in directory from to the file target, both relative to the repository root.
func relativeLink(from, target string) string {
	f := strings.Split(from, "/")
	t := strings.Split(target, "/")
	i := 0
	for i < len(f) && i < len(t)-1 && f[i] == t[i] {
		i++
	}
	up := strings.Repeat("../", len(f)-i)
	return up + strings.Join(t[i:], "/")
}

// ReplaceIndex puts the tables between the markers of the index file. It fails when a marker is missing.
func ReplaceIndex(doc []byte, tables string) ([]byte, error) {
	begin := bytes.Index(doc, []byte(IndexBegin))
	end := bytes.Index(doc, []byte(IndexEnd))
	if begin < 0 || end < begin {
		return nil, fmt.Errorf("%s: lines %q and %q are missing or out of order", Index, IndexBegin, IndexEnd)
	}
	var out bytes.Buffer
	out.Write(doc[:begin])
	out.WriteString(IndexBegin + "\n\n")
	out.WriteString(tables)
	out.WriteString("\n" + IndexEnd)
	out.Write(doc[end+len(IndexEnd):])
	return out.Bytes(), nil
}
