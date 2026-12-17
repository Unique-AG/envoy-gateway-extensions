package main

import (
	"fmt"
	"net/url"
	"path"
	"regexp"
	"strings"

	"github.com/Unique-AG/envoy-gateway-extensions/dev/tools/internal/markdown"
)

var (
	// A make call in code: the words up to a shell separator or a comment.
	makeCall   = regexp.MustCompile(`(?:^|[\s;&|(])make\s+([^;&|)#\n]+)`)
	linkTarget = regexp.MustCompile(`\]\(\s*<?([^)\s>]+)>?(?:\s+["'(][^)]*)?\)`)
	refDef     = regexp.MustCompile(`^ {0,3}\[[^\]]+\]:\s*<?([^\s>]+)`)
	urlScheme  = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9+.-]*:`)
	// make options that take the next word as their argument.
	makeArgOptions = map[string]bool{
		"-C": true, "-f": true, "-I": true, "-o": true, "-W": true, "-j": true,
		"--directory": true, "--file": true, "--makefile": true,
	}
)

// makeTargets returns the target words of every make call in a piece of code.
func makeTargets(code string) []string {
	if i := strings.Index(code, " #"); i >= 0 {
		code = code[:i]
	}
	if strings.HasPrefix(strings.TrimSpace(code), "#") {
		return nil
	}
	var targets []string
	for _, m := range makeCall.FindAllStringSubmatch(code, -1) {
		// Two spaces end the call: what follows is an aligned description, not more targets.
		words, _, _ := strings.Cut(m[1], "  ")
		skip := false
		for _, w := range strings.Fields(words) {
			switch {
			case skip:
				skip = false
			case strings.HasPrefix(w, "-"):
				skip = makeArgOptions[w]
			case strings.ContainsAny(w, "=$<>\"'`*{}\\") || strings.Trim(w, ".") == "":
				// a variable, an expansion, a placeholder or an ellipsis
			default:
				targets = append(targets, w)
			}
		}
	}
	return targets
}

// makefileTargets holds the explicit targets, the .PHONY names and the pattern rules of the Makefile and make/*.mk.
type makefileTargets struct {
	names    map[string]bool
	patterns []*regexp.Regexp
}

var ruleLine = regexp.MustCompile(`^([^\s#:=][^:=]*?)\s*:(?:[^=]|$)`)

func parseMakefile(data []byte) makefileTargets {
	t := makefileTargets{names: map[string]bool{}}
	for _, line := range strings.Split(string(data), "\n") {
		m := ruleLine.FindStringSubmatch(line)
		if len(m) < 2 || strings.Contains(m[1], "$") {
			continue
		}
		words := strings.Fields(m[1])
		if len(words) == 1 && words[0] == ".PHONY" {
			words = strings.Fields(strings.SplitN(line, ":", 2)[1])
		}
		for _, w := range words {
			if strings.Contains(w, "%") {
				parts := strings.SplitN(w, "%", 2)
				t.patterns = append(t.patterns,
					regexp.MustCompile("^"+regexp.QuoteMeta(parts[0])+".+"+regexp.QuoteMeta(parts[1])+"$"))
				continue
			}
			t.names[w] = true
		}
	}
	return t
}

func (t makefileTargets) has(target string) bool {
	if t.names[target] {
		return true
	}
	for _, p := range t.patterns {
		if p.MatchString(target) {
			return true
		}
	}
	return false
}

// changelog is written by release-please from the commit subjects of past releases, whose targets and paths may be gone.
const changelog = "CHANGELOG.md"

// checkReferences is R1: every make target named in code is a target of the Makefile or make/*.mk, every repository
// path in inline code exists, and every relative link and anchor resolves. The changelog is history and is skipped.
func checkReferences(r *repo) ([]finding, error) {
	var all []byte
	for _, name := range r.makeFiles() {
		data, err := r.read(name)
		if err != nil {
			return nil, err
		}
		all = append(append(all, data...), '\n')
	}
	targets := parseMakefile(all)
	docs := map[string]markdown.Doc{}
	doc := func(name string) (markdown.Doc, error) {
		if d, ok := docs[name]; ok {
			return d, nil
		}
		data, err := r.read(name)
		if err != nil {
			return markdown.Doc{}, err
		}
		docs[name] = markdown.Parse(data)
		return docs[name], nil
	}
	var found []finding
	for _, name := range r.files {
		if path.Ext(name) != ".md" || name == changelog {
			continue
		}
		d, err := doc(name)
		if err != nil {
			return nil, err
		}
		found = append(found, checkMakeCalls(name, d, targets)...)
		found = append(found, checkCodePaths(r, name, d)...)
		links, err := checkLinks(r, name, d, doc)
		if err != nil {
			return nil, err
		}
		found = append(found, links...)
	}
	return found, nil
}

func checkMakeCalls(name string, d markdown.Doc, targets makefileTargets) []finding {
	var found []finding
	for _, s := range append(append([]markdown.Span{}, d.CodeSpans...), d.ShellCode...) {
		for _, t := range makeTargets(s.Text) {
			if !targets.has(t) {
				found = append(found, finding{name, s.Line, "R1", fmt.Sprintf("make %s: no such Makefile target", t)})
			}
		}
	}
	return found
}

// checkCodePaths checks inline code that looks like a repository path: no spaces or placeholders, at least one '/',
// and a first segment that is a file or directory at the repository root or beside the Markdown file. Anything else
// (URLs, API groups, label keys) is left alone.
func checkCodePaths(r *repo, name string, d markdown.Doc) []finding {
	var found []finding
	for _, s := range d.CodeSpans {
		p := strings.TrimPrefix(s.Text, "./")
		if !strings.Contains(p, "/") || strings.HasPrefix(p, "/") || strings.Contains(p, "...") ||
			strings.ContainsAny(p, " \t<>*?{}[]$:=@#|\"'(),`") {
			continue
		}
		clean := strings.TrimSuffix(p, "/")
		first := strings.SplitN(clean, "/", 2)[0]
		candidate := false
		for _, base := range []string{".", path.Dir(name)} {
			if !r.exists(path.Join(base, first)) {
				continue
			}
			candidate = true
			if r.exists(path.Join(base, clean)) {
				candidate = false
				break
			}
		}
		if candidate {
			found = append(found, finding{name, s.Line, "R1", fmt.Sprintf("%#q: no such file or directory", s.Text)})
		}
	}
	return found
}

func checkLinks(r *repo, name string, d markdown.Doc, doc func(string) (markdown.Doc, error)) ([]finding, error) {
	var found []finding
	for _, s := range d.Prose {
		var raw []string
		for _, m := range linkTarget.FindAllStringSubmatch(s.Text, -1) {
			raw = append(raw, m[1])
		}
		if m := refDef.FindStringSubmatch(s.Text); m != nil {
			raw = append(raw, m[1])
		}
		for _, target := range raw {
			msg, err := resolveLink(r, name, target, doc)
			if err != nil {
				return nil, err
			}
			if msg != "" {
				found = append(found, finding{name, s.Line, "R1", msg})
			}
		}
	}
	return found, nil
}

// resolveLink returns why a relative link is broken, or "" when it resolves (external links are not checked).
func resolveLink(r *repo, from, target string, doc func(string) (markdown.Doc, error)) (string, error) {
	if urlScheme.MatchString(target) || strings.HasPrefix(target, "//") {
		return "", nil
	}
	p, anchor, _ := strings.Cut(target, "#")
	if u, err := url.PathUnescape(p); err == nil {
		p = u
	}
	dest := from
	switch {
	case p == "":
	case strings.HasPrefix(p, "/"):
		dest = path.Clean(strings.TrimPrefix(p, "/"))
	default:
		dest = path.Join(path.Dir(from), p)
	}
	if dest == ".." || strings.HasPrefix(dest, "../") {
		return fmt.Sprintf("link %s leaves the repository", target), nil
	}
	if !r.exists(dest) {
		return fmt.Sprintf("link %s: no such file or directory", target), nil
	}
	if anchor == "" || path.Ext(dest) != ".md" || !r.file[dest] {
		return "", nil
	}
	d, err := doc(dest)
	if err != nil {
		return "", err
	}
	if !d.Slugs()[strings.ToLower(anchor)] {
		return fmt.Sprintf("link %s: no heading with anchor #%s in %s", target, anchor, dest), nil
	}
	return "", nil
}
