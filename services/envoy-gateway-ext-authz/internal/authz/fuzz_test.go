package authz

import (
	"slices"
	"strings"
	"testing"

	authv3 "github.com/envoyproxy/go-control-plane/envoy/service/auth/v3"
)

// FuzzCredentials parses arbitrary request targets and Authorization headers: never a panic, the path never holds
// the query, and the credentials are distinct and non-empty.
func FuzzCredentials(f *testing.F) {
	f.Add("/sandbox-echo/echo?token=a.b.c", "Bearer a.b.c")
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
		for _, param := range []string{tokenParam, apiKeyParam} {
			creds := r.credentials(param)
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
