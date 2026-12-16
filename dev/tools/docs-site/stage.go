package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path"
	"regexp"
	"sort"
	"strings"

	"github.com/Unique-AG/envoy-gateway-extensions/dev/tools/internal/markdown"
	"github.com/Unique-AG/envoy-gateway-extensions/dev/tools/internal/sitemanifest"
)

// hugoOverlay is the folder whose files are copied as they are into the Hugo project: the configuration, the theme
// overrides and the static files of the site chrome.
const hugoOverlay = "docs/hugo"

// stageOptions says what to stage and how the links of the result point back at the repository.
type stageOptions struct {
	Root     string // repository root
	Site     string // the Hugo project folder that receives the result
	BasePath string // path prefix the site is served under, "/" for a root
	RepoURL  string // https://github.com/<owner>/<repo>, the target of links to files that are not published
	Commit   string // commit (or branch) those links point at
	Theme    string // the Hugo module of the theme with its version, module@vX.Y.Z
}

// imageExts are the file types the staging copies next to a page and links by their site path.
var imageExts = map[string]bool{".svg": true, ".png": true, ".jpg": true, ".jpeg": true, ".gif": true, ".webp": true}

var urlScheme = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9+.-]*:`)

// stagedPage is a manifest page read from the repository.
type stagedPage struct {
	entry sitemanifest.Page
	title string
	body  []byte
	slugs map[string]bool
	skip  int // lines of the source before body: the title and the blank lines after it
}

// stager holds one staging run.
type stager struct {
	opts     stageOptions
	root     *os.Root
	manifest sitemanifest.Manifest
	pages    map[string]*stagedPage
	images   map[string]bool
	problems []string
}

// stage builds the Hugo project content of the manifest's pages: each page at the site path of its section and group
// with the title of its H1 (or the manifest's title) and the manifest's summary and link title as front matter, the
// sections as the top menu, links to published pages turned into site paths and links to anything else into URLs of
// the repository at the commit. It reports every problem it finds before it
// writes anything, and returns the number of pages and images staged.
func stage(o stageOptions) (pages, images int, err error) {
	root, err := os.OpenRoot(o.Root)
	if err != nil {
		return 0, 0, fmt.Errorf("open %s: %w", o.Root, err)
	}
	defer root.Close()
	s := &stager{opts: o, root: root, pages: map[string]*stagedPage{}, images: map[string]bool{}}
	if s.opts.BasePath = normalizeBase(o.BasePath); s.opts.RepoURL == "" || s.opts.Commit == "" {
		return 0, 0, errors.New("the repository URL and the commit are needed to link files that are not published")
	}
	if err := s.load(); err != nil {
		return 0, 0, err
	}
	goMod, err := goModule(o.Theme)
	if err != nil {
		return 0, 0, err
	}
	want := map[string][]byte{"go.mod": goMod}
	if err := s.render(want); err != nil {
		return 0, 0, err
	}
	if len(s.problems) > 0 {
		sort.Strings(s.problems)
		return 0, 0, fmt.Errorf("%d problems:\n%s", len(s.problems), strings.Join(s.problems, "\n"))
	}
	if err := s.overlay(want); err != nil {
		return 0, 0, err
	}
	if err := syncSite(o.Site, want); err != nil {
		return 0, 0, err
	}
	return len(s.pages), len(s.images), nil
}

var themePattern = regexp.MustCompile(`^([a-z0-9][a-z0-9./_-]*)@(v\d+\.\d+\.\d+)$`)

// goModule is the go.mod of the Hugo project: the theme at its pinned version is the only requirement. go.sum is not
// staged; Go creates it from the checksum database on the first build.
func goModule(theme string) ([]byte, error) {
	m := themePattern.FindStringSubmatch(theme)
	if m == nil {
		return nil, fmt.Errorf("theme %q is not module@vMAJOR.MINOR.PATCH", theme)
	}
	return []byte(fmt.Sprintf("module site\n\ngo 1.24\n\nrequire %s %s\n", m[1], m[2])), nil
}

func normalizeBase(p string) string {
	p = "/" + strings.Trim(p, "/")
	if p != "/" {
		p += "/"
	}
	return p
}

func (s *stager) problem(format string, args ...any) {
	s.problems = append(s.problems, fmt.Sprintf(format, args...))
}

// load reads and validates the manifest and every page it lists.
func (s *stager) load() error {
	data, err := s.root.ReadFile(sitemanifest.File)
	if err != nil {
		return fmt.Errorf("read %s: %w", sitemanifest.File, err)
	}
	if s.manifest, err = sitemanifest.Parse(data); err != nil {
		return err
	}
	if problems := s.manifest.Validate(repoFiles{s.root}); len(problems) > 0 {
		return fmt.Errorf("%s:\n%s", sitemanifest.File, strings.Join(problems, "\n"))
	}
	for _, e := range s.manifest.Pages {
		raw, err := s.root.ReadFile(e.Path)
		if err != nil {
			return fmt.Errorf("read %s: %w", e.Path, err)
		}
		title, body, ok := markdown.Title(raw)
		if !ok {
			s.problem("%s: has no level-1 heading, which is the page title", e.Path)
		}
		s.pages[e.Path] = &stagedPage{
			entry: e, title: title, body: body, slugs: markdown.Parse(raw).Slugs(),
			skip: bytes.Count(raw[:len(raw)-len(body)], []byte("\n")),
		}
	}
	return nil
}

// repoFiles answers the manifest's questions about the repository.
type repoFiles struct{ root *os.Root }

func (r repoFiles) Exists(name string) bool {
	_, err := r.root.Stat(name)
	return err == nil
}

func (r repoFiles) DocsMarkdown() []string {
	var out []string
	_ = fs.WalkDir(r.root.FS(), "docs", func(name string, d fs.DirEntry, err error) error {
		// The Markdown files of the Hugo overlay are templates of the site, not pages.
		if err == nil && !d.IsDir() && path.Ext(name) == ".md" && !strings.HasPrefix(name, hugoOverlay+"/") {
			out = append(out, name)
		}
		return nil
	})
	return out
}

// render puts the content files, the section indexes and the copied images into want.
func (s *stager) render(want map[string][]byte) error {
	names := make([]string, 0, len(s.pages))
	for name := range s.pages {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		p := s.pages[name]
		body, err := markdown.Rewrite(p.body, func(l markdown.Link) (*markdown.Edit, error) {
			return s.rewriteLink(p, l), nil
		})
		if err != nil {
			return fmt.Errorf("rewrite %s: %w", name, err)
		}
		loc := s.manifest.Locate(name)
		fm := frontMatter{
			Title: p.title, Weight: p.entry.Order, Source: name,
			Description: p.entry.Summary, LinkTitle: p.entry.LinkTitle,
			// A page that opens a section or group lists what is in it in its own words.
			NoList: loc.Index,
		}
		if p.entry.Title != "" {
			fm.Title = p.entry.Title
		}
		if name == sitemanifest.Home {
			fm.Cascade, fm.NoList = true, false
		}
		if w, menu, ok := s.opens(name); ok {
			fm.Weight, fm.Menu = w, menu
		}
		want["content/"+contentPath(loc)] = append(fm.bytes(), body...)
	}
	if _, ok := s.pages[sitemanifest.Home]; !ok {
		want["content/_index.md"] = frontMatter{Title: "Documentation", Cascade: true}.bytes()
	}
	for _, sec := range s.manifest.Navigation {
		for _, g := range sec.Groups {
			if g.Page == "" {
				want["content/"+sec.Key+"/"+g.Key+"/_index.md"] = frontMatter{
					Title: g.Title, Description: g.Summary, Weight: g.Order,
				}.bytes()
			}
		}
	}
	for img := range s.images {
		data, err := s.root.ReadFile(img)
		if err != nil {
			return fmt.Errorf("read %s: %w", img, err)
		}
		want["static/"+img] = data
	}
	return nil
}

// opens says whether a page opens a section or a group, and with which weight: a section's page is its entry of the
// top menu, in the order of the navigation, and a group's page takes the group's place among the section's pages.
func (s *stager) opens(name string) (weight int, menu, ok bool) {
	for i, sec := range s.manifest.Navigation {
		if sec.Page == name {
			return i + 1, true, true
		}
		for _, g := range sec.Groups {
			if g.Page == name {
				return g.Order, false, true
			}
		}
	}
	return 0, false, false
}

// contentPath is the file of a page below content/: a page that opens a section or group is its _index.md.
func contentPath(loc sitemanifest.Location) string {
	if loc.Index {
		return path.Join(loc.Path, "_index.md")
	}
	return loc.Path + ".md"
}

// pageURL is the site path of a listed page.
func (s *stager) pageURL(name string) string {
	if loc := s.manifest.Locate(name); loc.Path != "" {
		return s.opts.BasePath + loc.Path + "/"
	}
	return s.opts.BasePath
}

// rewriteLink decides what a link of one page becomes. It returns nil for a link that stays as written.
func (s *stager) rewriteLink(from *stagedPage, l markdown.Link) *markdown.Edit {
	here := func(format string, args ...any) {
		s.problem("%s:%d: %s", from.entry.Path, l.Line+from.skip, fmt.Sprintf(format, args...))
	}
	target := l.Target
	switch {
	case urlScheme.MatchString(target) || strings.HasPrefix(target, "//"):
		if l.Image {
			// A remote image is a request to a third party every time the page is read.
			return &markdown.Edit{Text: l.Text, Whole: true}
		}
		return nil
	case target == "":
		return nil
	case strings.HasPrefix(target, "#"):
		if !from.slugs[strings.ToLower(target[1:])] && target != "#" {
			here("link %s: no heading with that anchor", target)
		}
		return nil
	}
	rel, anchor, _ := strings.Cut(target, "#")
	if u, err := url.PathUnescape(rel); err == nil {
		rel = u
	}
	dest := path.Join(path.Dir(from.entry.Path), rel)
	if strings.HasPrefix(rel, "/") {
		dest = path.Clean(strings.TrimPrefix(rel, "/"))
	}
	if dest == ".." || strings.HasPrefix(dest, "../") {
		here("link %s leaves the repository", target)
		return nil
	}
	info, err := s.root.Stat(dest)
	if err != nil {
		here("link %s: no such file or directory", target)
		return nil
	}
	suffix := ""
	if anchor != "" {
		suffix = "#" + anchor
	}
	if info.IsDir() {
		if _, ok := s.pages[path.Join(dest, "README.md")]; ok {
			return &markdown.Edit{Text: s.pageURL(path.Join(dest, "README.md"))}
		}
		return &markdown.Edit{Text: s.repoURL("tree", dest) + suffix}
	}
	if p, ok := s.pages[dest]; ok {
		if anchor != "" && !p.slugs[strings.ToLower(anchor)] {
			here("link %s: no heading with anchor #%s in %s", target, anchor, dest)
			return nil
		}
		return &markdown.Edit{Text: s.pageURL(dest) + suffix}
	}
	if imageExts[strings.ToLower(path.Ext(dest))] {
		s.images[dest] = true
		return &markdown.Edit{Text: s.opts.BasePath + (&url.URL{Path: dest}).EscapedPath()}
	}
	return &markdown.Edit{Text: s.repoURL("blob", dest) + suffix}
}

func (s *stager) repoURL(kind, name string) string {
	return strings.TrimSuffix(s.opts.RepoURL, "/") + "/" + kind + "/" + s.opts.Commit + "/" + (&url.URL{Path: name}).EscapedPath()
}

// frontMatter is what the staging adds to a source page, which has none of its own.
type frontMatter struct {
	Title       string
	LinkTitle   string // the name in menus and lists, when it is not the title
	Description string // the manifest's summary: search results, section lists and the description meta tag show it
	Weight      int
	Source      string // the repository path of the page, for the edit link
	Cascade     bool   // every page below gets the theme's documentation layout
	NoList      bool   // the theme lists no child pages below the content
	Menu        bool   // the page is an entry of the top menu, in the order of its weight
}

func (f frontMatter) bytes() []byte {
	var b bytes.Buffer
	b.WriteString("---\n")
	title, _ := json.Marshal(f.Title) // a JSON string is a YAML string
	fmt.Fprintf(&b, "title: %s\n", title)
	for _, kv := range []struct{ key, value string }{{"linkTitle", f.LinkTitle}, {"description", f.Description}} {
		if kv.value != "" {
			v, _ := json.Marshal(kv.value)
			fmt.Fprintf(&b, "%s: %s\n", kv.key, v)
		}
	}
	if f.Weight != 0 {
		fmt.Fprintf(&b, "weight: %d\n", f.Weight)
	}
	if f.Source != "" {
		src, _ := json.Marshal(f.Source)
		fmt.Fprintf(&b, "source: %s\n", src)
	}
	if f.Menu {
		fmt.Fprintf(&b, "menu:\n  main:\n    weight: %d\n", f.Weight)
	}
	if f.NoList {
		b.WriteString("no_list: true\n")
	}
	if f.Cascade {
		b.WriteString("cascade:\n  type: docs\n")
	}
	b.WriteString("---\n\n")
	return b.Bytes()
}

// overlay adds the files of docs/hugo at the same relative path.
func (s *stager) overlay(want map[string][]byte) error {
	sub, err := s.root.OpenRoot(hugoOverlay)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("open %s: %w", hugoOverlay, err)
	}
	defer sub.Close()
	err = fs.WalkDir(sub.FS(), ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		if _, dup := want[name]; dup {
			return fmt.Errorf("%s/%s collides with a staged file", hugoOverlay, name)
		}
		data, err := sub.ReadFile(name)
		if err != nil {
			return fmt.Errorf("read %s/%s: %w", hugoOverlay, name, err)
		}
		want[name] = data
		return nil
	})
	if err != nil {
		return fmt.Errorf("copy %s: %w", hugoOverlay, err)
	}
	return nil
}
