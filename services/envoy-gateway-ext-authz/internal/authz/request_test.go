package authz

import (
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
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

func TestRemoveQueryParam(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name, target, want string
		removed            bool
	}{
		{"single", "/p?apiKey=k", "/p", true},
		{"single among others", "/p?a=1&apiKey=k&b=2", "/p?a=1&b=2", true},
		{"first", "/p?apiKey=k&a=1", "/p?a=1", true},
		{"middle", "/p?a=1&apiKey=k&b=2&c=3", "/p?a=1&b=2&c=3", true},
		{"last", "/p?a=1&b=2&apiKey=k", "/p?a=1&b=2", true},
		{"repeated", "/p?apiKey=a&x=1&apiKey=b&apiKey=c", "/p?x=1", true},
		{"repeated only", "/p?apiKey=a&apiKey=b", "/p", true},
		{"without a value", "/p?apiKey&x=1", "/p?x=1", true},
		{"empty value", "/p?apiKey=&x=1", "/p?x=1", true},
		{"encoded name", "/p?api%4Bey=k&x=1", "/p?x=1", true},
		{"encoded name and value", "/p?%61piKey=%6B%65y&x=1", "/p?x=1", true},
		{"other parameters keep their encoding", "/p?q=a%20b+c%2B&apiKey=k&r=%zz&s=%E2%82", "/p?q=a%20b+c%2B&r=%zz&s=%E2%82", true},
		{"other parameters keep their order and empties", "/p?z=1&&apiKey=k&a=&=v&z=0", "/p?z=1&&a=&=v&z=0", true},
		{"trailing separator", "/p?apiKey=k&", "/p", true},
		{"path keeps its bytes", "/a%2Fb/./c;m=1?apiKey=k&x=1", "/a%2Fb/./c;m=1?x=1", true},
		{"fragment kept", "/p?apiKey=k&x=1#f", "/p?x=1#f", true},
		{"no query", "/p", "/p", false},
		{"plain question mark", "/p?", "/p?", false},
		{"other parameters only", "/p?a=1&b=2", "/p?a=1&b=2", false},
		{"similar name with a suffix", "/p?apiKeyX=k&x=1", "/p?apiKeyX=k&x=1", false},
		{"similar name with a prefix", "/p?xapiKey=k", "/p?xapiKey=k", false},
		{"other case", "/p?apikey=k&APIKEY=k&ApiKey=k", "/p?apikey=k&APIKEY=k&ApiKey=k", false},
		{"in the value of another parameter", "/p?a=apiKey%3Dk&b=apiKey=k", "/p?a=apiKey%3Dk&b=apiKey=k", false},
		{"malformed escape in the name", "/p?apiKey%zz=k", "/p?apiKey%zz=k", false},
		{"in the path", "/apiKey=k/p", "/apiKey=k/p", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			got, removed := removeQueryParam(c.target, "apiKey")
			if got != c.want || removed != c.removed {
				t.Errorf("removeQueryParam(%q) = %q, %t; want %q, %t", c.target, got, removed, c.want, c.removed)
			}
		})
	}
}

func TestRemoveQueryParamLongQuery(t *testing.T) {
	t.Parallel()
	others := make([]string, 0, 20000)
	for i := range 20000 {
		others = append(others, "p"+strconv.Itoa(i)+"=v%20"+strconv.Itoa(i))
	}
	rest := strings.Join(others, "&")
	got, removed := removeQueryParam("/p?"+rest[:len(rest)/2]+"&apiKey=k&"+rest[len(rest)/2:]+"&apiKey=k", "apiKey")
	if !removed || got != "/p?"+rest[:len(rest)/2]+"&"+rest[len(rest)/2:] {
		t.Errorf("a query of %d bytes came back changed in more than the key (removed %t)", len(rest), removed)
	}
}

func TestRequestWithoutQueryParam(t *testing.T) {
	t.Parallel()
	r := Request{target: "/p?apiKey=k&x=1"}
	if got, ok := r.WithoutQueryParam("apiKey"); !ok || got != "/p?x=1" {
		t.Errorf("got %q, %t; want /p?x=1, true", got, ok)
	}
	if got, ok := r.WithoutQueryParam("x"); !ok || got != "/p?apiKey=k" {
		t.Errorf("got %q, %t; want /p?apiKey=k, true", got, ok)
	}
}
