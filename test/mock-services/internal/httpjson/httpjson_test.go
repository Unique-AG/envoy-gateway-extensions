package httpjson

import "testing"

func TestTrimRoutePrefix(t *testing.T) {
	t.Parallel()
	prefixes := []string{"/public", "/scoped", "/web"}
	cases := map[string]string{
		"/echo/a":          "/echo/a",
		"/public/echo/a":   "/echo/a",
		"/scoped/upload":   "/upload",
		"/public":          "/",
		"/publicity/echo":  "/publicity/echo",
		"/scoped/scoped/x": "/scoped/x",
		"/web/echo/a":      "/echo/a",
		"/other/echo/a":    "/other/echo/a",
	}
	for in, want := range cases {
		if got := TrimRoutePrefix(in, prefixes); got != want {
			t.Errorf("TrimRoutePrefix(%q) = %q, want %q", in, got, want)
		}
	}
}
