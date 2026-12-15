package testutil

import (
	"context"
	"maps"
	"net"
	"net/http"
	"slices"
	"strings"
	"testing"

	corev3 "github.com/envoyproxy/go-control-plane/envoy/config/core/v3"
	authv3 "github.com/envoyproxy/go-control-plane/envoy/service/auth/v3"
	dto "github.com/prometheus/client_model/go"
	"google.golang.org/genproto/googleapis/rpc/code"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/test/bufconn"
	"google.golang.org/protobuf/types/known/structpb"
)

// vouchedHeaders are the headers an allowed request must either get from the service or lose: the identity headers and
// x-service-id.
var vouchedHeaders = []string{"x-user-id", "x-company-id", "x-company-name", "x-company-domain", "x-user-roles", "x-service-id"}

// ServeInMemory serves srv over a bufconn listener with the real ext_authz proto and returns a client of it.
func ServeInMemory(tb testing.TB, srv authv3.AuthorizationServer) authv3.AuthorizationClient {
	tb.Helper()
	lis := bufconn.Listen(1 << 20)
	g := grpc.NewServer()
	authv3.RegisterAuthorizationServer(g, srv)
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = g.Serve(lis)
	}()
	conn, err := grpc.NewClient("passthrough:///bufnet",
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return lis.DialContext(ctx) }),
		grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		tb.Fatal(err)
	}
	tb.Cleanup(func() {
		_ = conn.Close()
		g.Stop()
		<-done
	})
	return authv3.NewAuthorizationClient(conn)
}

// HTTPRequest is an HTTP request as Envoy describes it to the service.
type HTTPRequest struct {
	Method  string
	Path    string
	Headers map[string]string
	Raw     bool // send the headers as Envoy's raw header list instead of the merged map
	// Route is the matched route's metadata; nil sends none, as for a route of the default mode.
	Route *corev3.Metadata
}

// RouteMetadata is the metadata Envoy Gateway attaches to a route of the HTTPRoute namespace/name: the annotations it
// forwards, keyed without their gateway.envoyproxy.io/ prefix; nil annotations leave the key out, as for a route
// without one.
func RouteMetadata(namespace, name string, annotations map[string]string) *corev3.Metadata {
	resource := map[string]any{"kind": "HTTPRoute", "namespace": namespace, "name": name}
	if annotations != nil {
		a := map[string]any{}
		for k, v := range annotations {
			a[k] = v
		}
		resource["annotations"] = a
	}
	s, err := structpb.NewStruct(map[string]any{"resources": []any{resource}})
	if err != nil {
		panic(err) // strings only, which NewStruct always takes
	}
	return &corev3.Metadata{FilterMetadata: map[string]*structpb.Struct{"envoy-gateway": s}}
}

// Proto is the CheckRequest Envoy sends for r.
func (r HTTPRequest) Proto() *authv3.CheckRequest {
	h := &authv3.AttributeContext_HttpRequest{Method: r.Method, Path: r.Path, Host: "api.example.test", Scheme: "https"}
	if h.Method == "" {
		h.Method = http.MethodGet
	}
	if r.Raw {
		h.HeaderMap = &corev3.HeaderMap{}
		for k, v := range r.Headers {
			for part := range strings.SplitSeq(v, "\n") {
				h.HeaderMap.Headers = append(h.HeaderMap.Headers, &corev3.HeaderValue{Key: k, RawValue: []byte(part)})
			}
		}
	} else {
		h.Headers = r.Headers
	}
	return &authv3.CheckRequest{Attributes: &authv3.AttributeContext{
		Request:              &authv3.AttributeContext_Request{Http: h},
		RouteMetadataContext: r.Route,
	}}
}

// Result is a CheckResponse read back into plain values.
type Result struct {
	Allowed       bool
	Status        int
	Body          string
	AnswerHeaders map[string]string
	Set           map[string]string
	Removed       []string
	RemoveQuery   []string
	Path          string // the :path the request goes on with; empty: unchanged
}

// Check sends r to c and reads the answer back, failing on a malformed one.
func Check(tb testing.TB, c authv3.AuthorizationClient, r HTTPRequest) Result {
	tb.Helper()
	resp, err := c.Check(tb.Context(), r.Proto())
	if err != nil {
		tb.Fatalf("Check: %v", err)
	}
	var out Result
	switch hr := resp.GetHttpResponse().(type) {
	case *authv3.CheckResponse_OkResponse:
		if resp.GetStatus().GetCode() != int32(code.Code_OK) {
			tb.Fatalf("OK response with status %v", resp.GetStatus())
		}
		out.Allowed = true
		out.Set = map[string]string{}
		for _, hv := range hr.OkResponse.GetHeaders() {
			if hv.GetAppendAction() != corev3.HeaderValueOption_OVERWRITE_IF_EXISTS_OR_ADD {
				tb.Errorf("header %s is not set with OVERWRITE_IF_EXISTS_OR_ADD", hv.GetHeader().GetKey())
			}
			if hv.GetHeader().GetKey() == ":path" {
				out.Path = hv.GetHeader().GetValue()
				continue
			}
			out.Set[hv.GetHeader().GetKey()] = hv.GetHeader().GetValue()
		}
		out.Removed = hr.OkResponse.GetHeadersToRemove()
		out.RemoveQuery = hr.OkResponse.GetQueryParametersToRemove()
		for name := range out.Set {
			if slices.Contains(out.Removed, name) {
				tb.Errorf("%s is both set and removed", name)
			}
		}
	case *authv3.CheckResponse_DeniedResponse:
		if resp.GetStatus().GetCode() == int32(code.Code_OK) {
			tb.Fatalf("denied response with an OK status")
		}
		out.Status = int(hr.DeniedResponse.GetStatus().GetCode())
		out.Body = hr.DeniedResponse.GetBody()
		out.AnswerHeaders = map[string]string{}
		for _, hv := range hr.DeniedResponse.GetHeaders() {
			out.AnswerHeaders[hv.GetHeader().GetKey()] = hv.GetHeader().GetValue()
		}
	default:
		tb.Fatalf("response without an HTTP part: %v", resp)
	}
	return out
}

// ExpectAllowed checks the identity the backend gets: exactly set, and every other vouched header removed.
func ExpectAllowed(tb testing.TB, got Result, set map[string]string) {
	tb.Helper()
	if !got.Allowed {
		tb.Fatalf("refused with %d %s, want allowed", got.Status, got.Body)
	}
	if !maps.Equal(got.Set, set) {
		tb.Errorf("headers set %v, want %v", got.Set, set)
	}
	for _, h := range vouchedHeaders {
		if _, ok := set[h]; !ok && !slices.Contains(got.Removed, h) {
			tb.Errorf("%s is neither set nor removed, so a client copy would reach the backend", h)
		}
	}
}

// ExpectRefused checks a refusal: the status, a generic JSON body without the credential, and no caching.
func ExpectRefused(tb testing.TB, got Result, status int, credential string) {
	tb.Helper()
	if got.Allowed || got.Status != status {
		tb.Fatalf("allowed %t status %d, want refused with %d", got.Allowed, got.Status, status)
	}
	if len(got.Body) > 64 || (credential != "" && strings.Contains(got.Body, credential)) {
		tb.Errorf("body %q is not a short generic message", got.Body)
	}
	lower := strings.ToLower(got.Body)
	for _, detail := range []string{"expired", "signature", "issuer", "algorithm", "revoked", "kid"} {
		if strings.Contains(lower, detail) {
			tb.Errorf("body %q names the reason", got.Body)
		}
	}
	if got.AnswerHeaders["content-type"] != "application/json" || got.AnswerHeaders["cache-control"] != "no-store" {
		tb.Errorf("answer headers %v", got.AnswerHeaders)
	}
}

// Counter reads the series of the counter name whose labels include labels; 0 when there is none.
func Counter(tb testing.TB, h http.Handler, name string, labels map[string]string) float64 {
	tb.Helper()
	for _, m := range Scrape(tb, h)[name].GetMetric() {
		if matches(m, labels) {
			return m.GetCounter().GetValue()
		}
	}
	return 0
}

func matches(m *dto.Metric, labels map[string]string) bool {
	for _, l := range m.GetLabel() {
		if want, ok := labels[l.GetName()]; ok && want != l.GetValue() {
			return false
		}
	}
	return true
}

// ExpectNoIdentityLabels fails for a label of the service's metrics that looks like a user, company or credential.
func ExpectNoIdentityLabels(tb testing.TB, h http.Handler) {
	tb.Helper()
	for _, f := range Scrape(tb, h) {
		if !strings.HasPrefix(f.GetName(), "ext_authz_") {
			continue
		}
		for _, m := range f.GetMetric() {
			for _, l := range m.GetLabel() {
				if v := l.GetValue(); strings.Contains(v, "example") || strings.Contains(v, "-key") || strings.Contains(v, ".") {
					tb.Errorf("%s has label %s=%q, which looks like a user, company or credential", f.GetName(), l.GetName(), l.GetValue())
				}
			}
		}
	}
}

// Bearer is an Authorization header with token.
func Bearer(token string) map[string]string {
	return map[string]string{"authorization": "Bearer " + token}
}

// With returns a copy of base with the name and value pairs of kv set.
func With(base map[string]string, kv ...string) map[string]string {
	out := map[string]string{}
	maps.Copy(out, base)
	for i := 0; i+1 < len(kv); i += 2 {
		out[kv[i]] = kv[i+1]
	}
	return out
}

// SpoofAll returns base with a client copy of every vouched header.
func SpoofAll(base map[string]string) map[string]string {
	return With(base, "x-user-id", "spoofed", "x-company-id", "spoofed", "x-company-name", "spoofed",
		"x-company-domain", "spoofed", "x-user-roles", "spoofed", "x-service-id", "spoofed")
}
