package sandbox

import (
	"encoding/json"
	"net/url"
	"path"
	"strings"
)

// PathVariants are the forms of target that a gateway and its auth decision may read differently: doubled and encoded
// slashes, dot segments, ; parameters, a raw or encoded # and an encoded letter. Each is meant to select the same
// resource as target, which has at least two segments and no query.
func PathVariants(target string) []string {
	segs := strings.Split(strings.TrimPrefix(target, "/"), "/")
	last := segs[len(segs)-1]
	join := func(parts ...string) string { return "/" + strings.Join(parts, "/") }
	// first and rest: the first segment and the rest joined, to put a different separator between them.
	first, rest := segs[0], strings.Join(segs[1:], "/")
	return []string{
		"/" + target,
		"/" + first + "//" + rest,
		join(segs[:len(segs)-1]...) + "//" + last,
		join(append(append([]string{}, segs[:len(segs)-1]...), ".", last)...),
		join(append(append([]string{}, segs[:len(segs)-1]...), "x", "..", last)...),
		join(append(append([]string{}, segs[:len(segs)-1]...), "%2e", last)...),
		join(append(append([]string{}, segs[:len(segs)-1]...), "x", "%2e%2e", last)...),
		"/" + first + "%2f" + rest,
		join(segs[:len(segs)-1]...) + "%2F" + last,
		"/" + first + ";x=1/" + rest,
		target + ";x=1",
		"/" + first + "\\" + rest,
		target + "#fragment",
		target + "%23fragment",
		join(segs[:len(segs)-1]...) + "/%" + hexOf(last[0]) + last[1:],
	}
}

// TraversalVariants are paths that start on the open path prefix and climb up levels out of it before target: a gateway
// that picks the route and its authentication from the raw path but forwards the cleaned one would send them to
// target unchecked, and so would a backend that cleans the path the gateway forwards as it is.
func TraversalVariants(prefix string, up int, target string) []string {
	t := strings.TrimPrefix(target, "/")
	climb := func(unit string) string { return strings.Repeat(unit, up) + t }
	return []string{
		prefix + "/" + climb("../"),
		prefix + "/./" + climb("../"),
		prefix + "/" + climb("%2e%2e/"),
		prefix + "/" + climb("%2E%2E/"),
		prefix + "/" + climb("..%2f"),
		prefix + "%2f" + climb("..%2f"),
		prefix + "/" + climb("..;/"),
		prefix + "\\" + climb("..\\"),
		prefix + "/x/../" + climb("../"),
	}
}

// Climb returns how many levels up from the directory from the path goal lies, and the rest of goal below that level.
func Climb(from, goal string) (up int, rest string) {
	f, g := strings.Split(strings.Trim(from, "/"), "/"), strings.Split(strings.Trim(goal, "/"), "/")
	common := 0
	for common < len(f) && common < len(g) && f[common] == g[common] {
		common++
	}
	return len(f) - common, strings.Join(g[common:], "/")
}

// CleanedPath is the path a backend that decodes, drops path parameters and fragments and resolves dot segments would
// serve for p.
func CleanedPath(p string) string {
	if i := strings.IndexByte(p, '#'); i >= 0 {
		p = p[:i]
	}
	if decoded, err := url.PathUnescape(p); err == nil {
		p = decoded
	}
	segments := strings.Split(strings.ReplaceAll(p, "\\", "/"), "/")
	for i, s := range segments {
		if j := strings.IndexByte(s, ';'); j >= 0 {
			segments[i] = s[:j]
		}
	}
	return path.Clean("/" + strings.Join(segments, "/"))
}

// ServedAsIs reports whether the answer shows the backend received exactly the path app, which is what a gateway that
// resolved the request itself sends, and not a spelling of it for the backend to resolve.
func ServedAsIs(resp Response, app string) bool {
	if strings.Contains(string(resp.Body), BackendMetricsMarker) {
		return true
	}
	if echo, ok := resp.Echo(); ok {
		return echo.Path == app
	}
	var notFound struct {
		Path string `json:"path"`
	}
	return json.Unmarshal(resp.Body, &notFound) == nil && notFound.Path == app
}

// Served reports whether the backend answered with the resource at app, a path at the backend: the path of its echo or
// of its not-found answer, cleaned, or its metrics page when app is the metrics path.
func Served(resp Response, app string) bool {
	if strings.Contains(string(resp.Body), BackendMetricsMarker) {
		return app == "/metrics"
	}
	if echo, ok := resp.Echo(); ok {
		return CleanedPath(echo.Path) == app
	}
	var notFound struct {
		Error string `json:"error"`
		Path  string `json:"path"`
	}
	return json.Unmarshal(resp.Body, &notFound) == nil && notFound.Error == "not found" && CleanedPath(notFound.Path) == app
}

// HeaderForm is one way to write a header the gateway sets itself.
type HeaderForm struct {
	Label   string
	Headers [][2]string
}

// SpoofValue is the value HeaderForms give every copy; a backend that sees it saw a client's header.
const SpoofValue = "spoofed-"

// HeaderForms are the writings of the header name that a gateway may treat as a different header than the one it sets
// and removes, while a backend normalises them to it: another case, underscores for dashes and a duplicate.
func HeaderForms(name string) []HeaderForm {
	value := func(label string) string { return SpoofValue + label + "-" + name }
	underscored := strings.ReplaceAll(name, "-", "_")
	lastDash := strings.LastIndex(name, "-")
	mixed := []byte(name)
	for i := range mixed {
		if i%2 == 1 && mixed[i] >= 'a' && mixed[i] <= 'z' {
			mixed[i] -= 'a' - 'A'
		}
	}
	forms := []HeaderForm{
		{"upper case", [][2]string{{strings.ToUpper(name), value("upper")}}},
		{"mixed case", [][2]string{{string(mixed), value("mixed")}}},
		{"underscores", [][2]string{{underscored, value("underscore")}}},
		{"upper case with underscores", [][2]string{{strings.ToUpper(underscored), value("upper-underscore")}}},
		{"duplicate", [][2]string{{name, value("dup1")}, {strings.ToUpper(name), value("dup2")}}},
	}
	if lastDash > 0 {
		forms = append(forms, HeaderForm{"last dash an underscore", [][2]string{{name[:lastDash] + "_" + name[lastDash+1:], value("last")}}})
	}
	return forms
}

// SpoofedIdentityHeaders lists the headers of echo that carry a SpoofValue under a name that normalises (case, and an
// underscore for a dash) to one of the gateway's identity headers or x-service-id.
func SpoofedIdentityHeaders(echo Echo) []string {
	protected := append([]string{"x-service-id"}, IdentityHeaders...)
	var leaked []string
	for name, values := range echo.Headers {
		normal := strings.ToLower(strings.ReplaceAll(name, "_", "-"))
		for _, p := range protected {
			if normal != p {
				continue
			}
			for _, v := range values {
				if strings.Contains(v, SpoofValue) {
					leaked = append(leaked, name+": "+v)
				}
			}
		}
	}
	return leaked
}

// ReachedBackend reports whether an answer came from the backend: its echo, its metrics marker or its own 404 JSON.
func ReachedBackend(resp Response) bool {
	if _, ok := resp.Echo(); ok || strings.Contains(string(resp.Body), BackendMetricsMarker) {
		return true
	}
	var notFound struct {
		Error string `json:"error"`
		Path  string `json:"path"`
	}
	return json.Unmarshal(resp.Body, &notFound) == nil && notFound.Error == "not found" && notFound.Path != ""
}

func hexOf(b byte) string {
	const digits = "0123456789ABCDEF"
	return string([]byte{digits[b>>4], digits[b&15]})
}
