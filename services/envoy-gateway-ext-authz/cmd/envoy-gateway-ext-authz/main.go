// Command envoy-gateway-ext-authz serves Envoy's external authorization API on one gRPC port, deciding each request in
// the auth mode its route names, plus health and metrics.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	authv3 "github.com/envoyproxy/go-control-plane/envoy/service/auth/v3"
	"google.golang.org/grpc"
	"google.golang.org/grpc/health"
	healthv1 "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/keepalive"

	"github.com/Unique-AG/envoy-gateway-extensions/services/envoy-gateway-ext-authz/internal/authz"
	"github.com/Unique-AG/envoy-gateway-extensions/services/envoy-gateway-ext-authz/internal/authz/apikey"
	"github.com/Unique-AG/envoy-gateway-extensions/services/envoy-gateway-ext-authz/internal/authz/authmode"
	"github.com/Unique-AG/envoy-gateway-extensions/services/envoy-gateway-ext-authz/internal/authz/jwt"
	"github.com/Unique-AG/envoy-gateway-extensions/services/envoy-gateway-ext-authz/internal/authz/jwt/wsticket"
	"github.com/Unique-AG/envoy-gateway-extensions/services/envoy-gateway-ext-authz/internal/config"
	"github.com/Unique-AG/envoy-gateway-extensions/services/envoy-gateway-ext-authz/internal/metrics"
)

// stopTimeout bounds the wait for the calls in flight once the listeners are closed, for all servers together, so the
// shutdown delay plus this stays inside the pod's termination grace period.
const stopTimeout = 10 * time.Second

// handshakeTimeout bounds a gRPC connection's setup. Both stops wait for every pending setup, so it stays below
// stopTimeout: a client that connects and never sends its HTTP/2 preface cannot hold the shutdown past the deadline.
const handshakeTimeout = 5 * time.Second

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	err := run(ctx, os.Args[1:], os.Getenv, os.Stderr)
	stop()
	if err != nil {
		fmt.Fprintf(os.Stderr, "envoy-gateway-ext-authz: %v\n", err)
		os.Exit(1)
	}
}

// options are the command-line flags.
type options struct {
	config        string
	grpcAddr      string
	metricsAddr   string
	healthAddr    string
	shutdownDelay time.Duration
}

func parseFlags(args []string, out io.Writer) (options, error) {
	var o options
	fs := flag.NewFlagSet("envoy-gateway-ext-authz", flag.ContinueOnError)
	fs.SetOutput(out)
	fs.StringVar(&o.config, "config", "/etc/envoy-gateway-ext-authz/config.yaml", "path of the YAML configuration file")
	fs.StringVar(&o.grpcAddr, "grpc-addr", ":9001", "gRPC address of ext_authz and the gRPC health service")
	fs.StringVar(&o.metricsAddr, "metrics-addr", ":9090", "HTTP address of /metrics")
	fs.StringVar(&o.healthAddr, "health-addr", ":8081", "HTTP address of /healthz (liveness) and /readyz (readiness)")
	fs.DurationVar(&o.shutdownDelay, "shutdown-delay", 5*time.Second,
		"after SIGTERM, how long the service keeps answering while unready before it closes its listeners")
	fs.Usage = func() {
		fmt.Fprint(fs.Output(), "Usage: envoy-gateway-ext-authz [flags]\n\nFlags:\n")
		fs.PrintDefaults()
		fmt.Fprint(fs.Output(), "\n"+config.Reference())
	}
	if err := fs.Parse(args); err != nil {
		return o, fmt.Errorf("parse the flags: %w", err)
	}
	if fs.NArg() > 0 {
		return o, fmt.Errorf("unexpected arguments %q", fs.Args())
	}
	return o, nil
}

// run reads the flags and the configuration, listens on every port and serves until ctx ends.
func run(ctx context.Context, args []string, getenv func(string) string, stderr io.Writer) error {
	o, err := parseFlags(args, stderr)
	if errors.Is(err, flag.ErrHelp) {
		return nil
	}
	if err != nil {
		return err
	}
	cfg, err := config.Load(o.config, getenv)
	if err != nil {
		return err
	}
	log := slog.New(slog.NewJSONHandler(stderr, &slog.HandlerOptions{Level: cfg.LogLevel()}))
	ls, err := listen(ctx, o)
	if err != nil {
		return err
	}
	return serve(ctx, cfg, ls, log, o.shutdownDelay)
}

// listeners of the three ports, in the order of the flags.
type listeners struct {
	grpc, metrics, health net.Listener
}

func listen(ctx context.Context, o options) (listeners, error) {
	var lc net.ListenConfig
	var ls listeners
	targets := []struct {
		addr string
		dst  *net.Listener
	}{{o.grpcAddr, &ls.grpc}, {o.metricsAddr, &ls.metrics}, {o.healthAddr, &ls.health}}
	for i, t := range targets {
		l, err := lc.Listen(ctx, "tcp", t.addr)
		if err != nil {
			for _, done := range targets[:i] {
				_ = (*done.dst).Close()
			}
			return listeners{}, fmt.Errorf("listen on %s: %w", t.addr, err)
		}
		*t.dst = l
	}
	return ls, nil
}

// service is everything serve runs, built from the configuration.
type service struct {
	authz   *authz.Server
	metrics *metrics.Metrics
	closers []func() error
}

// plaintextConnections names each dependency the configuration reaches without TLS, with the key that allows it.
func plaintextConnections(cfg config.Config) [][2]string {
	var out [][2]string
	isHTTP := func(raw string) bool {
		u, err := url.Parse(raw)
		return err == nil && u.Scheme == "http"
	}
	if cfg.JWT.AllowPlaintext && isHTTP(cfg.JWT.JWKSURL) {
		out = append(out, [2]string{"key set", "jwt.allowPlaintext"})
	}
	if cfg.APIKey.AllowPlaintext && isHTTP(cfg.APIKey.ValidatorURL) {
		out = append(out, [2]string{"API key validator", "apiKey.allowPlaintext"})
	}
	if cfg.Ticket.AllowPlaintext && cfg.TicketsEnabled() {
		out = append(out, [2]string{"ticket store", "ticket.allowPlaintext"})
	}
	return out
}

func newService(cfg config.Config, log *slog.Logger) (*service, error) {
	// Only the connection and the key are logged: an address may carry credentials.
	for _, c := range plaintextConnections(cfg) {
		log.Warn("connection without TLS: credentials and records cross the network unencrypted; use it only on a trusted, access-controlled network",
			"connection", c[0], "setting", c[1])
	}
	log.Info("accepted token algorithms", "algorithms", cfg.JWT.Algorithms, "setting", "jwt.algorithms")
	if cfg.JWT.Audience == "" {
		log.Warn("jwt.audience is not set: every token the issuer signs is accepted, also one issued for another client",
			"setting", "jwt.audience")
	}
	dep := cfg.Timeouts.Dependency.D()
	client := &http.Client{Transport: &http.Transport{
		DialContext:           (&net.Dialer{Timeout: dep, KeepAlive: 30 * time.Second}).DialContext,
		MaxIdleConns:          64,
		MaxIdleConnsPerHost:   16,
		IdleConnTimeout:       60 * time.Second,
		TLSHandshakeTimeout:   dep,
		ResponseHeaderTimeout: dep,
		ForceAttemptHTTP2:     true,
	}}
	s := &service{metrics: metrics.New()}
	common := authz.Common{Metrics: s.metrics, Log: log, DependencyTimeout: dep}
	jwtOpts := jwt.Options{
		Common: common,
		Verifier: jwt.NewVerifier(jwt.VerifierConfig{
			Issuer: cfg.JWT.Issuer, Algorithms: cfg.JWT.Algorithms, Audience: cfg.JWT.Audience, URL: cfg.JWT.JWKSURL,
			HostHeader: cfg.JWT.JWKSHostHeader, Leeway: cfg.JWT.AllowedSkew.D(), RefetchGrace: cfg.JWT.RefetchGrace.D(),
			Timeout: dep, Client: client, AllowPlaintext: cfg.JWT.AllowPlaintext,
		}),
		ProjectID: cfg.JWT.ProjectID,
		Claims: jwt.Claims{
			UserID: cfg.JWT.Claims.UserID, CompanyID: cfg.JWT.Claims.CompanyID, CompanyName: cfg.JWT.Claims.CompanyName,
			CompanyDomain: cfg.JWT.Claims.CompanyDomain, Roles: cfg.JWT.Claims.Roles,
		},
	}
	// An empty roles claim means no roles header: the claim needs jwt.projectId, which is not set.
	names := jwtOpts.Claims.Effective(jwtOpts.ProjectID)
	log.Info("identity claims", "userId", names.UserID, "companyId", names.CompanyID, "companyName", names.CompanyName,
		"companyDomain", names.CompanyDomain, "roles", names.Roles, "setting", "jwt.claims")
	if cfg.TicketsEnabled() {
		if n := len(cfg.Ticket.RedisClusterNodes); n > 0 {
			log.Info("ticket store", "topology", "cluster", "seedNodes", n, "setting", "ticket.redisClusterNodes")
		} else {
			log.Info("ticket store", "topology", "single endpoint", "setting", "ticket.redisAddr")
		}
		store, err := wsticket.NewRedisStore(wsticket.RedisConfig{
			Addr: cfg.Ticket.RedisAddr, ClusterNodes: cfg.Ticket.RedisClusterNodes, Username: cfg.Ticket.RedisUsername,
			Password: cfg.Secrets.RedisPassword, DB: cfg.Ticket.RedisDB, Timeout: dep,
			CAFile: cfg.Ticket.RedisCAFile, Plaintext: cfg.Ticket.AllowPlaintext,
		})
		if err != nil {
			return nil, fmt.Errorf("set up the ticket store: %w", err)
		}
		s.closers = append(s.closers, store.Close)
		jwtOpts.Tickets = &jwt.Tickets{
			Service: wsticket.New(wsticket.Config{
				Secret: []byte(cfg.Secrets.TicketRecordSecret), TTL: cfg.Ticket.TTL.D(), KeyPrefix: cfg.Ticket.KeyPrefix,
			}, store),
			MintPathSuffix:     cfg.Ticket.MintPathSuffix,
			RedeemPaths:        cfg.Ticket.RedeemPaths,
			RedeemPathSuffixes: cfg.Ticket.RedeemPathSuffixes,
			AllowedOrigins:     cfg.Ticket.AllowedOrigins,
		}
	}
	apiOpts := apikey.Options{Common: common, StripQueryKey: cfg.APIKey.StripQueryKey}
	// The API key validator is the API-key mode's only dependency, so its timeout bounds the Check.
	apiOpts.DependencyTimeout = cfg.APIKey.Timeout.D()
	c, err := apikey.NewClient(cfg.APIKey.ValidatorURL, cfg.Secrets.APIKeyValidatorToken, cfg.APIKey.Timeout.D(), client,
		cfg.APIKey.AllowPlaintext)
	if err != nil {
		return nil, fmt.Errorf("set up the API-key mode: %w", err)
	}
	apiOpts.Client = c
	router, err := authmode.New(authmode.Options{
		JWT:    authmode.Mode{Decider: jwt.New(jwtOpts), Timeout: dep},
		APIKey: authmode.Mode{Decider: apikey.New(apiOpts), Timeout: apiOpts.DependencyTimeout},
		Grants: cfg.Routes.AllowedModes,
	})
	if err != nil {
		return nil, fmt.Errorf("set up the route modes: %w", err)
	}
	log.Info("route mode grants", "allowedModes", cfg.Routes.AllowedModes, "setting", "routes.allowedModes")
	s.authz = authz.NewRouterServer(common, router)
	return s, nil
}

// serve runs the servers on ls until ctx ends, then turns unready, waits delay and stops them gracefully.
func serve(ctx context.Context, cfg config.Config, ls listeners, log *slog.Logger, delay time.Duration) error {
	svc, err := newService(cfg, log)
	if err != nil {
		for _, l := range []net.Listener{ls.grpc, ls.metrics, ls.health} {
			_ = l.Close()
		}
		return err
	}
	healthSrv := health.NewServer()
	grpcSrv := newGRPC(svc.authz, healthSrv)
	var ready atomic.Bool
	metricsMux := http.NewServeMux()
	metricsMux.Handle("GET /metrics", svc.metrics.Handler())
	healthMux := http.NewServeMux()
	healthMux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "ok\n") })
	healthMux.HandleFunc("GET /readyz", func(w http.ResponseWriter, _ *http.Request) {
		if !ready.Load() {
			http.Error(w, "shutting down", http.StatusServiceUnavailable)
			return
		}
		_, _ = io.WriteString(w, "ok\n")
	})
	httpMetrics := &http.Server{Handler: metricsMux, ReadHeaderTimeout: 5 * time.Second}
	httpHealth := &http.Server{Handler: healthMux, ReadHeaderTimeout: 5 * time.Second}

	errc := make(chan error, 3)
	go func() { errc <- grpcSrv.Serve(ls.grpc) }()
	go func() { errc <- httpMetrics.Serve(ls.metrics) }()
	go func() { errc <- httpHealth.Serve(ls.health) }()
	ready.Store(true)
	log.Info("serving", "grpc", ls.grpc.Addr().String(),
		"metrics", ls.metrics.Addr().String(), "health", ls.health.Addr().String(), "tickets", cfg.TicketsEnabled())

	var failed error
	pending := cap(errc)
	select {
	case <-ctx.Done():
		log.Info("shutting down", "delay", delay)
		ready.Store(false)
		healthSrv.Shutdown()
		time.Sleep(delay)
	case failed = <-errc:
		pending--
		ready.Store(false)
		healthSrv.Shutdown()
	}
	errs := append([]error{failed},
		stopAll(context.WithoutCancel(ctx), stopTimeout, []*grpc.Server{grpcSrv}, []*http.Server{httpMetrics, httpHealth})...)
	for range pending {
		if err := <-errc; err != nil && !errors.Is(err, http.ErrServerClosed) {
			errs = append(errs, fmt.Errorf("serve: %w", err))
		}
	}
	for _, c := range svc.closers {
		errs = append(errs, c())
	}
	return errors.Join(errs...)
}

// newGRPC serves ext_authz and the standard health service.
func newGRPC(srv authv3.AuthorizationServer, healthSrv healthv1.HealthServer) *grpc.Server {
	g := grpc.NewServer(
		grpc.ConnectionTimeout(handshakeTimeout),
		// Envoy may keep its connection open without streams and ping it.
		grpc.KeepaliveEnforcementPolicy(keepalive.EnforcementPolicy{MinTime: 10 * time.Second, PermitWithoutStream: true}),
	)
	authv3.RegisterAuthorizationServer(g, srv)
	healthv1.RegisterHealthServer(g, healthSrv)
	return g
}

// stopAll stops every server at once and waits for their calls in flight, all of them together within timeout.
func stopAll(ctx context.Context, timeout time.Duration, grpcs []*grpc.Server, https []*http.Server) []error {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	errs := make([]error, len(https))
	var wg sync.WaitGroup
	for _, g := range grpcs {
		wg.Go(func() { stopGRPC(ctx, g) })
	}
	for i, srv := range https {
		wg.Go(func() {
			if err := srv.Shutdown(ctx); err != nil {
				errs[i] = fmt.Errorf("stop the HTTP server: %w", err)
			}
		})
	}
	wg.Wait()
	return errs
}

// stopGRPC waits for the calls in flight until ctx ends, then closes the rest.
func stopGRPC(ctx context.Context, g *grpc.Server) {
	done := make(chan struct{})
	go func() {
		g.GracefulStop()
		close(done)
	}()
	select {
	case <-done:
	case <-ctx.Done():
		g.Stop()
		<-done
	}
}
