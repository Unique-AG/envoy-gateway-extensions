package authz

import (
	"net/url"
	"regexp"
	"strings"

	authv3 "github.com/envoyproxy/go-control-plane/envoy/service/auth/v3"
)

// request is the part of a CheckRequest a decision reads.
type request struct {
	method  string
	path    string // without the query, not decoded
	query   map[string][]string
	headers map[string][]string // lower-case names
}

// parseRequest reads the HTTP attributes, from the merged header map or, when Envoy sends raw headers, from the list.
func parseRequest(in *authv3.CheckRequest) request {
	h := in.GetAttributes().GetRequest().GetHttp()
	r := request{method: h.GetMethod(), headers: map[string][]string{}}
	for name, value := range h.GetHeaders() {
		r.headers[strings.ToLower(name)] = append(r.headers[strings.ToLower(name)], value)
	}
	for _, hv := range h.GetHeaderMap().GetHeaders() {
		value := hv.GetValue()
		if raw := hv.GetRawValue(); len(raw) > 0 {
			value = string(raw)
		}
		name := strings.ToLower(hv.GetKey())
		r.headers[name] = append(r.headers[name], value)
	}
	r.path, r.query = splitPath(h.GetPath())
	return r
}

// header returns every value of name.
func (r request) header(name string) []string { return r.headers[name] }

// single returns the value of name when the request has exactly one non-empty value without a comma, which a joined
// duplicate would have.
func (r request) single(name string) (string, bool) {
	v := r.headers[name]
	if len(v) != 1 || v[0] == "" || strings.Contains(v[0], ",") {
		return "", false
	}
	return v[0], true
}

// splitPath separates the request target into the path and its decoded query parameters.
func splitPath(target string) (string, map[string][]string) {
	path, rawQuery, _ := strings.Cut(target, "?")
	path, _, _ = strings.Cut(path, "#")
	rawQuery, _, _ = strings.Cut(rawQuery, "#")
	return path, parseQuery(rawQuery)
}

// parseQuery decodes a query string leniently, like the Kong plugins: a malformed escape keeps the raw text instead of
// dropping the parameter, so a credential in it is still counted.
func parseQuery(raw string) map[string][]string {
	out := map[string][]string{}
	for pair := range strings.SplitSeq(raw, "&") {
		if pair == "" {
			continue
		}
		key, value, _ := strings.Cut(pair, "=")
		key, value = unescape(key), unescape(value)
		out[key] = append(out[key], value)
	}
	return out
}

func unescape(s string) string {
	if v, err := url.QueryUnescape(s); err == nil {
		return v
	}
	return s
}

// bearerPattern is the Kong plugins' header pattern: optional spaces, the scheme in either case, the credential.
var bearerPattern = regexp.MustCompile(`^\s*[Bb]earer\s+(.+)$`)

// credentials collects the distinct non-empty credentials of the query parameter param and the Authorization header.
// The same credential sent twice counts once; two different ones make the request ambiguous.
func (r request) credentials(param string) []string {
	seen := map[string]bool{}
	var out []string
	add := func(c string) {
		if c != "" && !seen[c] {
			seen[c] = true
			out = append(out, c)
		}
	}
	for _, v := range r.query[param] {
		add(v)
	}
	for _, v := range r.header("authorization") {
		if m := bearerPattern.FindStringSubmatch(v); m != nil {
			add(strings.TrimRight(m[1], " \t"))
		}
	}
	return out
}

// hasToken reports whether a comma-separated header has token, ignoring case and spaces.
func (r request) hasToken(name, token string) bool {
	for _, v := range r.header(name) {
		for part := range strings.SplitSeq(v, ",") {
			if strings.EqualFold(strings.TrimSpace(part), token) {
				return true
			}
		}
	}
	return false
}

// headerSafe reports whether s can be sent as a header value: no control characters other than tab.
func headerSafe(s string) bool {
	for i := range len(s) {
		if (s[i] < 0x20 && s[i] != '\t') || s[i] == 0x7f {
			return false
		}
	}
	return true
}
