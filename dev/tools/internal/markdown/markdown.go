// Package markdown reads the parts of a GitHub-flavoured Markdown file that the repository programs depend on: prose
// apart from code, headings and their anchors, the title, and links with their positions. repo-check reads the files
// to verify them and docs-site rewrites them for the site; both must agree on what a heading's anchor is.
package markdown

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
	"unicode"
)

// Span is a piece of a file and the line it starts on.
type Span struct {
	Line int
	Text string
}

// Doc is what the checks read from a file. Fenced code is kept apart from the prose, so a link or an import shown as
// an example in a code block is not taken for a real one.
type Doc struct {
	CodeSpans []Span // inline code
	ShellCode []Span // lines of fenced blocks in a shell, YAML or Make language (or none)
	Prose     []Span // text outside code, one entry per line
	Headings  []Span // ATX heading text, without the hashes
	Anchors   []string
}

var (
	fenceOpen   = regexp.MustCompile("^ {0,3}(`{3,}|~{3,})\\s*([^`\\s]*)")
	headingLine = regexp.MustCompile(`^ {0,3}#{1,6}\s+(.*?)(?:\s+#+)?\s*$`)
	titleLine   = regexp.MustCompile(`^ {0,3}#\s+(.*?)(?:\s+#+)?\s*$`)
	htmlAnchor  = regexp.MustCompile(`<a\s+(?:name|id)="([^"]+)"`)
	// Fences whose lines may hold a make call; Go and other code blocks are skipped ("make sure" in a comment).
	shellFences = map[string]bool{
		"": true, "sh": true, "bash": true, "shell": true, "console": true, "zsh": true,
		"make": true, "makefile": true, "yaml": true, "yml": true, "text": true,
	}
)

// fenceState follows fenced code blocks line by line.
type fenceState struct{ fence, lang string }

// next reports whether the line is inside a fence or is one of its delimiters; lang is the fence language for a
// line inside the fence.
func (f *fenceState) next(line string) (inside bool) {
	if f.fence != "" {
		if t := strings.TrimSpace(line); strings.HasPrefix(t, f.fence) && strings.Trim(t, f.fence[:1]) == "" {
			f.fence = ""
		}
		return true
	}
	if m := fenceOpen.FindStringSubmatch(line); m != nil {
		f.fence, f.lang = m[1], strings.ToLower(m[2])
		return true
	}
	return false
}

// Parse splits a file into the parts the checks read.
func Parse(data []byte) Doc {
	var doc Doc
	var fs fenceState
	for i, line := range strings.Split(string(data), "\n") {
		n := i + 1
		wasInside := fs.fence != ""
		if fs.next(line) {
			if wasInside && fs.fence != "" && shellFences[fs.lang] {
				doc.ShellCode = append(doc.ShellCode, Span{n, line})
			}
			continue
		}
		if m := headingLine.FindStringSubmatch(line); m != nil {
			doc.Headings = append(doc.Headings, Span{n, m[1]})
		}
		for _, m := range htmlAnchor.FindAllStringSubmatch(line, -1) {
			doc.Anchors = append(doc.Anchors, m[1])
		}
		code, prose := splitCodeSpans(line)
		for _, c := range code {
			doc.CodeSpans = append(doc.CodeSpans, Span{n, c})
		}
		doc.Prose = append(doc.Prose, Span{n, prose})
	}
	return doc
}

// splitCodeSpans returns the inline code spans of one line and the line with those spans blanked out.
func splitCodeSpans(line string) (code []string, prose string) {
	var b strings.Builder
	for i := 0; i < len(line); {
		if line[i] != '`' {
			b.WriteByte(line[i])
			i++
			continue
		}
		run := i
		for run < len(line) && line[run] == '`' {
			run++
		}
		ticks := line[i:run]
		end := strings.Index(line[run:], ticks)
		if end < 0 {
			b.WriteString(line[i:])
			break
		}
		code = append(code, strings.TrimSpace(line[run:run+end]))
		b.WriteString(" ")
		i = run + end + len(ticks)
	}
	return code, b.String()
}

// maskCodeSpans blanks inline code with spaces of the same length, so offsets in the result are offsets in the line.
func maskCodeSpans(line string) string {
	b := []byte(line)
	for i := 0; i < len(line); {
		if line[i] != '`' {
			i++
			continue
		}
		run := i
		for run < len(line) && line[run] == '`' {
			run++
		}
		ticks := line[i:run]
		end := strings.Index(line[run:], ticks)
		if end < 0 {
			break
		}
		stop := run + end + len(ticks)
		for j := i; j < stop; j++ {
			b[j] = ' '
		}
		i = stop
	}
	return string(b)
}

// Slugs returns the anchors GitHub generates for the headings, plus explicit HTML anchors.
func (d Doc) Slugs() map[string]bool {
	out := map[string]bool{}
	seen := map[string]int{}
	for _, h := range d.Headings {
		s := Slug(h.Text)
		if n := seen[s]; n > 0 {
			out[fmt.Sprintf("%s-%d", s, n)] = true
		} else {
			out[s] = true
		}
		seen[s]++
	}
	for _, a := range d.Anchors {
		out[a] = true
	}
	return out
}

var (
	inlineLink = regexp.MustCompile(`!?\[([^\]]*)\]\([^)]*\)`)
	htmlTag    = regexp.MustCompile(`<[^>]+>`)
)

// PlainText returns a heading without its inline markup: link syntax reduced to the link text, tags and code ticks
// removed.
func PlainText(heading string) string {
	text := inlineLink.ReplaceAllString(heading, "$1")
	text = htmlTag.ReplaceAllString(text, "")
	return strings.ReplaceAll(text, "`", "")
}

// Slug follows GitHub's heading anchors: inline markup removed, lower case, letters, digits, '_' and '-' kept,
// spaces turned into '-', everything else (punctuation, '·', emoji) dropped.
func Slug(heading string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(PlainText(heading)) {
		switch {
		case unicode.IsLetter(r) || unicode.IsNumber(r) || unicode.IsMark(r) || r == '_' || r == '-':
			b.WriteRune(r)
		case r == ' ':
			b.WriteByte('-')
		}
	}
	return b.String()
}

// Title returns the plain text of the first level-1 heading outside code and the file without that heading and the
// blank lines right after it. ok is false when the file has no such heading.
func Title(data []byte) (title string, body []byte, ok bool) {
	lines := strings.Split(string(data), "\n")
	var fs fenceState
	for i, line := range lines {
		if fs.next(line) {
			continue
		}
		m := titleLine.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		rest := lines[i+1:]
		for len(rest) > 1 && strings.TrimSpace(rest[0]) == "" {
			rest = rest[1:]
		}
		kept := append(append([]string{}, lines[:i]...), rest...)
		return strings.TrimSpace(PlainText(m[1])), []byte(strings.Join(kept, "\n")), true
	}
	return "", data, false
}

// Link is a link, an image or a reference definition found outside code.
type Link struct {
	Line   int
	Target string // the destination as written, without angle brackets
	Image  bool
	Text   string // the link text or the image's alt text
	Raw    string // the whole construct as written
}

// Edit is what to do with one link: replace its destination, or the whole construct when Whole is set.
type Edit struct {
	Text  string
	Whole bool
}

var (
	// Link text may hold an image, which is how a badge links somewhere: [![alt](image)](page).
	linkPattern = regexp.MustCompile(`(!?)\[((?:[^\[\]]|!\[[^\]]*\]\([^)]*\))*)\]\(\s*(<[^>]*>|[^)\s]*)((?:\s+["'(][^)]*)?)\)`)
	refDefLine  = regexp.MustCompile(`^ {0,3}\[[^\]]+\]:\s*(<[^>]*>|\S+)`)
)

type pendingEdit struct {
	start, end int // byte range of the original line
	text       string
	whole      bool
}

// Rewrite calls fn for every link, image and reference definition outside code and applies the returned edit. An
// edit of an inner construct is dropped when its enclosing link is replaced as a whole. A file is returned unchanged
// when fn never edits.
func Rewrite(data []byte, fn func(Link) (*Edit, error)) ([]byte, error) {
	lines := strings.Split(string(data), "\n")
	var fs fenceState
	for i, line := range lines {
		if fs.next(line) {
			continue
		}
		masked := maskCodeSpans(line)
		var edits []pendingEdit
		if m := refDefLine.FindStringSubmatchIndex(masked); m != nil {
			target := strings.Trim(masked[m[2]:m[3]], "<>")
			e, err := fn(Link{Line: i + 1, Target: target, Raw: line[:m[1]]})
			if err != nil {
				return nil, err
			}
			if e != nil {
				edits = append(edits, pendingEdit{m[2], m[3], e.Text, e.Whole})
			}
		}
		found, err := scanLinks(masked, line, 0, len(line), i+1, fn)
		if err != nil {
			return nil, err
		}
		lines[i] = applyEdits(line, append(edits, found...))
	}
	return []byte(strings.Join(lines, "\n")), nil
}

// scanLinks finds the links in masked[from:to] and, inside their text, nested ones.
func scanLinks(masked, line string, from, to, n int, fn func(Link) (*Edit, error)) ([]pendingEdit, error) {
	var edits []pendingEdit
	for _, m := range linkPattern.FindAllStringSubmatchIndex(masked[from:to], -1) {
		for k := range m {
			if m[k] >= 0 {
				m[k] += from
			}
		}
		target := strings.Trim(masked[m[6]:m[7]], "<>")
		l := Link{Line: n, Target: target, Image: m[3] > m[2], Text: line[m[4]:m[5]], Raw: line[m[0]:m[1]]}
		e, err := fn(l)
		if err != nil {
			return nil, err
		}
		if e != nil && e.Whole {
			edits = append(edits, pendingEdit{m[0], m[1], e.Text, true})
			continue
		}
		if e != nil {
			start, end := m[6], m[7]
			if masked[start] == '<' {
				start, end = start+1, end-1
			}
			edits = append(edits, pendingEdit{start, end, e.Text, false})
		}
		inner, err := scanLinks(masked, line, m[4], m[5], n, fn)
		if err != nil {
			return nil, err
		}
		edits = append(edits, inner...)
	}
	return edits, nil
}

func applyEdits(line string, edits []pendingEdit) string {
	if len(edits) == 0 {
		return line
	}
	sort.Slice(edits, func(i, j int) bool { return edits[i].start < edits[j].start })
	var b strings.Builder
	pos := 0
	for _, e := range edits {
		if e.start < pos {
			continue // inside a construct that was replaced as a whole
		}
		b.WriteString(line[pos:e.start])
		b.WriteString(e.text)
		pos = e.end
	}
	b.WriteString(line[pos:])
	return b.String()
}
