package authz

import (
	"maps"
	"net/http"
	"slices"
	"testing"

	"github.com/Unique-AG/envoy-gateway-extensions/services/envoy-gateway-ext-authz/internal/testutil"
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
		if got := HeaderSafe(s); got != want {
			t.Errorf("HeaderSafe(%q) = %t, want %t", s, got, want)
		}
	}
}

func TestRequestAccessors(t *testing.T) {
	t.Parallel()
	for _, raw := range []bool{false, true} {
		r := parseRequest(testutil.HTTPRequest{Method: http.MethodPost, Path: "/p?a=1&a=2&token=q", Raw: raw, Headers: map[string]string{
			"Upgrade": "websocket", "connection": "keep-alive, Upgrade", "x-one": "v", "x-two": "a,b", "authorization": "Bearer h",
		}}.Proto())
		if r.Method() != http.MethodPost || r.Path() != "/p" {
			t.Errorf("raw %t: method %q path %q", raw, r.Method(), r.Path())
		}
		if v, ok := r.Query("a"); !ok || !slices.Equal(v, []string{"1", "2"}) {
			t.Errorf("raw %t: query a = %q, %t", raw, v, ok)
		}
		if v, ok := r.Query("b"); ok || v != nil {
			t.Errorf("raw %t: query b = %q, %t; want absent", raw, v, ok)
		}
		if v, ok := r.Single("x-one"); !ok || v != "v" {
			t.Errorf("raw %t: single x-one = %q, %t", raw, v, ok)
		}
		if _, ok := r.Single("x-two"); ok {
			t.Errorf("raw %t: a joined value counts as single", raw)
		}
		if !r.HasToken("connection", "upgrade") || !r.HasToken("upgrade", "WebSocket") || r.HasToken("upgrade", "h2c") {
			t.Errorf("raw %t: tokens of connection %q and upgrade %q misread", raw, r.Header("connection"), r.Header("upgrade"))
		}
		if got := r.Credentials("token"); !slices.Equal(got, []string{"q", "h"}) {
			t.Errorf("raw %t: credentials %q, want [q h]", raw, got)
		}
	}
}
