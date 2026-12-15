package routemode

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"time"

	corev3 "github.com/envoyproxy/go-control-plane/envoy/config/core/v3"
	authv3 "github.com/envoyproxy/go-control-plane/envoy/service/auth/v3"
	"google.golang.org/protobuf/types/known/structpb"

	"github.com/Unique-AG/envoy-gateway-extensions/services/envoy-gateway-ext-authz/internal/authz"
	"github.com/Unique-AG/envoy-gateway-extensions/services/envoy-gateway-ext-authz/internal/metrics"
	"github.com/Unique-AG/envoy-gateway-extensions/services/envoy-gateway-ext-authz/internal/testutil"
)

const (
	jwtTimeout    = 2 * time.Second
	apiKeyTimeout = 3 * time.Second
)

// marker stands in for a credential-checking mode: it lets every request through with its own name as the user, so a
// test sees which mode decided, and records the time the Check had left.
type marker struct {
	user string
	left chan time.Duration
}

func (m marker) Decide(ctx context.Context, _ authz.Request) authz.Decision {
	deadline, _ := ctx.Deadline()
	m.left <- time.Until(deadline)
	return authz.AllowWith(map[string]string{"x-user-id": m.user}, metrics.OutcomeAllowed)
}

type fixture struct {
	client          authv3.AuthorizationClient
	metrics         *metrics.Metrics
	jwtLeft, apiKey chan time.Duration
}

func newFixture(t *testing.T, grants map[string][]string) fixture {
	t.Helper()
	f := fixture{metrics: metrics.New(), jwtLeft: make(chan time.Duration, 1), apiKey: make(chan time.Duration, 1)}
	r, err := New(Options{
		JWT:    Mode{Decider: marker{"jwt-mode", f.jwtLeft}, Timeout: jwtTimeout},
		APIKey: Mode{Decider: marker{"api-key-mode", f.apiKey}, Timeout: apiKeyTimeout},
		Grants: grants,
	})
	if err != nil {
		t.Fatal(err)
	}
	common := authz.Common{Metrics: f.metrics, Log: slog.New(slog.NewTextHandler(io.Discard, nil)), DependencyTimeout: time.Second}
	f.client = testutil.ServeInMemory(t, authz.NewRouterServer(common, r))
	return f
}

// metadata builds route metadata from the filter metadata of the envoy-gateway namespace, written as a Go value of
// the types structpb takes.
func metadata(eg map[string]any) *corev3.Metadata {
	s, err := structpb.NewStruct(eg)
	if err != nil {
		panic(err)
	}
	return &corev3.Metadata{FilterMetadata: map[string]*structpb.Struct{MetadataNamespace: s}}
}

func annotated(value string) map[string]string { return map[string]string{AnnotationKey: value} }

// resource is the filter metadata of one HTTPRoute apps/r with fields changed; a nil value removes the field.
func resource(fields map[string]any) map[string]any {
	r := map[string]any{"kind": "HTTPRoute", "namespace": "apps", "name": "r"}
	for k, v := range fields {
		if v == nil {
			delete(r, k)
			continue
		}
		r[k] = v
	}
	return map[string]any{"resources": []any{r}}
}

func TestRoute(t *testing.T) {
	t.Parallel()
	grants := map[string][]string{"apps": {APIKey, Public, Blocked}, "idp": {Public}}
	type want struct {
		user   string // the mode that decided; empty: no identity, or refused
		mode   string // metrics label
		reason string // empty: allowed
	}
	jwtMode := want{user: "jwt-mode", mode: authz.ModeJWT}
	apiKeyMode := want{user: "api-key-mode", mode: authz.ModeAPIKey}
	refused := func(mode, reason string) want { return want{mode: mode, reason: reason} }
	invalidMetadata := refused(authz.ModeInvalid, ReasonInvalidMetadata)
	invalidMode := refused(authz.ModeInvalid, ReasonInvalidMode)
	route := func(namespace string, annotations map[string]string) *corev3.Metadata {
		return testutil.RouteMetadata(namespace, "r", annotations)
	}
	withPolicies := resource(map[string]any{"sectionName": "rule-one", "annotations": map[string]any{AnnotationKey: APIKey}})
	withPolicies["policies"] = []any{map[string]any{"kind": "BackendTrafficPolicy", "name": "p", "namespace": "system"}}
	one := map[string]any{"kind": "HTTPRoute", "namespace": "apps", "name": "r"}
	cases := []struct {
		name  string
		route *corev3.Metadata
		want  want
	}{
		{"no route metadata", nil, jwtMode},
		{"metadata of another filter only", &corev3.Metadata{FilterMetadata: map[string]*structpb.Struct{"other": {}}}, jwtMode},
		{"route without annotations", route("apps", nil), jwtMode},
		{"route with other annotations only", route("apps", map[string]string{"owning-gateway-name": "g"}), jwtMode},
		{"key in another case", route("apps", map[string]string{"UNIQUE-AUTH": "public"}), jwtMode},
		{"jwt named", route("other", annotated(JWT)), jwtMode},
		{"api-key granted", route("apps", annotated(APIKey)), apiKeyMode},
		{"public granted", route("idp", annotated(Public)), want{mode: authz.ModePublic}},
		{"blocked granted", route("apps", annotated(Blocked)), refused(authz.ModeBlocked, ReasonBlocked)},
		{"api-key not granted", route("idp", annotated(APIKey)), refused(authz.ModeAPIKey, ReasonNotGranted)},
		{"public in a namespace without grants", route("team", annotated(Public)), refused(authz.ModePublic, ReasonNotGranted)},
		{"blocked not granted", route("idp", annotated(Blocked)), refused(authz.ModeBlocked, ReasonNotGranted)},
		{"misspelt", route("apps", annotated("pubic")), invalidMode},
		{"upper case", route("apps", annotated("Public")), invalidMode},
		{"blank around the value", route("apps", annotated(" public")), invalidMode},
		{"empty value", route("apps", annotated("")), invalidMode},
		{"the renamed value none", route("apps", annotated("none")), invalidMode},
		{"value not a string", metadata(resource(map[string]any{"annotations": map[string]any{AnnotationKey: true}})), invalidMode},
		{"annotations not an object", metadata(resource(map[string]any{"annotations": "unique-auth=public"})), invalidMetadata},
		{"two routes", metadata(map[string]any{"resources": []any{one, one}}), invalidMetadata},
		{"no route", metadata(map[string]any{"resources": []any{}}), invalidMetadata},
		{"no resources key", metadata(map[string]any{"policies": []any{map[string]any{"kind": "BackendTrafficPolicy"}}}), invalidMetadata},
		{"resources not a list", metadata(map[string]any{"resources": "r"}), invalidMetadata},
		{"route not an object", metadata(map[string]any{"resources": []any{"r"}}), invalidMetadata},
		{"no namespace", metadata(resource(map[string]any{"namespace": nil})), invalidMetadata},
		{"empty namespace", metadata(resource(map[string]any{"namespace": ""})), invalidMetadata},
		{"namespace not a string", metadata(resource(map[string]any{"namespace": 1.0})), invalidMetadata},
		{"no name", metadata(resource(map[string]any{"name": nil})), invalidMetadata},
		{"another kind", metadata(resource(map[string]any{"kind": "TLSRoute"})), invalidMetadata},
		{"GRPCRoute", metadata(resource(map[string]any{"kind": "GRPCRoute", "annotations": map[string]any{AnnotationKey: APIKey}})), apiKeyMode},
		{"policies next to the route", metadata(withPolicies), apiKeyMode},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, grants)
			got := testutil.Check(t, f.client, testutil.HTTPRequest{Path: "/x", Headers: testutil.SpoofAll(testutil.Bearer("t")), Route: c.route})
			switch {
			case c.want.reason != "":
				testutil.ExpectRefused(t, got, http.StatusForbidden, "")
				if got.Body != `{"message":"Forbidden"}` {
					t.Errorf("body %s, want the fixed 403 body", got.Body)
				}
			case c.want.user == "":
				// A public route has no identity: every client copy of the identity headers is removed.
				testutil.ExpectAllowed(t, got, map[string]string{})
			default:
				testutil.ExpectAllowed(t, got, map[string]string{"x-user-id": c.want.user})
			}
			outcome := metrics.OutcomeAllowed
			if c.want.reason != "" {
				outcome = metrics.OutcomeDenied
			}
			labels := map[string]string{"mode": c.want.mode, "outcome": outcome}
			if n := testutil.Counter(t, f.metrics.Handler(), "ext_authz_decisions_total", labels); n != 1 {
				t.Errorf("decisions %v: %v, want 1", labels, n)
			}
			if c.want.reason != "" {
				labels := map[string]string{"mode": c.want.mode, "reason": c.want.reason}
				if n := testutil.Counter(t, f.metrics.Handler(), "ext_authz_denials_total", labels); n != 1 {
					t.Errorf("denials %v: %v, want 1", labels, n)
				}
			}
		})
	}
}

// Each credential-checking mode gets its own time for the whole Check, so the API-key validator's timeout is not cut
// to the key set's.
func TestRouteTimeouts(t *testing.T) {
	t.Parallel()
	f := newFixture(t, map[string][]string{"apps": {APIKey}})
	testutil.Check(t, f.client, testutil.HTTPRequest{Path: "/x"})
	if left := <-f.jwtLeft; left <= jwtTimeout-time.Second || left > jwtTimeout {
		t.Errorf("a JWT Check has %s left, want just under %s", left, jwtTimeout)
	}
	testutil.Check(t, f.client, testutil.HTTPRequest{Path: "/x", Route: testutil.RouteMetadata("apps", "r", annotated(APIKey))})
	if left := <-f.apiKey; left <= apiKeyTimeout-time.Second || left > apiKeyTimeout {
		t.Errorf("an API-key Check has %s left, want just under %s", left, apiKeyTimeout)
	}
}

func TestNewRefusesUnknownGrants(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{JWT, "none", "Public", ""} {
		_, err := New(Options{Grants: map[string][]string{"apps": {Public, mode}}})
		if err == nil || !strings.Contains(err.Error(), "namespace apps") {
			t.Errorf("grant %q: %v, want an error naming the namespace", mode, err)
		}
	}
	if _, err := New(Options{}); err != nil {
		t.Errorf("no grants: %v", err)
	}
}

// The debug log names the route a request was decided for, so a misspelt annotation can be found.
func TestRouteName(t *testing.T) {
	t.Parallel()
	r, err := New(Options{JWT: Mode{Decider: marker{}, Timeout: time.Second}})
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name            string
		route           *corev3.Metadata
		namespace, want string
	}{
		{"no metadata", nil, "", ""},
		{"default", testutil.RouteMetadata("apps", "echo", nil), "apps", "echo"},
		{"misspelt", testutil.RouteMetadata("apps", "echo", annotated("pubic")), "apps", "echo"},
		{"not granted", testutil.RouteMetadata("apps", "echo", annotated(Public)), "apps", "echo"},
		{"two routes", metadata(map[string]any{"resources": []any{}}), "", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			if got := r.route(c.route); got.Namespace != c.namespace || got.Name != c.want {
				t.Errorf("route %s/%s, want %s/%s", got.Namespace, got.Name, c.namespace, c.want)
			}
		})
	}
}
