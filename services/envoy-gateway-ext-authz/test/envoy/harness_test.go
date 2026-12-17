package envoy

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha1" //nolint:gosec // RFC 6455 derives Sec-WebSocket-Accept with SHA-1; nothing here relies on it.
	_ "embed"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"text/template"
	"time"

	"github.com/alicebob/miniredis/v2"
	authv3 "github.com/envoyproxy/go-control-plane/envoy/service/auth/v3"
	"google.golang.org/grpc"
	"google.golang.org/grpc/health"
	healthv1 "google.golang.org/grpc/health/grpc_health_v1"

	"github.com/Unique-AG/envoy-gateway-extensions/services/envoy-gateway-ext-authz/internal/authz"
	"github.com/Unique-AG/envoy-gateway-extensions/services/envoy-gateway-ext-authz/internal/authz/apikey"
	"github.com/Unique-AG/envoy-gateway-extensions/services/envoy-gateway-ext-authz/internal/authz/authmode"
	"github.com/Unique-AG/envoy-gateway-extensions/services/envoy-gateway-ext-authz/internal/authz/jwt"
	"github.com/Unique-AG/envoy-gateway-extensions/services/envoy-gateway-ext-authz/internal/authz/jwt/wsticket"
	serviceconfig "github.com/Unique-AG/envoy-gateway-extensions/services/envoy-gateway-ext-authz/internal/config"
	"github.com/Unique-AG/envoy-gateway-extensions/services/envoy-gateway-ext-authz/internal/metrics"
	"github.com/Unique-AG/envoy-gateway-extensions/services/envoy-gateway-ext-authz/internal/testutil/fakes"
)

const (
	audience      = "example-api"
	allowedOrigin = "https://app.example.test"
	// The service's default timeouts.dependency; the bootstrap's ext_authz timeout stays above it, as the chart's does.
	dependencyTimeout = 2 * time.Second
	envoyTimeout      = 3 * time.Second
	// How far under envoyTimeout an answer may arrive: the client clock starts before Envoy's timer.
	timeoutTolerance = 200 * time.Millisecond
	// Headers only these tests send: the case a request belongs to, and how long the service holds its Check.
	headerTestID    = "x-test-id"
	headerTestDelay = "x-test-delay"
)

//go:embed testdata/bootstrap.yaml
var bootstrapTemplate string

// gateway is one Envoy container in front of the real service, which runs in this test process with fakes for its
// dependencies, and an upstream that records what reaches it.
type gateway struct {
	url       string
	idp       *fakes.IdP
	validator *fakes.APIKeyValidator
	upstream  *upstream
	checks    *checkLog
	client    *http.Client
	container string
}

// stripQueryKeyOf is the apiKey.stripQueryKey the service reads from a configuration that sets it to setting, or leaves
// it unset when setting is empty, so a test runs with the default the binary would have.
func stripQueryKeyOf(t *testing.T, setting string) bool {
	t.Helper()
	data := "jwt:\n  issuer: https://idp.example.test\n  jwksUrl: https://idp.example.test/oauth/v2/keys\n" +
		"apiKey:\n  validatorUrl: https://api-key-validator.apps.svc\n"
	if setting != "" {
		data += "  stripQueryKey: " + setting + "\n"
	}
	data += "ticket:\n  redisAddr: \"\"\n"
	c, err := serviceconfig.Parse([]byte(data), func(string) string { return "" })
	if err != nil {
		t.Fatal(err)
	}
	return c.APIKey.StripQueryKey
}

// startGateway starts the gateway, or skips without ENVOY_IMAGE; with it set, a missing Docker fails the test.
// stripQueryKey is the service's apiKey.stripQueryKey.
func startGateway(t *testing.T, stripQueryKey bool) *gateway {
	t.Helper()
	image := os.Getenv("ENVOY_IMAGE")
	if image == "" {
		t.Skip("ENVOY_IMAGE is not set: make test/envoy runs these tests with the pinned Envoy image and needs Docker")
	}
	if out, err := docker(t.Context(), "version", "--format", "{{.Server.Version}}"); err != nil {
		t.Fatalf("ENVOY_IMAGE is set but Docker is not available: %v: %s", err, out)
	}
	g := &gateway{
		idp: fakes.NewIdP(t), validator: fakes.NewAPIKeyValidator(t), upstream: &upstream{seen: map[string]seenRequest{}},
		checks: &checkLog{ids: map[string][]string{}},
	}
	servicePort := g.serveService(t, stripQueryKey)
	host := hostNetwork()
	values := bootstrapValues{
		ListenAddr: "0.0.0.0", ListenPort: 10080, AdminPort: 9901, ServiceHost: "host.docker.internal",
		ServicePort: servicePort, StoppedPort: closedPort(t), UpstreamPort: g.upstream.serve(t),
	}
	if host {
		values.ListenAddr, values.ServiceHost = "127.0.0.1", "127.0.0.1"
		values.ListenPort, values.AdminPort = closedPort(t), closedPort(t)
	}
	listen, admin, container := startEnvoy(t, image, host, values)
	g.container = container
	t.Logf("Envoy %s listens on %s, host network %t", image, listen, host)
	g.url = "http://" + listen
	transport := &http.Transport{DisableCompression: true}
	g.client = &http.Client{
		Transport:     transport,
		Timeout:       20 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	t.Cleanup(transport.CloseIdleConnections)
	waitReady(t, g.client, "http://"+admin+"/ready")
	t.Cleanup(func() {
		if t.Failed() {
			t.Logf("Envoy clusters:\n%s", get(t, g.client, "http://"+admin+"/clusters"))
		}
	})
	return g
}

// get returns the body of a GET, or the error as text; it serves the logs of a failed test.
func get(t *testing.T, c *http.Client, url string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.WithoutCancel(t.Context()), 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, http.NoBody)
	if err != nil {
		return err.Error()
	}
	resp, err := c.Do(req)
	if err != nil {
		return err.Error()
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return err.Error()
	}
	return string(body)
}

// hostNetwork reports whether Envoy shares the host's network: on Linux the servers of this process are reachable on
// the loopback address that way, while Docker Desktop reaches the host by host.docker.internal from its own network.
// ENVOY_NETWORK=host or bridge overrides the choice.
func hostNetwork() bool {
	if v := os.Getenv("ENVOY_NETWORK"); v != "" {
		return v == "host"
	}
	return runtime.GOOS == "linux"
}

// serveService runs the service's gRPC port, wired as the binary wires it, and returns it.
func (g *gateway) serveService(t *testing.T, stripQueryKey bool) int {
	t.Helper()
	transport := &http.Transport{}
	t.Cleanup(transport.CloseIdleConnections)
	client := &http.Client{Transport: transport}
	common := authz.Common{Metrics: metrics.New(), Log: slog.New(slog.NewTextHandler(io.Discard, nil)), DependencyTimeout: dependencyTimeout}
	store, err := wsticket.NewRedisStore(wsticket.RedisConfig{Addr: miniredis.RunT(t).Addr(), Timeout: dependencyTimeout, Plaintext: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	jwtMode := jwt.New(jwt.Options{
		Common: common,
		Verifier: jwt.NewVerifier(jwt.VerifierConfig{
			Issuer: fakes.Issuer, Audience: audience, URL: g.idp.KeySetURL(), HostHeader: fakes.PublicHost,
			RefetchGrace: 10 * time.Second, Timeout: dependencyTimeout, Client: client, AllowPlaintext: true,
		}),
		ProjectID: fakes.ProjectID,
		Tickets: &jwt.Tickets{
			Service:            wsticket.New(wsticket.Config{Secret: []byte("record-secret-of-the-envoy-tests"), TTL: 20 * time.Second, KeyPrefix: "ws_ticket:"}, store),
			MintPathSuffixes:   []string{"/auth/ticket"},
			RedeemPathSuffixes: []string{"/graphql"},
			AllowedOrigins:     []string{allowedOrigin},
		},
	})
	validator, err := apikey.NewClient(g.validator.URL(), dependencyTimeout, client, true)
	if err != nil {
		t.Fatal(err)
	}
	router := authmode.New(authmode.Options{
		JWT:    authmode.Mode{Decider: jwtMode, Timeout: dependencyTimeout},
		APIKey: authmode.Mode{Decider: apikey.New(apikey.Options{Common: common, Client: validator, StripQueryKey: stripQueryKey}), Timeout: dependencyTimeout},
	})
	return g.serveGRPC(t, authz.NewRouterServer(common, router))
}

// serveGRPC serves srv and the gRPC health service, which the bootstrap's health checks call, on a loopback port.
func (g *gateway) serveGRPC(t *testing.T, srv authv3.AuthorizationServer) int {
	t.Helper()
	lis, port := listenLoopback(t)
	s := grpc.NewServer(grpc.UnaryInterceptor(g.checks.intercept))
	authv3.RegisterAuthorizationServer(s, srv)
	healthv1.RegisterHealthServer(s, health.NewServer())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = s.Serve(lis)
	}()
	t.Cleanup(func() {
		s.Stop()
		<-done
	})
	return port
}

// listenLoopback listens on a free loopback port and returns it with the port number.
func listenLoopback(t *testing.T) (net.Listener, int) {
	t.Helper()
	lis, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr, ok := lis.Addr().(*net.TCPAddr)
	if !ok {
		t.Fatalf("listener address %v is not TCP", lis.Addr())
	}
	return lis, addr.Port
}

// closedPort returns a loopback port that nothing listens on any more.
func closedPort(t *testing.T) int {
	t.Helper()
	lis, port := listenLoopback(t)
	if err := lis.Close(); err != nil {
		t.Fatal(err)
	}
	return port
}

// checkLog records the Checks the service received, by test ID, and holds a Check that asks for it.
type checkLog struct {
	mu  sync.Mutex
	ids map[string][]string // test ID: the paths of its Checks
}

func (l *checkLog) intercept(ctx context.Context, req any, _ *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
	if in, ok := req.(*authv3.CheckRequest); ok {
		h := in.GetAttributes().GetRequest().GetHttp()
		l.mu.Lock()
		l.ids[h.GetHeaders()[headerTestID]] = append(l.ids[h.GetHeaders()[headerTestID]], h.GetPath())
		l.mu.Unlock()
		if d, err := time.ParseDuration(h.GetHeaders()[headerTestDelay]); err == nil {
			select {
			case <-time.After(d):
			case <-ctx.Done():
				return nil, fmt.Errorf("check held for %s: %w", d, ctx.Err())
			}
		}
	}
	return handler(ctx, req)
}

// paths returns the request paths of the Checks of a test ID.
func (l *checkLog) paths(id string) []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.ids[id]
}

// seenRequest is what the upstream received.
type seenRequest struct {
	method, target string
	header         http.Header
}

// upstream records every request by its test ID and answers 200, or 101 to a WebSocket upgrade.
type upstream struct {
	mu   sync.Mutex
	seen map[string]seenRequest
}

func (u *upstream) serve(t *testing.T) int {
	t.Helper()
	lis, port := listenLoopback(t)
	srv := &http.Server{Handler: u, ReadHeaderTimeout: 10 * time.Second}
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = srv.Serve(lis)
	}()
	t.Cleanup(func() {
		_ = srv.Close()
		<-done
	})
	return port
}

func (u *upstream) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	u.mu.Lock()
	u.seen[r.Header.Get(headerTestID)] = seenRequest{method: r.Method, target: r.RequestURI, header: r.Header.Clone()}
	u.mu.Unlock()
	if !strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"backend":"reached"}`)
		return
	}
	conn, rw, err := http.NewResponseController(w).Hijack()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	defer conn.Close()
	sum := sha1.Sum([]byte(r.Header.Get("Sec-WebSocket-Key") + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11")) //nolint:gosec // RFC 6455.
	_, _ = rw.WriteString("HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: " +
		base64.StdEncoding.EncodeToString(sum[:]) + "\r\n\r\n")
	_ = rw.Flush()
}

// request returns what the upstream received for a test ID.
func (u *upstream) request(id string) (seenRequest, bool) {
	u.mu.Lock()
	defer u.mu.Unlock()
	r, ok := u.seen[id]
	return r, ok
}

// bootstrapValues fill in testdata/bootstrap.yaml.
type bootstrapValues struct {
	ListenAddr                             string
	ListenPort, AdminPort                  int
	ServiceHost                            string
	ServicePort, StoppedPort, UpstreamPort int
}

// startEnvoy runs the container with the rendered bootstrap and returns the host addresses of its listener and admin
// port and its name. The container is removed when the test ends, its log printed first when the test failed.
func startEnvoy(t *testing.T, image string, host bool, v bootstrapValues) (listen, admin, name string) {
	t.Helper()
	var config bytes.Buffer
	if err := template.Must(template.New("bootstrap").Option("missingkey=error").Parse(bootstrapTemplate)).Execute(&config, v); err != nil {
		t.Fatal(err)
	}
	suffix := make([]byte, 6)
	_, _ = rand.Read(suffix)
	name = "ext-authz-envoy-test-" + hex.EncodeToString(suffix)
	args := []string{"run", "--detach", "--name", name, "--label", "envoy-gateway-extensions.test=envoy"}
	if host {
		args = append(args, "--network", "host")
	} else {
		args = append(args, "--add-host", "host.docker.internal:host-gateway",
			"--publish", "127.0.0.1::"+strconv.Itoa(v.ListenPort), "--publish", "127.0.0.1::"+strconv.Itoa(v.AdminPort))
	}
	args = append(args, image, "--config-yaml", config.String(), "--log-level", "warn")
	if out, err := docker(t.Context(), args...); err != nil {
		t.Fatalf("start Envoy: %v: %s", err, out)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(t.Context()), 30*time.Second)
		defer cancel()
		if t.Failed() {
			out, _ := docker(ctx, "logs", "--tail", "100", name)
			t.Logf("Envoy log:\n%s", out)
		}
		if out, err := docker(ctx, "rm", "--force", "--volumes", name); err != nil {
			t.Errorf("remove the Envoy container %s: %v: %s", name, err, out)
		}
	})
	if host {
		return net.JoinHostPort(v.ListenAddr, strconv.Itoa(v.ListenPort)), net.JoinHostPort(v.ListenAddr, strconv.Itoa(v.AdminPort)), name
	}
	return publishedPort(t, name, v.ListenPort), publishedPort(t, name, v.AdminPort), name
}

// accessLog returns the access log line of each test ID in ids, waiting for Envoy to write them: it flushes its log
// files every 10 s by default.
func (g *gateway) accessLog(t *testing.T, ids []string) map[string]map[string]any {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for {
		out, err := docker(t.Context(), "logs", g.container)
		if err != nil {
			t.Fatalf("read the Envoy log: %v: %s", err, out)
		}
		found := map[string]map[string]any{}
		for line := range strings.SplitSeq(string(out), "\n") {
			var entry map[string]any
			if json.Unmarshal([]byte(line), &entry) != nil {
				continue
			}
			if id, ok := entry["test_id"].(string); ok && slices.Contains(ids, id) {
				found[id] = entry
			}
		}
		if len(found) == len(ids) {
			return found
		}
		if time.Now().After(deadline) {
			t.Fatalf("access log lines for %d of the test IDs %v", len(found), ids)
		}
		time.Sleep(500 * time.Millisecond)
	}
}

// publishedPort is the host address Docker published a container port on.
func publishedPort(t *testing.T, name string, port int) string {
	t.Helper()
	out, err := docker(t.Context(), "port", name, strconv.Itoa(port)+"/tcp")
	if err != nil {
		t.Fatalf("published port of %d: %v: %s", port, err, out)
	}
	addr, _, _ := strings.Cut(strings.TrimSpace(string(out)), "\n")
	return addr
}

// waitReady polls Envoy's admin /ready until it answers 200 or 30 seconds pass.
func waitReady(t *testing.T, c *http.Client, url string) {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	var last error
	for time.Now().Before(deadline) {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, url, http.NoBody)
		if err != nil {
			t.Fatal(err)
		}
		resp, err := c.Do(req)
		if err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return
			}
			err = fmt.Errorf("status %d", resp.StatusCode)
		}
		last = err
		select {
		case <-time.After(100 * time.Millisecond):
		case <-t.Context().Done():
			t.Fatal(t.Context().Err())
		}
	}
	t.Fatalf("Envoy is not ready after 30s: %v", last)
}

func docker(ctx context.Context, args ...string) ([]byte, error) {
	//nolint:gosec // The tests build the arguments from fixed flags, the pinned image and names they generate.
	out, err := exec.CommandContext(ctx, "docker", args...).CombinedOutput()
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			return out, fmt.Errorf("docker %s: exit %d", args[0], exit.ExitCode())
		}
		return out, fmt.Errorf("docker %s: %w", args[0], err)
	}
	return out, nil
}

// answer is what the client got from Envoy.
type answer struct {
	status int
	header http.Header
	body   string
}

// do sends a request through Envoy, tagged with the test ID of t.
func (g *gateway) do(t *testing.T, method, target string, header map[string]string) answer {
	t.Helper()
	return g.doAs(t, t.Name(), method, target, header)
}

// doAs sends a request through Envoy, tagged with id.
func (g *gateway) doAs(t *testing.T, id, method, target string, header map[string]string) answer {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), method, g.url+target, http.NoBody)
	if err != nil {
		t.Fatal(err)
	}
	req.Host = "api.example.test"
	for k, v := range header {
		req.Header.Set(k, v)
	}
	req.Header.Set(headerTestID, id)
	resp, err := g.client.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, target, err)
	}
	defer resp.Body.Close()
	var body []byte
	if resp.StatusCode != http.StatusSwitchingProtocols {
		if body, err = io.ReadAll(resp.Body); err != nil {
			t.Fatalf("read the answer: %v", err)
		}
	}
	return answer{status: resp.StatusCode, header: resp.Header, body: string(body)}
}
