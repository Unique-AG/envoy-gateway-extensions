package main

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"io"
	"log/slog"
	"maps"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	corev3 "github.com/envoyproxy/go-control-plane/envoy/config/core/v3"
	authv3 "github.com/envoyproxy/go-control-plane/envoy/service/auth/v3"
	"github.com/golang-jwt/jwt/v5"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	grpchealth "google.golang.org/grpc/health"
	healthv1 "google.golang.org/grpc/health/grpc_health_v1"

	"github.com/Unique-AG/envoy-gateway-extensions/services/envoy-gateway-ext-authz/internal/config"
	"github.com/Unique-AG/envoy-gateway-extensions/services/envoy-gateway-ext-authz/internal/testutil"
	"github.com/Unique-AG/envoy-gateway-extensions/services/envoy-gateway-ext-authz/internal/testutil/fakes"
)

// minimalConfig is the least the service starts with: no ticket store, dependencies that never answer.
const minimalConfig = "jwt:\n  issuer: https://i.test\n  jwksUrl: http://127.0.0.1:1/keys\n  allowPlaintext: true\n" +
	"apiKey:\n  validatorUrl: http://127.0.0.1:1\n  allowPlaintext: true\nticket:\n  redisAddr: \"\"\n"

func TestParseFlags(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		args    []string
		wantErr bool
	}{
		{"defaults", nil, false},
		{"every flag", []string{
			"--config", "/c.yaml", "--grpc-addr", ":1", "--metrics-addr", ":3",
			"--health-addr", ":4", "--shutdown-delay", "1s",
		}, false},
		{"unknown flag", []string{"--nope"}, true},
		{"extra argument", []string{"serve"}, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			_, err := parseFlags(c.args, io.Discard)
			if (err != nil) != c.wantErr {
				t.Fatalf("error %v, want an error: %t", err, c.wantErr)
			}
		})
	}
	o, _ := parseFlags(nil, io.Discard)
	if o.config != "/etc/envoy-gateway-ext-authz/config.yaml" || o.grpcAddr != ":9001" ||
		o.metricsAddr != ":9090" || o.healthAddr != ":8081" {
		t.Errorf("defaults %+v differ from the fixed interface", o)
	}
}

func TestHelp(t *testing.T) {
	t.Parallel()
	var out bytes.Buffer
	if err := run(t.Context(), []string{"--help"}, os.Getenv, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), config.Reference()) || !strings.Contains(out.String(), "-grpc-addr") {
		t.Errorf("help lacks the flags or the configuration reference:\n%s", out.String())
	}
	_, err := parseFlags([]string{"-h"}, io.Discard)
	if !errors.Is(err, flag.ErrHelp) {
		t.Errorf("-h: %v, want flag.ErrHelp", err)
	}
}

func TestRunErrors(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if err := run(t.Context(), []string{"--config", filepath.Join(dir, "missing.yaml")}, os.Getenv, io.Discard); err == nil {
		t.Error("a missing configuration started the service")
	}
	if err := run(t.Context(), []string{"--bad"}, os.Getenv, io.Discard); err == nil {
		t.Error("a bad flag started the service")
	}
	busy, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer busy.Close()
	path := writeConfig(t, minimalConfig)
	args := []string{
		"--config", path, "--grpc-addr", "127.0.0.1:0", "--metrics-addr", busy.Addr().String(),
		"--health-addr", "127.0.0.1:0",
	}
	if err := run(t.Context(), args, os.Getenv, io.Discard); err == nil || !strings.Contains(err.Error(), "listen") {
		t.Errorf("a busy port: %v, want a listen error", err)
	}
}

func writeConfig(t *testing.T, doc string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(doc), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func localListeners(t *testing.T) listeners {
	t.Helper()
	ls, err := listen(t.Context(), options{grpcAddr: "127.0.0.1:0", metricsAddr: "127.0.0.1:0", healthAddr: "127.0.0.1:0"})
	if err != nil {
		t.Fatal(err)
	}
	return ls
}

func httpGet(t *testing.T, url string) (int, string) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, url, http.NoBody)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(body)
}

func TestServe(t *testing.T) {
	t.Parallel()
	idp := fakes.NewIdP(t)
	validator := fakes.NewAPIKeyValidator(t)
	redis := miniredis.RunT(t)
	cfg, err := config.Parse([]byte("jwt:\n"+
		"  issuer: "+fakes.Issuer+"\n"+
		"  jwksUrl: "+idp.KeySetURL()+"\n"+
		"  jwksHostHeader: "+fakes.PublicHost+"\n"+
		"  projectId: \""+fakes.ProjectID+"\"\n"+
		"  allowPlaintext: true\n"+
		"apiKey:\n"+
		"  validatorUrl: "+validator.URL()+"\n"+
		"  allowPlaintext: true\n"+
		"ticket:\n"+
		"  redisAddr: "+redis.Addr()+"\n"+
		"  allowPlaintext: true\n"+
		"  mintPathSuffix: /auth/ticket\n"+
		"  redeemPathSuffixes: [/graphql]\n"+
		"routes:\n"+
		"  allowedModes:\n"+
		"    apps: [api-key]\n"), func(k string) string {
		return map[string]string{config.EnvTicketRecordSecret: strings.Repeat("r", 32)}[k]
	})
	if err != nil {
		t.Fatal(err)
	}
	ls := localListeners(t)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- serve(ctx, cfg, ls, slog.New(slog.NewTextHandler(io.Discard, nil)), 0) }()

	health, metricsURL := "http://"+ls.health.Addr().String(), "http://"+ls.metrics.Addr().String()+"/metrics"
	waitReady(t, health+"/readyz")
	if code, _ := httpGet(t, health+"/healthz"); code != http.StatusOK {
		t.Errorf("/healthz %d", code)
	}
	conn, err := grpc.NewClient(ls.grpc.Addr().String(), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	hr, err := healthv1.NewHealthClient(conn).Check(t.Context(), &healthv1.HealthCheckRequest{})
	if err != nil || hr.GetStatus() != healthv1.HealthCheckResponse_SERVING {
		t.Errorf("gRPC health: %v %v", hr, err)
	}
	// Without route metadata the JWT mode decides, with the annotation and the grant the API-key mode.
	for _, route := range []*corev3.Metadata{nil, testutil.RouteMetadata("apps", "r", map[string]string{"unique-auth": "api-key"})} {
		resp, err := authv3.NewAuthorizationClient(conn).Check(t.Context(), testutil.HTTPRequest{Path: "/x", Route: route}.Proto())
		if err != nil || resp.GetDeniedResponse().GetStatus().GetCode() != http.StatusUnauthorized {
			t.Errorf("Check without credentials on route %v: %v %v, want 401", route, resp, err)
		}
	}
	_ = conn.Close()
	_, body := httpGet(t, metricsURL)
	for _, mode := range []string{"jwt", "api_key"} {
		if !strings.Contains(body, `ext_authz_decisions_total{mode="`+mode+`",outcome="denied"} 1`) {
			t.Errorf("metrics lack the %s decision:\n%s", mode, body)
		}
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("serve: %v", err)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("serve did not stop")
	}
}

func waitReady(t *testing.T, url string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		if code, _ := httpGet(t, url); code == http.StatusOK {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s not ready", url)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestServeWithoutAPIKeyValidator(t *testing.T) {
	t.Parallel()
	cfg, err := config.Parse([]byte(minimalConfig), func(string) string { return "" })
	if err != nil {
		t.Fatal(err)
	}
	ls := localListeners(t)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- serve(ctx, cfg, ls, slog.New(slog.NewTextHandler(io.Discard, nil)), 0) }()
	waitReady(t, "http://"+ls.health.Addr().String()+"/readyz")
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if code, _ := (&http.Client{Timeout: time.Second}).Get("http://" + ls.health.Addr().String() + "/readyz"); code != nil {
		_ = code.Body.Close()
		t.Error("the health port still answers after shutdown")
	}
}

func TestServeStopsWhenAServerFails(t *testing.T) {
	t.Parallel()
	cfg, err := config.Parse([]byte(minimalConfig), func(string) string { return "" })
	if err != nil {
		t.Fatal(err)
	}
	ls := localListeners(t)
	_ = ls.metrics.Close()
	err = serve(t.Context(), cfg, ls, slog.New(slog.NewTextHandler(io.Discard, nil)), 0)
	if err == nil || !strings.Contains(err.Error(), "use of closed network connection") {
		t.Fatalf("serve: %v, want the failed listener's error", err)
	}
}

func TestServeBadValidatorURL(t *testing.T) {
	t.Parallel()
	cfg := config.Config{}
	cfg.JWT.Issuer, cfg.JWT.JWKSURL = "https://i.test", "http://127.0.0.1:1/keys"
	cfg.APIKey.ValidatorURL = "http://[::1"
	if err := serve(t.Context(), cfg, localListeners(t), slog.New(slog.NewTextHandler(io.Discard, nil)), 0); err == nil {
		t.Fatal("a malformed API key validator URL started the service")
	}
}

func TestServeBadTicketStoreCA(t *testing.T) {
	t.Parallel()
	cfg := config.Config{}
	cfg.JWT.Issuer, cfg.JWT.JWKSURL = "https://i.test", "https://127.0.0.1:1/keys"
	cfg.Ticket.RedisAddr, cfg.Ticket.RedisCAFile = "127.0.0.1:1", filepath.Join(t.TempDir(), "missing.pem")
	err := serve(t.Context(), cfg, localListeners(t), slog.New(slog.NewTextHandler(io.Discard, nil)), 0)
	if err == nil || !strings.Contains(err.Error(), "ticket store") {
		t.Fatalf("serve: %v, want the ticket store's CA error", err)
	}
}

func TestPlaintextWarnings(t *testing.T) {
	t.Parallel()
	plain := config.Config{}
	plain.JWT.Issuer, plain.JWT.JWKSURL, plain.JWT.AllowPlaintext = "https://i.test", "http://idp.test/keys", true
	plain.APIKey.ValidatorURL, plain.APIKey.AllowPlaintext = "http://user:validator-secret@validator.test", true
	plain.Ticket.RedisAddr, plain.Ticket.AllowPlaintext = "store.test:6379", true
	plain.Secrets.RedisPassword = "store-secret"
	secure := config.Config{}
	secure.JWT.Issuer, secure.JWT.JWKSURL = "https://i.test", "https://idp.test/keys"
	secure.APIKey.ValidatorURL = "https://validator.test"
	secure.Ticket.RedisAddr = "store.test:6380"
	cases := []struct {
		name string
		cfg  config.Config
		want []string
	}{
		{"every connection in plaintext", plain, []string{"jwt.allowPlaintext", "apiKey.allowPlaintext", "ticket.allowPlaintext"}},
		{"every connection over TLS", secure, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			var buf bytes.Buffer
			svc, err := newService(c.cfg, slog.New(slog.NewJSONHandler(&buf, nil)))
			if err != nil {
				t.Fatal(err)
			}
			for _, closeStore := range svc.closers {
				_ = closeStore()
			}
			var got []string
			for _, line := range strings.Split(strings.TrimSpace(buf.String()), "\n") {
				if strings.Contains(line, "connection without TLS") {
					got = append(got, line)
				}
			}
			if len(got) != len(c.want) {
				t.Fatalf("%d plaintext warnings, want %d:\n%s", len(got), len(c.want), buf.String())
			}
			for i, setting := range c.want {
				if !strings.Contains(got[i], `"setting":"`+setting+`"`) {
					t.Errorf("warning %d does not name %s: %s", i, setting, got[i])
				}
			}
			for _, leak := range []string{"validator-secret", "store-secret", "validator.test", "store.test", "idp.test"} {
				if strings.Contains(buf.String(), leak) {
					t.Errorf("the log carries %q", leak)
				}
			}
		})
	}
}

// The start log names the ticket store's topology and never its addresses or password.
func TestTicketStoreTopologyLog(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name  string
		addr  string
		nodes []string
		want  []string
	}{
		{"single endpoint", "store.test:6379", nil, []string{`"topology":"single endpoint"`, `"setting":"ticket.redisAddr"`}},
		{
			"cluster", "",
			[]string{"store-0.test:6379", "store-1.test:6379", "store-2.test:6379"},
			[]string{`"topology":"cluster"`, `"seedNodes":3`, `"setting":"ticket.redisClusterNodes"`},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			cfg := config.Config{}
			cfg.JWT.Issuer, cfg.JWT.JWKSURL = "https://i.test", "https://idp.test/keys"
			cfg.APIKey.ValidatorURL = "https://validator.test"
			cfg.Ticket.RedisAddr, cfg.Ticket.RedisClusterNodes = c.addr, c.nodes
			cfg.Secrets.RedisPassword = "store-secret"
			var buf bytes.Buffer
			svc, err := newService(cfg, slog.New(slog.NewJSONHandler(&buf, nil)))
			if err != nil {
				t.Fatal(err)
			}
			for _, closeStore := range svc.closers {
				_ = closeStore()
			}
			for _, w := range c.want {
				if !strings.Contains(buf.String(), w) {
					t.Errorf("start log lacks %s:\n%s", w, buf.String())
				}
			}
			for _, leak := range []string{"store-secret", "store.test", "store-0.test"} {
				if strings.Contains(buf.String(), leak) {
					t.Errorf("the log carries %q", leak)
				}
			}
		})
	}
}

func TestAudienceWarning(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name     string
		audience string
		want     bool
	}{
		{"audience not set", "", true},
		{"audience set", "app-client", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			cfg := config.Config{}
			cfg.JWT.Issuer, cfg.JWT.JWKSURL, cfg.JWT.Audience = "https://i.test", "https://idp.test/keys", c.audience
			cfg.APIKey.ValidatorURL = "https://validator.test"
			var buf bytes.Buffer
			if _, err := newService(cfg, slog.New(slog.NewJSONHandler(&buf, nil))); err != nil {
				t.Fatal(err)
			}
			if got := strings.Contains(buf.String(), `"setting":"jwt.audience"`); got != c.want {
				t.Errorf("audience warning logged: %t, want %t:\n%s", got, c.want, buf.String())
			}
		})
	}
}

func TestStopAllSharesOneDeadline(t *testing.T) {
	t.Parallel()
	healthSrv := grpchealth.NewServer()
	grpcs := make([]*grpc.Server, 0, 2)
	for range 2 {
		lis, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		g := grpc.NewServer()
		healthv1.RegisterHealthServer(g, healthSrv)
		go func() { _ = g.Serve(lis) }()
		grpcs = append(grpcs, g)
		conn, err := grpc.NewClient(lis.Addr().String(), grpc.WithTransportCredentials(insecure.NewCredentials()))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = conn.Close() })
		// An open Watch stream keeps a graceful stop waiting until the deadline.
		stream, err := healthv1.NewHealthClient(conn).Watch(t.Context(), &healthv1.HealthCheckRequest{})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := stream.Recv(); err != nil {
			t.Fatal(err)
		}
	}
	const timeout = 300 * time.Millisecond
	start := time.Now()
	if errs := stopAll(t.Context(), timeout, grpcs, []*http.Server{{}, {}}); errors.Join(errs...) != nil {
		t.Fatalf("stop: %v", errs)
	}
	if took := time.Since(start); took < timeout || took > timeout+timeout/2 {
		t.Errorf("stopping two servers held by open streams took %s, want about %s, the one shared deadline", took, timeout)
	}
}

func TestStopAllBoundsPendingHandshakes(t *testing.T) {
	t.Parallel()
	healthSrv := grpchealth.NewServer()
	grpcs := make([]*grpc.Server, 0, 2)
	for range 2 {
		lis, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		g := newGRPC(&authv3.UnimplementedAuthorizationServer{}, healthSrv)
		go func() { _ = g.Serve(lis) }()
		grpcs = append(grpcs, g)
		// A client that connects and never sends the HTTP/2 preface; the server's SETTINGS frame shows that the
		// server accepted it and waits in the connection setup.
		raw, err := (&net.Dialer{}).DialContext(t.Context(), "tcp", lis.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = raw.Close() })
		if _, err := raw.Read(make([]byte, 9)); err != nil {
			t.Fatalf("read the server's first frame: %v", err)
		}
	}
	start := time.Now()
	if errs := stopAll(t.Context(), stopTimeout, grpcs, []*http.Server{{}, {}}); errors.Join(errs...) != nil {
		t.Fatalf("stop: %v", errs)
	}
	if took := time.Since(start); took > handshakeTimeout+time.Second || took >= stopTimeout {
		t.Errorf("stopping two servers with a pending handshake each took %s, want at most the handshake timeout %s, within the stop budget %s",
			took, handshakeTimeout, stopTimeout)
	}
}

// The configured algorithms reach the verifier: an ES256 token passes only where jwt.algorithms lists ES256, and the
// start logs the list in effect.
func TestAlgorithmsReachTheVerifier(t *testing.T) {
	t.Parallel()
	idp := fakes.NewIdPFor(t, "ES256")
	cases := []struct {
		name, setting, logged string
		want                  bool
	}{
		{"default", "", `"algorithms":["RS256"]`, false},
		{"ES256 listed", "  algorithms: [ES256]\n", `"algorithms":["ES256"]`, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			cfg, err := config.Parse([]byte("jwt:\n  issuer: "+fakes.Issuer+"\n  jwksUrl: "+idp.KeySetURL()+"\n"+
				"  jwksHostHeader: "+fakes.PublicHost+"\n  audience: any\n  allowPlaintext: true\n"+c.setting+
				"apiKey:\n  validatorUrl: http://127.0.0.1:1\n  allowPlaintext: true\nticket:\n  redisAddr: \"\"\n"), func(string) string { return "" })
			if err != nil {
				t.Fatal(err)
			}
			var buf bytes.Buffer
			s, err := newService(cfg, slog.New(slog.NewJSONHandler(&buf, nil)))
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(buf.String(), c.logged) || !strings.Contains(buf.String(), `"setting":"jwt.algorithms"`) {
				t.Errorf("start log lacks %s:\n%s", c.logged, buf.String())
			}
			claims := fakes.Claims("user-1")
			claims["aud"] = "any"
			resp, err := s.authz.Check(t.Context(), &authv3.CheckRequest{Attributes: &authv3.AttributeContext{
				Request: &authv3.AttributeContext_Request{Http: &authv3.AttributeContext_HttpRequest{
					Method: http.MethodGet, Path: "/api", Headers: map[string]string{"authorization": "Bearer " + idp.Token(t, claims)},
				}},
			}})
			if err != nil {
				t.Fatal(err)
			}
			if got := resp.GetOkResponse() != nil; got != c.want {
				t.Fatalf("allowed %t, want %t: %v", got, c.want, resp)
			}
		})
	}
}

// The configured claim names reach the JWT mode, and the start logs the names in effect.
func TestClaimsReachTheJWTMode(t *testing.T) {
	t.Parallel()
	idp := fakes.NewIdP(t)
	cases := []struct {
		name, setting string
		logged        []string
		claims        map[string]any
		want          map[string]string
	}{
		{
			"defaults without a project", "",
			[]string{`"userId":"sub"`, `"roles":""`},
			map[string]any{fakes.RolesClaim: map[string]any{"admin": true}},
			map[string]string{"x-user-id": "user-1"},
		},
		{
			"defaults with a project", "  projectId: \"" + fakes.ProjectID + "\"\n",
			[]string{`"roles":"` + fakes.RolesClaim + `"`},
			map[string]any{fakes.RolesClaim: map[string]any{"admin": true}},
			map[string]string{"x-user-id": "user-1", "x-user-roles": "admin"},
		},
		{
			"neutral names", "  claims:\n    userId: uid\n    companyId: tenant_id\n    roles: roles\n",
			[]string{`"userId":"uid"`, `"companyId":"tenant_id"`, `"roles":"roles"`},
			map[string]any{"uid": "u-2", "tenant_id": "t1", "roles": []any{"b", "a"}},
			map[string]string{"x-user-id": "u-2", "x-company-id": "t1", "x-user-roles": "a,b"},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			cfg, err := config.Parse([]byte("jwt:\n  issuer: "+fakes.Issuer+"\n  jwksUrl: "+idp.KeySetURL()+"\n"+
				"  jwksHostHeader: "+fakes.PublicHost+"\n  allowPlaintext: true\n"+c.setting+
				"apiKey:\n  validatorUrl: http://127.0.0.1:1\n  allowPlaintext: true\nticket:\n  redisAddr: \"\"\n"), func(string) string { return "" })
			if err != nil {
				t.Fatal(err)
			}
			var buf bytes.Buffer
			s, err := newService(cfg, slog.New(slog.NewJSONHandler(&buf, nil)))
			if err != nil {
				t.Fatal(err)
			}
			for _, l := range append(c.logged, `"setting":"jwt.claims"`) {
				if !strings.Contains(buf.String(), l) {
					t.Errorf("start log lacks %s:\n%s", l, buf.String())
				}
			}
			claims := jwt.MapClaims{"iss": fakes.Issuer, "sub": "user-1", "exp": time.Now().Add(time.Minute).Unix()}
			maps.Copy(claims, c.claims)
			resp, err := s.authz.Check(t.Context(), &authv3.CheckRequest{Attributes: &authv3.AttributeContext{
				Request: &authv3.AttributeContext_Request{Http: &authv3.AttributeContext_HttpRequest{
					Method: http.MethodGet, Path: "/api", Headers: map[string]string{"authorization": "Bearer " + idp.Token(t, claims)},
				}},
			}})
			if err != nil {
				t.Fatal(err)
			}
			got := map[string]string{}
			for _, h := range resp.GetOkResponse().GetHeaders() {
				got[h.GetHeader().GetKey()] = h.GetHeader().GetValue()
			}
			if !maps.Equal(got, c.want) {
				t.Errorf("headers set %v, want %v (%v)", got, c.want, resp)
			}
		})
	}
}
