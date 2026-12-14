package testutil

import (
	"context"
	"net/http"
	"testing"

	corev3 "github.com/envoyproxy/go-control-plane/envoy/config/core/v3"
	authv3 "github.com/envoyproxy/go-control-plane/envoy/service/auth/v3"
	typev3 "github.com/envoyproxy/go-control-plane/envoy/type/v3"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"google.golang.org/genproto/googleapis/rpc/code"
	"google.golang.org/genproto/googleapis/rpc/status"
)

// echoServer allows a request with a bearer header, setting its user, and refuses any other with 401.
type echoServer struct {
	authv3.UnimplementedAuthorizationServer
}

func (echoServer) Check(_ context.Context, in *authv3.CheckRequest) (*authv3.CheckResponse, error) {
	h := in.GetAttributes().GetRequest().GetHttp()
	user := h.GetHeaders()["authorization"]
	for _, hv := range h.GetHeaderMap().GetHeaders() {
		user = string(hv.GetRawValue())
	}
	if user == "" {
		return &authv3.CheckResponse{
			Status: &status.Status{Code: int32(code.Code_UNAUTHENTICATED)},
			HttpResponse: &authv3.CheckResponse_DeniedResponse{DeniedResponse: &authv3.DeniedHttpResponse{
				Status: &typev3.HttpStatus{Code: http.StatusUnauthorized},
				Headers: []*corev3.HeaderValueOption{
					{Header: &corev3.HeaderValue{Key: "content-type", Value: "application/json"}},
					{Header: &corev3.HeaderValue{Key: "cache-control", Value: "no-store"}},
				},
				Body: `{"message":"Unauthorized"}`,
			}},
		}, nil
	}
	ok := &authv3.OkHttpResponse{
		HeadersToRemove:         []string{"x-company-id", "x-company-name", "x-company-domain", "x-user-roles", "x-service-id"},
		QueryParametersToRemove: []string{"ticket"},
		Headers: []*corev3.HeaderValueOption{{
			Header:       &corev3.HeaderValue{Key: "x-user-id", Value: user},
			AppendAction: corev3.HeaderValueOption_OVERWRITE_IF_EXISTS_OR_ADD,
		}},
	}
	return &authv3.CheckResponse{
		Status:       &status.Status{Code: int32(code.Code_OK)},
		HttpResponse: &authv3.CheckResponse_OkResponse{OkResponse: ok},
	}, nil
}

func TestCheck(t *testing.T) {
	t.Parallel()
	c := ServeInMemory(t, echoServer{})
	cases := []struct {
		name string
		r    HTTPRequest
		user string
	}{
		{"merged headers", HTTPRequest{Path: "/x", Headers: SpoofAll(Bearer("t"))}, "Bearer t"},
		{"raw header list", HTTPRequest{Method: http.MethodPost, Path: "/x", Headers: With(nil, "authorization", "raw"), Raw: true}, "raw"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := Check(t, c, tc.r)
			ExpectAllowed(t, got, map[string]string{"x-user-id": tc.user})
			if len(got.RemoveQuery) != 1 || got.RemoveQuery[0] != "ticket" {
				t.Errorf("query parameters removed %v, want [ticket]", got.RemoveQuery)
			}
		})
	}
	t.Run("refused", func(t *testing.T) {
		t.Parallel()
		ExpectRefused(t, Check(t, c, HTTPRequest{Path: "/x"}), http.StatusUnauthorized, "")
	})
}

func TestCounter(t *testing.T) {
	t.Parallel()
	reg := prometheus.NewRegistry()
	c := prometheus.NewCounterVec(prometheus.CounterOpts{Name: "ext_authz_counted_total", Help: "Counted."}, []string{"mode"})
	reg.MustRegister(c)
	c.WithLabelValues("jwt").Add(3)
	h := promhttp.HandlerFor(reg, promhttp.HandlerOpts{})
	if got := Counter(t, h, "ext_authz_counted_total", map[string]string{"mode": "jwt"}); got != 3 {
		t.Errorf("mode=jwt = %v, want 3", got)
	}
	if got := Counter(t, h, "ext_authz_counted_total", map[string]string{"mode": "api_key"}); got != 0 {
		t.Errorf("mode=api_key = %v, want 0", got)
	}
	ExpectNoIdentityLabels(t, h)
}
