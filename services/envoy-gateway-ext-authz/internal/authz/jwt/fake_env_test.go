package jwt

import (
	"io"
	"log/slog"
	"net/http"
	"testing"
	"time"

	authv3 "github.com/envoyproxy/go-control-plane/envoy/service/auth/v3"
	golangjwt "github.com/golang-jwt/jwt/v5"

	"github.com/Unique-AG/envoy-gateway-extensions/services/envoy-gateway-ext-authz/internal/authz"
	"github.com/Unique-AG/envoy-gateway-extensions/services/envoy-gateway-ext-authz/internal/authz/jwt/wsticket"
	"github.com/Unique-AG/envoy-gateway-extensions/services/envoy-gateway-ext-authz/internal/metrics"
	"github.com/Unique-AG/envoy-gateway-extensions/services/envoy-gateway-ext-authz/internal/testutil"
	"github.com/Unique-AG/envoy-gateway-extensions/services/envoy-gateway-ext-authz/internal/testutil/fakes"
)

const (
	allowedOrigin = "https://app.example.test"
	mintPath      = "/example-api/auth/ticket"
	exactMintPath = "/tickets"
	graphQLPath   = "/example-api/graphql"
	echoPath      = "/example-api/echo/t"
)

type req = testutil.HTTPRequest

var recordSecret = []byte("record-secret-of-the-tests")

// fakeEnv runs the real JWT server behind in-memory gRPC, with fakes for the identity provider and the ticket store.
type fakeEnv struct {
	idp     *fakes.IdP
	store   *fakes.Store
	metrics *metrics.Metrics
	jwt     authv3.AuthorizationClient
}

type fakeEnvOption func(*fakeEnvConfig)

type fakeEnvConfig struct {
	noTickets bool
	nilVerify bool
	noProject bool
	claims    Claims
}

func withoutTickets(c *fakeEnvConfig)  { c.noTickets = true }
func withoutVerifier(c *fakeEnvConfig) { c.nilVerify = true }
func withoutProject(c *fakeEnvConfig)  { c.noProject = true }

func withClaims(names Claims) fakeEnvOption { return func(c *fakeEnvConfig) { c.claims = names } }

func newFakeEnv(t *testing.T, opts ...fakeEnvOption) *fakeEnv {
	t.Helper()
	var hc fakeEnvConfig
	for _, o := range opts {
		o(&hc)
	}
	h := &fakeEnv{idp: fakes.NewIdP(t), store: fakes.NewStore(nil), metrics: metrics.New()}
	common := authz.Common{Metrics: h.metrics, Log: slog.New(slog.NewTextHandler(io.Discard, nil)), DependencyTimeout: 300 * time.Millisecond}
	jwtOpts := Options{Common: common, ProjectID: fakes.ProjectID, Claims: hc.claims}
	if hc.noProject {
		jwtOpts.ProjectID = ""
	}
	if !hc.nilVerify {
		jwtOpts.Verifier = NewVerifier(VerifierConfig{
			AllowPlaintext: true, Issuer: fakes.Issuer, URL: h.idp.KeySetURL(), HostHeader: fakes.PublicHost,
			RefetchGrace: 10 * time.Second, Timeout: common.DependencyTimeout, Client: &http.Client{},
		})
	}
	if !hc.noTickets {
		jwtOpts.Tickets = &Tickets{
			Service:            wsticket.New(wsticket.Config{Secret: recordSecret, TTL: 20 * time.Second, KeyPrefix: "ws_ticket:"}, h.store),
			MintPaths:          []string{exactMintPath},
			MintPathSuffixes:   []string{"/auth/ticket"},
			RedeemPaths:        []string{"/browser-bridge/ws"},
			RedeemPathSuffixes: []string{"/graphql"},
			AllowedOrigins:     []string{allowedOrigin},
		}
	}
	h.jwt = testutil.ServeInMemory(t, authz.NewServer(authz.ModeJWT, common, New(jwtOpts)))
	return h
}

// counter reads one series of a counter from the metrics.
func (h *fakeEnv) counter(t *testing.T, name string, labels map[string]string) float64 {
	t.Helper()
	return testutil.Counter(t, h.metrics.Handler(), name, labels)
}

func claimsWith(sub string, change func(golangjwt.MapClaims)) golangjwt.MapClaims {
	c := fakes.Claims(sub)
	if change != nil {
		change(c)
	}
	return c
}
