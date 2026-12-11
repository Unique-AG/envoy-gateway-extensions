package authz

import (
	"maps"
	"slices"
	"testing"
)

func TestParseQuery(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		raw  string
		want map[string][]string
	}{
		{"empty", "", map[string][]string{}},
		{"plain", "a=1&b=2&a=3", map[string][]string{"a": {"1", "3"}, "b": {"2"}}},
		{"escapes and plus", "t=a%2Bb+c", map[string][]string{"t": {"a+b c"}}},
		{"malformed escape kept raw", "token=%zz", map[string][]string{"token": {"%zz"}}},
		{"key without value", "ticket", map[string][]string{"ticket": {""}}},
		{"empty pairs skipped", "&&a=1&", map[string][]string{"a": {"1"}}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			got := parseQuery(c.raw)
			if !maps.EqualFunc(got, c.want, slices.Equal[[]string]) {
				t.Errorf("got %v, want %v", got, c.want)
			}
		})
	}
}

func TestSplitPath(t *testing.T) {
	t.Parallel()
	path, query := splitPath("/a/b?x=1#frag")
	if path != "/a/b" || !slices.Equal(query["x"], []string{"1"}) {
		t.Errorf("got %q %v", path, query)
	}
	if path, _ := splitPath("/a#f?x"); path != "/a" {
		t.Errorf("fragment kept: %q", path)
	}
}

func TestHeaderSafe(t *testing.T) {
	t.Parallel()
	for s, want := range map[string]bool{"Zürich AG": true, "a\tb": true, "a\nb": false, "a\x7fb": false, "": true} {
		if got := headerSafe(s); got != want {
			t.Errorf("headerSafe(%q) = %t, want %t", s, got, want)
		}
	}
}
