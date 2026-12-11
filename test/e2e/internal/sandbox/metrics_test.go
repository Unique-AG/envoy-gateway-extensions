package sandbox

import (
	"strings"
	"testing"

	"k8s.io/client-go/kubernetes/fake"
)

func TestParseMetricsAndRise(t *testing.T) {
	t.Parallel()
	before := ParseMetrics(strings.NewReader(`# HELP kong_http_requests_total HTTP status codes
# TYPE kong_http_requests_total counter
kong_http_requests_total{service="apps.sandbox-echo.8080",route="apps.sandbox-echo-default.0.0",code="200"} 4
unique_jwt_auth_security_warnings_total{reason="malformed_jwt"} 1
kong_nginx_connections_total{state="active"} 3 1700000000000
`))
	after := ParseMetrics(strings.NewReader(`kong_http_requests_total{service="apps.sandbox-echo.8080",route="apps.sandbox-echo-default.0.0",code="200"} 24
unique_jwt_auth_security_warnings_total{reason="malformed_jwt"} 21
unique_jwt_auth_security_warnings_total{reason="token_expired"} 2
kong_nginx_connections_total{state="active"} 1
broken line
`))
	if got := after[`kong_nginx_connections_total{state="active"}`]; got != 1 {
		t.Fatalf("value with timestamp: %v", got)
	}
	route := after.Rise(before, func(s string) bool { return strings.Contains(s, "sandbox-echo") })
	if route != 20 {
		t.Errorf("route rise %v, want 20", route)
	}
	security := after.Rise(before, func(s string) bool { return strings.Contains(s, "security") })
	if security != 20 {
		t.Errorf("security rise %v, want 20", security)
	}
	if down := after.Rise(before, func(s string) bool { return strings.HasPrefix(s, "kong_nginx") }); down != 0 {
		t.Errorf("a falling gauge counts as a rise: %v", down)
	}
}

func TestParseSeries(t *testing.T) {
	t.Parallel()
	cases := map[string]struct {
		series, name string
		labels       map[string]string
	}{
		"no labels":       {`up`, "up", map[string]string{}},
		"labels":          {`kong_http_requests_total{service="a.b",code="200"}`, "kong_http_requests_total", map[string]string{"service": "a.b", "code": "200"}},
		"escaped quote":   {`m{path="/a\"b,c",x="1"}`, "m", map[string]string{"path": `/a"b,c`, "x": "1"}},
		"empty value":     {`m{consumer=""}`, "m", map[string]string{"consumer": ""}},
		"unterminated":    {`m{a="1",b="2`, "m", map[string]string{"a": "1", "b": "2"}},
		"no closing pair": {`m{a}`, "m", map[string]string{}},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			gotName, got := ParseSeries(tc.series)
			if gotName != tc.name || len(got) != len(tc.labels) {
				t.Fatalf("got %q %v, want %q %v", gotName, got, tc.name, tc.labels)
			}
			for k, v := range tc.labels {
				if got[k] != v {
					t.Errorf("label %s = %q, want %q", k, got[k], v)
				}
			}
		})
	}
}

func TestPodScraperFailsWithoutPods(t *testing.T) {
	t.Parallel()
	_, err := NewPodScraper(fake.NewClientset(), "system", "app=none", 9090, "/metrics").Scrape(t.Context())
	if err == nil || !strings.Contains(err.Error(), "no pod matches app=none in system") {
		t.Fatalf("got %v", err)
	}
}
