package authz

import (
	"net/http"
	"strconv"
	"strings"
	"testing"

	authv3 "github.com/envoyproxy/go-control-plane/envoy/service/auth/v3"

	"github.com/Unique-AG/envoy-gateway-extensions/services/envoy-gateway-ext-authz/internal/testutil"
	"github.com/Unique-AG/envoy-gateway-extensions/services/envoy-gateway-ext-authz/internal/testutil/fakes"
)

type benchRequest struct {
	name string
	in   *authv3.CheckRequest
}

// benchRequests are CheckRequests as Envoy sends them: a browser call with a signed token, the same as a raw header
// list, and one near the proxy's header limit with a large cookie and many headers.
func benchRequests(b *testing.B) []benchRequest {
	b.Helper()
	token := fakes.Sign(b, "RS256", fakes.NewSigner(b, "RS256"), "key-1", fakes.Claims("user-1"))
	typical := map[string]string{
		"authorization":            "Bearer " + token,
		"accept":                   "application/json",
		"accept-encoding":          "gzip, deflate, br",
		"accept-language":          "en-GB,en;q=0.9",
		"content-type":             "application/json",
		"origin":                   "https://app.example.test",
		"referer":                  "https://app.example.test/chat",
		"user-agent":               "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko)",
		"x-forwarded-for":          "203.0.113.7",
		"x-forwarded-proto":        "https",
		"x-request-id":             "6f1c3c2e-6d8b-4a59-9d4e-0d6a2b1f5c11",
		"x-envoy-external-address": "203.0.113.7",
	}
	large := testutil.With(typical, "cookie", strings.Repeat("c", 64<<10))
	for i := range 100 {
		large["x-extra-"+strconv.Itoa(i)] = strings.Repeat("v", 256)
	}
	path := "/example-api/graphql?operation=chat&token=" + token
	return []benchRequest{
		{"typical", testutil.HTTPRequest{Method: http.MethodPost, Path: path, Headers: typical}.Proto()},
		{"typical_raw", testutil.HTTPRequest{Method: http.MethodPost, Path: path, Headers: typical, Raw: true}.Proto()},
		{"large", testutil.HTTPRequest{Method: http.MethodPost, Path: path, Headers: large}.Proto()},
	}
}

func BenchmarkParseRequest(b *testing.B) {
	for _, c := range benchRequests(b) {
		b.Run(c.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				_ = parseRequest(c.in)
			}
		})
	}
}

func BenchmarkCredentials(b *testing.B) {
	for _, c := range benchRequests(b) {
		r := parseRequest(c.in)
		if got := r.Credentials("token"); len(got) != 1 {
			b.Fatalf("%s: %d credentials, want the token once", c.name, len(got))
		}
		b.Run(c.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				_ = r.Credentials("token")
			}
		})
	}
}
