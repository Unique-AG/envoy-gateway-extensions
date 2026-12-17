package authz

import (
	"maps"
	"slices"
	"strings"
	"testing"

	authv3 "github.com/envoyproxy/go-control-plane/envoy/service/auth/v3"
)

// FuzzCredentials parses arbitrary request targets and Authorization headers: never a panic, the path never holds
// the query, and the credentials are distinct and non-empty.
func FuzzCredentials(f *testing.F) {
	f.Add("/example-api/echo?token=a.b.c", "Bearer a.b.c")
	f.Add("/x?token=%zz&token=&token=a", "bearer   b ")
	f.Add("/x?apiKey=k&ticket=t#frag", "Basic dTpw")
	f.Add("/x?;=&&=", "Bearer")
	f.Fuzz(func(t *testing.T, target, authorization string) {
		in := &authv3.CheckRequest{Attributes: &authv3.AttributeContext{Request: &authv3.AttributeContext_Request{
			Http: &authv3.AttributeContext_HttpRequest{Path: target, Headers: map[string]string{"authorization": authorization}},
		}}}
		r := parseRequest(in)
		if strings.Contains(r.path, "?") {
			t.Fatalf("path %q of %q holds the query", r.path, target)
		}
		for _, param := range []string{"token", "apiKey"} {
			creds := r.Credentials(param)
			seen := map[string]bool{}
			for _, c := range creds {
				if c == "" || seen[c] {
					t.Fatalf("credentials %q of %q, %q: empty or repeated", creds, target, authorization)
				}
				seen[c] = true
			}
			if v := r.query[param]; len(v) > 0 && !slices.ContainsFunc(v, func(s string) bool { return s == "" }) && len(creds) == 0 {
				t.Fatalf("query %q has %s but no credential was found", target, param)
			}
		}
	})
}

// FuzzRemoveQueryParam removes a parameter from arbitrary request targets: never a panic, the result holds no such
// parameter, every other parameter and the path are unchanged (for a target without a fragment), and nothing changes
// when nothing was removed.
func FuzzRemoveQueryParam(f *testing.F) {
	f.Add("/p?apiKey=k&x=1", "apiKey")
	f.Add("/p?a=1&&apiKey&b=%zz#f", "apiKey")
	f.Add("/p?api%4Bey=k&apiKeyX=1&apikey=2", "apiKey")
	f.Add("/p?", "apiKey")
	f.Add("/a#b?apiKey=k", "apiKey")
	f.Add("?=&=&apiKey=", "apiKey")
	f.Fuzz(func(t *testing.T, target, name string) {
		got, removed := removeQueryParam(target, name)
		if !removed {
			if got != target {
				t.Fatalf("nothing removed from %q, but it became %q", target, got)
			}
			return
		}
		if len(got) >= len(target) {
			t.Fatalf("%q of %q is not shorter", got, target)
		}
		// A request target on the wire has no fragment, and splitPath reads a ? inside one as the start of the query.
		if strings.Contains(target, "#") {
			return
		}
		wantPath, want := splitPath(target)
		gotPath, have := splitPath(got)
		if gotPath != wantPath {
			t.Fatalf("path %q of %q became %q", wantPath, target, gotPath)
		}
		if _, ok := have[name]; ok {
			t.Fatalf("%q still has %q after removing it from %q", got, name, target)
		}
		delete(want, name)
		if !maps.EqualFunc(have, want, slices.Equal[[]string]) {
			t.Fatalf("parameters of %q are %v, want %v from %q", got, have, want, target)
		}
	})
}
