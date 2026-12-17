package main

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path"
	"regexp"
	"sort"
	"strings"
)

var (
	tagPattern   = regexp.MustCompile(`(?is)<(a|link|script|img|source|iframe|video|audio|form|object|embed)\b([^>]*)>`)
	attrPattern  = regexp.MustCompile(`(?is)\b([a-z][a-z0-9:_-]*)\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s"'>]+))`)
	idPattern    = regexp.MustCompile(`(?is)\b(?:id|name)\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s"'>]+))`)
	cssRemote    = regexp.MustCompile(`(?i)(?:@import\s+(?:url\()?|url\()\s*["']?(?:https?:)?//`)
	remoteTarget = regexp.MustCompile(`(?i)^(?:https?:)?//`)
	hasScheme    = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9+.-]*:`)
	// noRequestRels are the rel values of a link element that is read by crawlers or tools and never fetched by the
	// page.
	noRequestRels = map[string]bool{"alternate": true, "canonical": true, "describedby": true, "prev": true, "next": true}
)

// siteChecker holds what is known about a built site: which files exist and which anchors each page defines.
type siteChecker struct {
	public   string
	base     string
	siteRoot string // links below it lead to other versions of the site and are not checked
	files    map[string]bool
	anchors  map[string]map[string]bool // page path -> ids and names
	problems []string
	links    int
}

// runCheck reads a built site and fails when a page links to a page, file or anchor that does not exist, or when a
// page makes the browser request another host (a script, stylesheet, image, frame or font that is not served by the
// site itself). Links a reader follows to other sites are fine. A link below siteRoot but outside base points at
// another version of the site, which this build does not hold, so it is counted and not resolved.
func runCheck(public, base, siteRoot string, out io.Writer) error {
	if public == "" {
		return errors.New("-public is required")
	}
	c := &siteChecker{public: public, base: normalizeBase(base), siteRoot: siteRoot, files: map[string]bool{}, anchors: map[string]map[string]bool{}}
	pages, err := c.scan()
	if err != nil {
		return err
	}
	if len(c.problems) > 0 {
		sort.Strings(c.problems)
		return fmt.Errorf("%d problems in %s:\n%s", len(c.problems), public, strings.Join(c.problems, "\n"))
	}
	fmt.Fprintf(out, "checked %d pages and %d links: none broken, no request to another host\n", pages, c.links)
	return nil
}

// normalizeSiteRoot is the site root as a path with both slashes, or "" for none.
func normalizeSiteRoot(p string) string {
	if p == "" {
		return ""
	}
	return normalizeBase(p)
}

func (c *siteChecker) scan() (pages int, err error) {
	root, err := os.OpenRoot(c.public)
	if err != nil {
		return 0, fmt.Errorf("open %s: %w", c.public, err)
	}
	defer root.Close()
	contents := map[string][]byte{}
	err = fs.WalkDir(root.FS(), ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		c.files[name] = true
		if ext := path.Ext(name); ext == ".html" || ext == ".css" {
			data, err := root.ReadFile(name)
			if err != nil {
				return fmt.Errorf("read %s: %w", name, err)
			}
			contents[name] = data
		}
		return nil
	})
	if err != nil {
		return 0, fmt.Errorf("walk %s: %w", c.public, err)
	}
	for name, data := range contents {
		if path.Ext(name) == ".html" {
			c.anchors[name] = anchorsOf(data)
		}
	}
	for name, data := range contents {
		if path.Ext(name) == ".css" {
			if cssRemote.Match(data) {
				c.problems = append(c.problems, name+": the stylesheet loads something from another host")
			}
			continue
		}
		pages++
		c.checkPage(name, string(data))
	}
	return pages, nil
}

func anchorsOf(data []byte) map[string]bool {
	set := map[string]bool{}
	for _, m := range idPattern.FindAllSubmatch(data, -1) {
		for _, g := range m[1:] {
			if len(g) > 0 {
				set[string(g)] = true
			}
		}
	}
	return set
}

// checkPage inspects every element of a page that points at another resource.
func (c *siteChecker) checkPage(page, html string) {
	for _, m := range tagPattern.FindAllStringSubmatch(html, -1) {
		tag, attrs := strings.ToLower(m[1]), m[2]
		values := map[string]string{}
		for _, a := range attrPattern.FindAllStringSubmatch(attrs, -1) {
			values[strings.ToLower(a[1])] = firstNonEmpty(a[2], a[3], a[4])
		}
		switch tag {
		case "a":
			c.checkTarget(page, tag, values["href"], false)
		case "link":
			if rels := strings.Fields(strings.ToLower(values["rel"])); len(rels) > 0 && !allNoRequest(rels) {
				c.checkTarget(page, tag, values["href"], true)
			}
		case "form":
			c.checkTarget(page, tag, values["action"], true)
		default:
			c.checkTarget(page, tag, values["src"], true)
			for _, cand := range strings.Split(values["srcset"], ",") {
				if f := strings.Fields(cand); len(f) > 0 {
					c.checkTarget(page, tag, f[0], true)
				}
			}
		}
	}
}

func allNoRequest(rels []string) bool {
	for _, r := range rels {
		if !noRequestRels[r] {
			return false
		}
	}
	return true
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}

// checkTarget resolves one reference of a page. fetched says the browser requests it when it shows the page.
func (c *siteChecker) checkTarget(page, tag, ref string, fetched bool) {
	ref = strings.TrimSpace(ref)
	switch {
	case ref == "":
		return
	case remoteTarget.MatchString(ref):
		if fetched {
			c.problems = append(c.problems, fmt.Sprintf("%s: <%s> makes the browser request %s", page, tag, ref))
		}
		return
	case hasScheme.MatchString(ref):
		return // mailto:, tel:, data: and the like
	}
	c.links++
	u, err := url.Parse(ref)
	if err != nil {
		c.problems = append(c.problems, fmt.Sprintf("%s: <%s> %q is not a valid link: %v", page, tag, ref, err))
		return
	}
	target := page
	if u.Path != "" {
		p := u.Path
		if strings.HasPrefix(p, "/") {
			rest, ok := strings.CutPrefix(p, c.base)
			if p+"/" == c.base { // the home page without its trailing slash, as the version menu writes it
				rest, ok = "", true
			}
			if !ok {
				if c.siteRoot != "" && strings.HasPrefix(p, c.siteRoot) {
					return
				}
				c.problems = append(c.problems, fmt.Sprintf("%s: <%s> %q is outside the base path %s", page, tag, ref, c.base))
				return
			}
			p = rest
		} else {
			p = path.Join(path.Dir(page), p)
			if strings.HasSuffix(u.Path, "/") {
				p += "/"
			}
		}
		if target = c.resolve(p); target == "" {
			c.problems = append(c.problems, fmt.Sprintf("%s: <%s> %q points at nothing", page, tag, ref))
			return
		}
	}
	if u.Fragment == "" || u.Fragment == "top" || path.Ext(target) != ".html" {
		return
	}
	if !c.anchors[target][u.Fragment] {
		c.problems = append(c.problems, fmt.Sprintf("%s: <%s> %q: no anchor %s in %s", page, tag, ref, u.Fragment, target))
	}
}

// resolve returns the built file a site path is served from, or "" when there is none.
func (c *siteChecker) resolve(p string) string {
	p = path.Clean("/" + p)[1:]
	for _, cand := range []string{p, path.Join(p, "index.html"), p + ".html"} {
		if cand != "" && c.files[cand] {
			return cand
		}
	}
	if p == "" && c.files["index.html"] {
		return "index.html"
	}
	return ""
}
