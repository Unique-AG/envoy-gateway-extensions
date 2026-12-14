package authz

import (
	"context"
	"io"
	"log/slog"
	"net"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	corev3 "github.com/envoyproxy/go-control-plane/envoy/config/core/v3"
	authv3 "github.com/envoyproxy/go-control-plane/envoy/service/auth/v3"
	"github.com/golang-jwt/jwt/v5"
	dto "github.com/prometheus/client_model/go"
	"google.golang.org/genproto/googleapis/rpc/code"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/test/bufconn"

	"github.com/Unique-AG/envoy-gateway-extensions/services/envoy-gateway-ext-authz/internal/apprepo"
	"github.com/Unique-AG/envoy-gateway-extensions/services/envoy-gateway-ext-authz/internal/keyset"
	"github.com/Unique-AG/envoy-gateway-extensions/services/envoy-gateway-ext-authz/internal/metrics"
	"github.com/Unique-AG/envoy-gateway-extensions/services/envoy-gateway-ext-authz/internal/testutil"
	"github.com/Unique-AG/envoy-gateway-extensions/services/envoy-gateway-ext-authz/internal/testutil/fakes"
	"github.com/Unique-AG/envoy-gateway-extensions/services/envoy-gateway-ext-authz/internal/ticket"
)

const (
	allowedOrigin = "https://app.example.test"
	mintPath      = "/example-api/auth/ticket"
	graphQLPath   = "/example-api/graphql"
	echoPath      = "/example-api/echo/t"
	versionedPath = "/public/example-api/echo/t"
)

var recordSecret = []byte("record-secret-of-the-tests")

// fakeEnv runs both real servers, JWT and API key, behind in-memory gRPC, with fakes for the identity provider, the
// app repository and the ticket store.
type fakeEnv struct {
	idp     *fakes.IdP
	repo    *fakes.AppRepo
	store   *fakes.Store
	metrics *metrics.Metrics
	jwt     authv3.AuthorizationClient
	apiKey  authv3.AuthorizationClient
}

type fakeEnvOption func(*fakeEnvConfig)

type fakeEnvConfig struct {
	noTickets bool
	noRepo    bool
	nilVerify bool
	noProject bool
	claims    Claims
}

func withoutTickets(c *fakeEnvConfig)       { c.noTickets = true }
func withoutAppRepository(c *fakeEnvConfig) { c.noRepo = true }
func withoutVerifier(c *fakeEnvConfig)      { c.nilVerify = true }
func withoutProject(c *fakeEnvConfig)       { c.noProject = true }

func withClaims(names Claims) fakeEnvOption { return func(c *fakeEnvConfig) { c.claims = names } }

func newFakeEnv(t *testing.T, opts ...fakeEnvOption) *fakeEnv {
	t.Helper()
	var hc fakeEnvConfig
	for _, o := range opts {
		o(&hc)
	}
	h := &fakeEnv{idp: fakes.NewIdP(t), repo: fakes.NewAppRepo(t), store: fakes.NewStore(nil), metrics: metrics.New()}
	common := Common{Metrics: h.metrics, Log: slog.New(slog.NewTextHandler(io.Discard, nil)), DependencyTimeout: 300 * time.Millisecond}
	jwtOpts := JWTOptions{Common: common, ProjectID: fakes.ProjectID, Claims: hc.claims}
	if hc.noProject {
		jwtOpts.ProjectID = ""
	}
	if !hc.nilVerify {
		jwtOpts.Verifier = keyset.New(keyset.Config{
			AllowPlaintext: true, Issuer: fakes.Issuer, URL: h.idp.KeySetURL(), HostHeader: fakes.PublicHost,
			RefetchGrace: 10 * time.Second, Timeout: common.DependencyTimeout, Client: &http.Client{},
		})
	}
	if !hc.noTickets {
		jwtOpts.Tickets = &Tickets{
			Service:            ticket.New(ticket.Config{Secret: recordSecret, TTL: 20 * time.Second, KeyPrefix: "ws_ticket:"}, h.store),
			MintPathSuffix:     "/auth/ticket",
			RedeemPaths:        []string{"/browser-bridge/ws"},
			RedeemPathSuffixes: []string{"/graphql"},
			AllowedOrigins:     []string{allowedOrigin},
		}
	}
	apiOpts := APIKeyOptions{Common: common}
	if !hc.noRepo {
		c, err := apprepo.New(h.repo.URL(), "", common.DependencyTimeout, &http.Client{}, true)
		if err != nil {
			t.Fatal(err)
		}
		apiOpts.Client = c
	}
	h.jwt = serveInMemory(t, NewJWT(jwtOpts))
	h.apiKey = serveInMemory(t, NewAPIKey(apiOpts))
	return h
}

// serveInMemory serves srv over a bufconn listener with the real ext_authz proto and returns a client of it.
func serveInMemory(t *testing.T, srv authv3.AuthorizationServer) authv3.AuthorizationClient {
	t.Helper()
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
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = conn.Close()
		g.Stop()
		<-done
	})
	return authv3.NewAuthorizationClient(conn)
}

// req is an HTTP request as Envoy describes it to the service.
type req struct {
	method  string
	path    string
	headers map[string]string
	raw     bool // send the headers as Envoy's raw header list instead of the merged map
}

func (r req) proto() *authv3.CheckRequest {
	h := &authv3.AttributeContext_HttpRequest{Method: r.method, Path: r.path, Host: "api.example.test", Scheme: "https"}
	if h.Method == "" {
		h.Method = http.MethodGet
	}
	if r.raw {
		h.HeaderMap = &corev3.HeaderMap{}
		for k, v := range r.headers {
			for part := range strings.SplitSeq(v, "\n") {
				h.HeaderMap.Headers = append(h.HeaderMap.Headers, &corev3.HeaderValue{Key: k, RawValue: []byte(part)})
			}
		}
	} else {
		h.Headers = r.headers
	}
	return &authv3.CheckRequest{Attributes: &authv3.AttributeContext{Request: &authv3.AttributeContext_Request{Http: h}}}
}

// result is a CheckResponse read back into plain values.
type result struct {
	allowed     bool
	status      int
	body        string
	answerHdrs  map[string]string
	set         map[string]string
	removed     []string
	removeQuery []string
}

func check(t *testing.T, c authv3.AuthorizationClient, r req) result {
	t.Helper()
	resp, err := c.Check(t.Context(), r.proto())
	if err != nil {
		t.Fatalf("Check: %v", err)
	}
	var out result
	switch hr := resp.GetHttpResponse().(type) {
	case *authv3.CheckResponse_OkResponse:
		if resp.GetStatus().GetCode() != int32(code.Code_OK) {
			t.Fatalf("OK response with status %v", resp.GetStatus())
		}
		out.allowed = true
		out.set = map[string]string{}
		for _, hv := range hr.OkResponse.GetHeaders() {
			if hv.GetAppendAction() != corev3.HeaderValueOption_OVERWRITE_IF_EXISTS_OR_ADD {
				t.Errorf("header %s is not set with OVERWRITE_IF_EXISTS_OR_ADD", hv.GetHeader().GetKey())
			}
			out.set[hv.GetHeader().GetKey()] = hv.GetHeader().GetValue()
		}
		out.removed = hr.OkResponse.GetHeadersToRemove()
		out.removeQuery = hr.OkResponse.GetQueryParametersToRemove()
		for name := range out.set {
			if slices.Contains(out.removed, name) {
				t.Errorf("%s is both set and removed", name)
			}
		}
	case *authv3.CheckResponse_DeniedResponse:
		if resp.GetStatus().GetCode() == int32(code.Code_OK) {
			t.Fatalf("denied response with an OK status")
		}
		out.status = int(hr.DeniedResponse.GetStatus().GetCode())
		out.body = hr.DeniedResponse.GetBody()
		out.answerHdrs = map[string]string{}
		for _, hv := range hr.DeniedResponse.GetHeaders() {
			out.answerHdrs[hv.GetHeader().GetKey()] = hv.GetHeader().GetValue()
		}
	default:
		t.Fatalf("response without an HTTP part: %v", resp)
	}
	return out
}

// counter reads one series of a counter from the metrics.
func (h *fakeEnv) counter(t *testing.T, name string, labels map[string]string) float64 {
	t.Helper()
	for _, m := range testutil.Scrape(t, h.metrics.Handler())[name].GetMetric() {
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

func bearer(token string) map[string]string {
	return map[string]string{"authorization": "Bearer " + token}
}

func with(base map[string]string, kv ...string) map[string]string {
	out := map[string]string{}
	for k, v := range base {
		out[k] = v
	}
	for i := 0; i+1 < len(kv); i += 2 {
		out[kv[i]] = kv[i+1]
	}
	return out
}

func claimsWith(sub string, change func(jwt.MapClaims)) jwt.MapClaims {
	c := fakes.Claims(sub)
	if change != nil {
		change(c)
	}
	return c
}

func spoofAll(base map[string]string) map[string]string {
	return with(base, "x-user-id", "spoofed", "x-company-id", "spoofed", "x-company-name", "spoofed",
		"x-company-domain", "spoofed", "x-user-roles", "spoofed", "x-service-id", "spoofed")
}
