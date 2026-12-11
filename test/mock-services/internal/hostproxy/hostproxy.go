// Package hostproxy is a reverse proxy that tells its upstream the host the browser dialled, port included. A gateway
// that forwards the host without the port breaks an upstream that compares it with the browser's Origin, as the login
// page of the identity provider does for its form submissions. It also sets the public host header of that provider.
package hostproxy

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httputil"
	"net/url"

	"github.com/Unique-AG/envoy-gateway-extensions/test/mock-services/internal/httpjson"
)

// New proxies every request except /healthz to target (an http URL without path). The upstream sees the request's own
// Host, with its port, as Host, X-Forwarded-Host and X-Zitadel-Public-Host; the scheme the gateway reported stays in X-Forwarded-Proto.
func New(target string) (http.Handler, error) {
	u, err := url.Parse(target)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil || (u.Path != "" && u.Path != "/") ||
		u.RawQuery != "" || u.Fragment != "" {
		return nil, fmt.Errorf("target must be an http(s) URL without path, got %q", target)
	}
	if u.Hostname() == "" {
		return nil, errors.New("target has no host")
	}
	proxy := &httputil.ReverseProxy{
		Rewrite: func(r *httputil.ProxyRequest) {
			r.SetURL(u)
			// SetURL points Host at the target; the upstream compares it with the Origin of the browser.
			r.Out.Host = r.In.Host
			r.Out.Header.Set("X-Forwarded-Host", r.In.Host)
			r.Out.Header.Set("X-Zitadel-Public-Host", r.In.Host)
			if proto := r.In.Header.Get("X-Forwarded-Proto"); proto != "" {
				r.Out.Header.Set("X-Forwarded-Proto", proto)
			}
		},
		// Streamed React answers must not wait for a full buffer.
		FlushInterval: -1,
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", httpjson.Healthz)
	mux.Handle("/", proxy)
	return mux, nil
}
