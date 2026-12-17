// Package sitemanifest reads docs/site.yaml, the list of published pages. The staging tool builds the site from it and
// repo-check keeps the generated index of docs/INDEX.md in step with it, so both read the file the same way.
package sitemanifest

import (
	"bytes"
	"fmt"
	"path"
	"regexp"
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
	Version int `json:"version"`
	// Navigation is the top menu in its order: each entry is a section of the site.
	Navigation []Entry `json:"navigation"`
	Pages      []Page  `json:"pages"`
	// Unpublished are Markdown files below docs/ that stay in the repository and are not part of the site.
	Unpublished []string `json:"unpublished"`
}

// Entry is a section of the top menu, or a group (one level of sub-menu) inside a section. Key is its segment of
// the site path. Page is the page that opens it: required for a section, optional for a group, which otherwise gets
// a generated page with Title and Summary. Order places a group among the pages of its section.
type Entry struct {
	Key     string  `json:"key"`
	Title   string  `json:"title"`
	Page    string  `json:"page"`
	Summary string  `json:"summary"`
	Order   int     `json:"order"`
	Groups  []Entry `json:"groups"`
}

// Page is one published Markdown file. Nav is the key of its section and Group the key of its group in that section,
// if any; only the repository's README.md, the home page, has no section. Watches are the repository paths whose
// change makes the page stale. Title replaces the page's first heading as its title on the site (the heading stays
// what GitHub shows), and LinkTitle is the shorter name of the page in menus and lists; both are optional.
type Page struct {
	Path      string   `json:"path"`
	Nav       string   `json:"nav"`
	Group     string   `json:"group"`
	Audience  string   `json:"audience"`
	Kind      string   `json:"kind"`
	Order     int      `json:"order"`
	Summary   string   `json:"summary"`
	Title     string   `json:"title"`
	LinkTitle string   `json:"linkTitle"`
	Watches   []string `json:"watches"`
}

// Home is the page that becomes the root of the site.
const Home = "README.md"

// Location is where a page lives on the site: Path is its site path without slashes around it ("" for the home
// page), and Index says that the page opens a section or a group rather than being a leaf of one.
type Location struct {
	Path  string
	Index bool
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
	m.validateNavigation(add)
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
	sort.Strings(problems)
	return problems
}

var navKey = regexp.MustCompile(`^[a-z][a-z0-9-]*$`)

// validateNavigation reports the problems of the menu: its entries, the place of every page and two pages that
// would get the same site path.
func (m Manifest) validateNavigation(add func(string, ...any)) {
	entry := func(what string, e Entry, seen map[string]bool) {
		switch {
		case !navKey.MatchString(e.Key):
			add("%s%q: the key is lower-case letters, digits and dashes", what, e.Key)
		case seen[e.Key]:
			add("%s%s: listed twice", what, e.Key)
		}
		seen[e.Key] = true
		if e.Title == "" || strings.ContainsAny(e.Title+e.Summary, "|\n") {
			add("%s%s: needs a title; title and summary are one line without '|'", what, e.Key)
		}
	}
	opens := func(what, page, nav, group string) {
		p, ok := m.Page(page)
		if !ok || p.Nav != nav || p.Group != group {
			add("%s: its page %q must be a page with nav %q and group %q", what, page, nav, group)
		}
	}
	sections := map[string]bool{}
	for _, s := range m.Navigation {
		entry("section ", s, sections)
		if s.Page == "" {
			add("section %s: needs the page that opens it", s.Key)
		} else {
			opens("section "+s.Key, s.Page, s.Key, "")
		}
		groups := map[string]bool{}
		for _, g := range s.Groups {
			entry("group "+s.Key+"/", g, groups)
			switch {
			case g.Page != "":
				opens("group "+s.Key+"/"+g.Key, g.Page, s.Key, g.Key)
			case g.Summary == "":
				add("group %s/%s: needs a page or a summary for its generated page", s.Key, g.Key)
			}
		}
	}
	paths := map[string]string{}
	for _, p := range m.Pages {
		switch {
		case p.Path == Home && (p.Nav != "" || p.Group != ""):
			add("page %s: the home page is in no section", p.Path)
			continue
		case p.Path != Home && !sections[p.Nav]:
			add("page %s: nav %q is not a section of the navigation", p.Path, p.Nav)
			continue
		case p.Group != "" && !m.hasGroup(p.Nav, p.Group):
			add("page %s: group %q is not a group of section %s", p.Path, p.Group, p.Nav)
			continue
		}
		loc := m.Locate(p.Path)
		if other, dup := paths[loc.Path]; dup {
			add("page %s: has the site path /%s/ of %s; rename one of the files", p.Path, loc.Path, other)
		}
		paths[loc.Path] = p.Path
	}
}

func (m Manifest) hasGroup(nav, group string) bool {
	_, g, ok := m.entries(nav, group)
	return ok && g != nil
}

// entries returns a section and, when group is not empty, its group.
func (m Manifest) entries(nav, group string) (*Entry, *Entry, bool) {
	for i := range m.Navigation {
		s := &m.Navigation[i]
		if s.Key != nav {
			continue
		}
		if group == "" {
			return s, nil, true
		}
		for j := range s.Groups {
			if s.Groups[j].Key == group {
				return s, &s.Groups[j], true
			}
		}
	}
	return nil, nil, false
}

// Locate returns where a listed page lives on the site: the home page at the root, the page that opens a section or
// group at that section or group, and every other page below its section and group, named by its file (or, for a
// README.md, by its folder) in lower case.
func (m Manifest) Locate(page string) Location {
	p, _ := m.Page(page)
	if page == Home || p.Nav == "" {
		return Location{Index: true}
	}
	s, g, ok := m.entries(p.Nav, p.Group)
	if !ok {
		return Location{Path: p.Nav}
	}
	if g == nil && s.Page == page {
		return Location{Path: s.Key, Index: true}
	}
	parent := s.Key
	if g != nil {
		parent += "/" + g.Key
		if g.Page == page {
			return Location{Path: parent, Index: true}
		}
	}
	name := strings.TrimSuffix(path.Base(page), ".md")
	if path.Base(page) == "README.md" {
		name = path.Base(path.Dir(page))
	}
	return Location{Path: parent + "/" + strings.ToLower(name)}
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
