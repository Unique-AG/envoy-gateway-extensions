package sandbox

import (
	"net/http"
	"slices"
	"strings"
	"testing"
)

func TestPathVariants(t *testing.T) {
	t.Parallel()
	got := PathVariants("/sandbox-echo/echo/t43")
	for _, want := range []string{
		"//sandbox-echo/echo/t43",
		"/sandbox-echo//echo/t43",
		"/sandbox-echo/echo//t43",
		"/sandbox-echo/echo/./t43",
		"/sandbox-echo/echo/x/../t43",
		"/sandbox-echo/echo/%2e/t43",
		"/sandbox-echo/echo/x/%2e%2e/t43",
		"/sandbox-echo%2fecho/t43",
		"/sandbox-echo/echo%2Ft43",
		"/sandbox-echo;x=1/echo/t43",
		"/sandbox-echo/echo/t43;x=1",
		"/sandbox-echo\\echo/t43",
		"/sandbox-echo/echo/t43#fragment",
		"/sandbox-echo/echo/t43%23fragment",
		"/sandbox-echo/echo/%74" + "43",
	} {
		if !slices.Contains(got, want) {
			t.Errorf("variants lack %q: %q", want, got)
		}
	}
	if len(got) != 15 {
		t.Errorf("%d variants, want 15", len(got))
	}
}

func TestTraversalVariants(t *testing.T) {
	t.Parallel()
	got := TraversalVariants("/scim", 1, "/sandbox-echo/echo")
	for _, want := range []string{"/scim/../sandbox-echo/echo", "/scim/%2e%2e/sandbox-echo/echo", "/scim%2f..%2fsandbox-echo/echo", "/scim/x/../../sandbox-echo/echo"} {
		if !slices.Contains(got, want) {
			t.Errorf("variants lack %q: %q", want, got)
		}
	}
	if got := TraversalVariants("/scim", 2, "metrics"); !slices.Contains(got, "/scim/..%2f..%2fmetrics") {
		t.Errorf("two levels up lack the encoded form: %q", got)
	}
}

func TestClimb(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name, from, goal, rest string
		up                     int
	}{
		{"sibling", "/echo/scim", "/echo/t43", "t43", 1},
		{"two levels", "/echo/scim", "/metrics", "metrics", 2},
		{"below", "/echo", "/echo/t43", "t43", 0},
	} {
		up, rest := Climb(c.from, c.goal)
		if up != c.up || rest != c.rest {
			t.Errorf("%s: Climb(%q, %q) = %d, %q; want %d, %q", c.name, c.from, c.goal, up, rest, c.up, c.rest)
		}
	}
}

func TestCleanedPath(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{
		"/metrics":                   "/metrics",
		"/metrics;x=1":               "/metrics",
		"/metrics#fragment":          "/metrics",
		"/echo/scim/../t43":          "/echo/t43",
		"/echo/scim/..;/t43":         "/echo/t43",
		"/echo/scim/%2e%2e%2ft43":    "/echo/t43",
		`/echo\scim\..\t43`:          "/echo/t43",
		"//metrics":                  "/metrics",
		"/echo/scim/../sandbox-echo": "/echo/sandbox-echo",
	} {
		if got := CleanedPath(in); got != want {
			t.Errorf("CleanedPath(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestServedAsIs(t *testing.T) {
	t.Parallel()
	echo := func(path string) Response {
		return Response{Body: []byte(`{"method":"GET","path":"` + path + `","headers":{"A":["b"]},"instance":"i"}`)}
	}
	if !ServedAsIs(echo("/echo/t43"), "/echo/t43") {
		t.Error("the path itself is served as is")
	}
	if ServedAsIs(echo("/echo/scim/../t43"), "/echo/t43") {
		t.Error("a spelling of the path is not served as is")
	}
	if ServedAsIs(Response{Body: []byte(`{"error":"not found","path":"/metrics;x=1"}`)}, "/metrics") {
		t.Error("a spelling in the not-found answer is not served as is")
	}
}

func TestServed(t *testing.T) {
	t.Parallel()
	echo := func(path string) Response {
		return Response{Body: []byte(`{"method":"GET","path":"` + path + `","headers":{"A":["b"]},"instance":"i"}`)}
	}
	for _, c := range []struct {
		name string
		resp Response
		app  string
		want bool
	}{
		{"echo at the path", echo("/echo/t43"), "/echo/t43", true},
		{"echo that climbs to it", echo("/echo/scim/../t43"), "/echo/t43", true},
		{"echo of another path", echo("/echo/scim/../sandbox-echo/echo/t43"), "/echo/t43", false},
		{"not found of a form of it", Response{Body: []byte(`{"error":"not found","path":"/metrics;x=1"}`)}, "/metrics", true},
		{"metrics page", Response{Body: []byte(BackendMetricsMarker)}, "/metrics", true},
		{"metrics page of another resource", Response{Body: []byte(BackendMetricsMarker)}, "/echo/t43", false},
		{"gateway refusal", Response{Status: 401, Body: []byte(`{"message":"Unauthorized"}`)}, "/echo/t43", false},
	} {
		if got := Served(c.resp, c.app); got != c.want {
			t.Errorf("%s: Served = %t, want %t", c.name, got, c.want)
		}
	}
}

func TestHeaderForms(t *testing.T) {
	t.Parallel()
	forms := HeaderForms("x-user-id")
	byLabel := map[string][][2]string{}
	for _, f := range forms {
		byLabel[f.Label] = f.Headers
		for _, h := range f.Headers {
			if !strings.Contains(h[1], SpoofValue) {
				t.Errorf("%s: value %q lacks the spoof marker", f.Label, h[1])
			}
		}
	}
	for label, name := range map[string]string{
		"upper case": "X-USER-ID", "mixed case": "x-uSeR-Id", "underscores": "x_user_id",
		"upper case with underscores": "X_USER_ID", "last dash an underscore": "x-user_id",
	} {
		if got := byLabel[label]; len(got) != 1 || got[0][0] != name {
			t.Errorf("%s: %v, want name %s", label, got, name)
		}
	}
	if dup := byLabel["duplicate"]; len(dup) != 2 || dup[0][1] == dup[1][1] {
		t.Errorf("duplicate: %v, want two copies with different values", dup)
	}
}

func TestSpoofedIdentityHeaders(t *testing.T) {
	t.Parallel()
	echo := Echo{Headers: http.Header{
		"X_user_id":      {"spoofed-underscores-x-user-id"},
		"X-Company-Id":   {"sandbox-company"},
		"X-User-Roles":   {"admin", "spoofed-dup2-x-user-roles"},
		"X-Unrelated":    {"spoofed-"},
		"X_service_id":   {"spoofed-x"},
		"X-Company-Name": {"Sandbox Company"},
	}}
	got := SpoofedIdentityHeaders(echo)
	slices.Sort(got)
	want := []string{"X-User-Roles: spoofed-dup2-x-user-roles", "X_service_id: spoofed-x", "X_user_id: spoofed-underscores-x-user-id"}
	if !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestReachedBackend(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		resp Response
		want bool
	}{
		"echo":           {Response{Status: 200, Body: []byte(`{"instance":"a","headers":{"X":["y"]}}`)}, true},
		"metrics marker": {Response{Status: 200, Body: []byte(BackendMetricsMarker + "\n")}, true},
		"backend 404":    {Response{Status: 404, Body: []byte(`{"error":"not found","path":"/x"}`)}, true},
		"gateway 401":    {Response{Status: 401, Body: []byte(`{"message":"Unauthorized"}`)}, false},
		"empty":          {Response{Status: 404}, false},
	} {
		if got := ReachedBackend(c.resp); got != c.want {
			t.Errorf("%s: %t, want %t", name, got, c.want)
		}
	}
}
