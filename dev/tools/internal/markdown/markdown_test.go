package markdown

import (
	"errors"
	"strings"
	"testing"
)

func TestSlug(t *testing.T) {
	t.Parallel()
	tests := map[string]string{
		"Go · tools":                          "go--tools",
		"Running the `sandbox`":               "running-the-sandbox",
		"See [the docs](x.md) now!":           "see-the-docs-now",
		"Where the catalogue and T-02 differ": "where-the-catalogue-and-t-02-differ",
		"CI 🚀":                                "ci-",
	}
	for in, want := range tests {
		if got := Slug(in); got != want {
			t.Errorf("Slug(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestSlugs(t *testing.T) {
	t.Parallel()
	got := Parse([]byte("# A\n\n## A\n\n```md\n# Not a heading\n```\n<a id=\"custom\"></a>\n")).Slugs()
	for _, want := range []string{"a", "a-1", "custom"} {
		if !got[want] {
			t.Errorf("Slugs() lacks %q: %v", want, got)
		}
	}
	if got["not-a-heading"] {
		t.Errorf("a heading inside a code block got an anchor")
	}
}

func TestParseSeparatesCodeFromProse(t *testing.T) {
	t.Parallel()
	doc := Parse([]byte("Run `make check` now.\n\n```bash\nmake go/lint\n```\n\n```go\nmake sure()\n```\n"))
	if len(doc.CodeSpans) != 1 || doc.CodeSpans[0].Text != "make check" {
		t.Errorf("CodeSpans = %v", doc.CodeSpans)
	}
	if len(doc.ShellCode) != 1 || doc.ShellCode[0].Text != "make go/lint" || doc.ShellCode[0].Line != 4 {
		t.Errorf("ShellCode = %v, want the bash line only", doc.ShellCode)
	}
	for _, p := range doc.Prose {
		if strings.Contains(p.Text, "make") {
			t.Errorf("prose holds code: %q", p.Text)
		}
	}
}

func TestTitle(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name, in, title, body string
		ok                    bool
	}{
		{"first heading", "# The `title`\n\nText\n\n# Other\n", "The title", "Text\n\n# Other\n", true},
		{"after front text", "<!-- c -->\n\n# Hi #\nBody", "Hi", "<!-- c -->\n\nBody", true},
		{"not in a fence", "```\n# no\n```\n# yes\n", "yes", "```\n# no\n```\n", true},
		{"level two is not a title", "## Only\n", "", "## Only\n", false},
		{"link text only", "# See [the docs](x.md)\n", "See the docs", "", true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			title, body, ok := Title([]byte(tc.in))
			if title != tc.title || string(body) != tc.body || ok != tc.ok {
				t.Errorf("Title() = %q, %q, %v; want %q, %q, %v", title, body, ok, tc.title, tc.body, tc.ok)
			}
		})
	}
}

func TestRewrite(t *testing.T) {
	t.Parallel()
	tests := []struct{ name, in, want string }{
		{"link", "See [a](a.md#x) and [b](<b c.md>).", "See [a](A.MD#X) and [b](<B C.MD>)."},
		{"image", "![alt](img/a.svg \"title\")", "![alt](IMG/A.SVG \"title\")"},
		{"reference definition", "[ref]: ./x.md\n", "[ref]: ./X.MD\n"},
		{"code is left alone", "`[a](a.md)` and\n```\n[b](b.md)\n```\n", "`[a](a.md)` and\n```\n[b](b.md)\n```\n"},
		{"nested badge", "[![lic](x.svg)](p.md)", "[![lic](X.SVG)](P.MD)"},
		{"external stays", "[a](https://example.com/x)", "[a](HTTPS://EXAMPLE.COM/X)"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := Rewrite([]byte(tc.in), func(l Link) (*Edit, error) {
				return &Edit{Text: strings.ToUpper(l.Target)}, nil
			})
			if err != nil || string(got) != tc.want {
				t.Errorf("Rewrite() = %q, %v; want %q", got, err, tc.want)
			}
		})
	}
}

func TestRewriteWholeAndLinkFields(t *testing.T) {
	t.Parallel()
	var seen []Link
	got, err := Rewrite([]byte("A [![License](https://img.example/b.svg)](https://example.com/l) badge and ![dot](d.png).\n"),
		func(l Link) (*Edit, error) {
			seen = append(seen, l)
			if l.Image && strings.HasPrefix(l.Target, "https://") {
				return &Edit{Text: l.Text, Whole: true}, nil
			}
			return nil, nil
		})
	if err != nil {
		t.Fatal(err)
	}
	if want := "A [License](https://example.com/l) badge and ![dot](d.png).\n"; string(got) != want {
		t.Errorf("Rewrite() = %q, want %q", got, want)
	}
	if len(seen) != 3 || seen[0].Image || !seen[1].Image || seen[1].Text != "License" || seen[0].Line != 1 {
		t.Errorf("links seen = %+v", seen)
	}
}

func TestRewriteWholeDropsInnerEdits(t *testing.T) {
	t.Parallel()
	got, err := Rewrite([]byte("[![a](i.svg)](p.md)"), func(l Link) (*Edit, error) {
		if l.Target == "p.md" {
			return &Edit{Text: "gone", Whole: true}, nil
		}
		return &Edit{Text: "X"}, nil
	})
	if err != nil || string(got) != "gone" {
		t.Errorf("Rewrite() = %q, %v; want gone", got, err)
	}
}

func TestRewritePropagatesErrors(t *testing.T) {
	t.Parallel()
	want := errors.New("stop")
	_, err := Rewrite([]byte("[a](a.md)"), func(Link) (*Edit, error) { return nil, want })
	if !errors.Is(err, want) {
		t.Errorf("error = %v, want %v", err, want)
	}
	_, err = Rewrite([]byte("[ref]: a.md"), func(Link) (*Edit, error) { return nil, want })
	if !errors.Is(err, want) {
		t.Errorf("reference definition error = %v, want %v", err, want)
	}
}
