package sandbox

import (
	"strings"
	"testing"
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
