package authz

import (
	"net/url"
	"regexp"
	"strings"

	corev3 "github.com/envoyproxy/go-control-plane/envoy/config/core/v3"
	authv3 "github.com/envoyproxy/go-control-plane/envoy/service/auth/v3"
)

// Request is the part of a CheckRequest a decision reads.
type Request struct {
	method  string
	target  string // the request target as sent: path and query, not decoded
	path    string // without the query, not decoded
	query   map[string][]string
	headers map[string][]string // lower-case names
	route   *corev3.Metadata    // the matched route's metadata, as Envoy sends it
}

// parseRequest reads the HTTP attributes, from the merged header map or, when Envoy sends raw headers, from the list.
func parseRequest(in *authv3.CheckRequest) Request {
	h := in.GetAttributes().GetRequest().GetHttp()
	r := Request{method: h.GetMethod(), headers: map[string][]string{}, route: in.GetAttributes().GetRouteMetadataContext()}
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
	r.target = h.GetPath()
	r.path, r.query = splitPath(r.target)
	return r
}

// RouteMetadata is the metadata of the route the request matched, nil when Envoy sent none. The proxy sets it from its
// own configuration, never from the request, but a parser still treats its shape as unchecked.
func (r Request) RouteMetadata() *corev3.Metadata { return r.route }

// Method is the HTTP method.
func (r Request) Method() string { return r.method }

// Path is the request path without the query, not decoded.
func (r Request) Path() string { return r.path }

// Query returns the decoded values of the query parameter name and whether the request has it.
func (r Request) Query(name string) ([]string, bool) {
	v, ok := r.query[name]
	return v, ok
}

// Header returns every value of name, a lower-case header name.
func (r Request) Header(name string) []string { return r.headers[name] }

// Single returns the value of name when the request has exactly one non-empty value without a comma, which a joined
// duplicate would have.
func (r Request) Single(name string) (string, bool) {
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

// parseQuery decodes a query string leniently: a malformed escape keeps the raw text instead of dropping the parameter,
// so a credential in it is still counted.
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

// WithoutQueryParam returns the request target without every query parameter named name, and whether it had one. The
// path and the other parameters keep their bytes and order, and a query left empty loses its `?`.
func (r Request) WithoutQueryParam(name string) (string, bool) {
	return removeQueryParam(r.target, name)
}

// removeQueryParam cuts the pairs whose decoded name is name out of the raw query, so what stays is not decoded and
// encoded again; the name is matched as parseQuery decodes it, which is how the backend reads it.
func removeQueryParam(target, name string) (string, bool) {
	base, rest, hasQuery := strings.Cut(target, "?")
	if !hasQuery {
		return target, false
	}
	query, fragment, hasFragment := strings.Cut(rest, "#")
	var kept []string
	removed := false
	for pair := range strings.SplitSeq(query, "&") {
		key, _, _ := strings.Cut(pair, "=")
		if pair != "" && unescape(key) == name {
			removed = true
			continue
		}
		kept = append(kept, pair)
	}
	if !removed {
		return target, false
	}
	out := base
	if left := strings.Join(kept, "&"); left != "" {
		out += "?" + left
	}
	if hasFragment {
		out += "#" + fragment
	}
	return out, true
}

func unescape(s string) string {
	if v, err := url.QueryUnescape(s); err == nil {
		return v
	}
	return s
}

// bearerPattern reads the Authorization header: optional spaces, the scheme with its first letter in either case, the
// credential.
var bearerPattern = regexp.MustCompile(`^\s*[Bb]earer\s+(.+)$`)

// Credentials collects the distinct non-empty credentials of the query parameter param and the Authorization header.
// The same credential sent twice counts once; two different ones make the request ambiguous.
func (r Request) Credentials(param string) []string {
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
	for _, v := range r.Header("authorization") {
		if m := bearerPattern.FindStringSubmatch(v); m != nil {
			add(strings.TrimRight(m[1], " \t"))
		}
	}
	return out
}

// HasToken reports whether a comma-separated header has token, ignoring case and spaces.
func (r Request) HasToken(name, token string) bool {
	for _, v := range r.Header(name) {
		for part := range strings.SplitSeq(v, ",") {
			if strings.EqualFold(strings.TrimSpace(part), token) {
				return true
			}
		}
	}
	return false
}

// HeaderSafe reports whether s can be sent as a header value: no control characters other than tab.
func HeaderSafe(s string) bool {
	for i := range len(s) {
		if (s[i] < 0x20 && s[i] != '\t') || s[i] == 0x7f {
			return false
		}
	}
	return true
}
