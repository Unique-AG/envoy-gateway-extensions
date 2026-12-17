// Command mock-services runs the role chosen by MOCK_ROLE.
package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/Unique-AG/envoy-gateway-extensions/test/mock-services/internal/apikeyvalidator"
	"github.com/Unique-AG/envoy-gateway-extensions/test/mock-services/internal/backend"
	"github.com/Unique-AG/envoy-gateway-extensions/test/mock-services/internal/guide"
	"github.com/Unique-AG/envoy-gateway-extensions/test/mock-services/internal/hostproxy"
	"github.com/Unique-AG/envoy-gateway-extensions/test/mock-services/internal/idp"
	"github.com/Unique-AG/envoy-gateway-extensions/test/mock-services/internal/idpsetup"
	"github.com/Unique-AG/envoy-gateway-extensions/test/mock-services/internal/webclient"
)

// connHooks is a handler that follows its connections (the backend's idle expiry).
type connHooks interface {
	ConnContext(ctx context.Context, c net.Conn) context.Context
	ConnState(c net.Conn, state http.ConnState)
}

// shutdownDelay is how long the server keeps answering after SIGTERM before it closes its listener.
const shutdownDelay = 3 * time.Second

func main() {
	if err := run(); err != nil {
		log.Fatalf("mock-services: %v", err)
	}
}

func run() error {
	role := os.Getenv("MOCK_ROLE")
	if role == "idp-setup" {
		return runSetup(os.Getenv)
	}
	handler, port, err := newHandler(role, os.Getenv)
	if err != nil {
		return err
	}

	srv := &http.Server{
		Addr:              ":" + port,
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
		MaxHeaderBytes:    1 << 20,
		// No read or write timeout: uploads, slow answers and streams run for minutes.
	}
	if hooks, ok := handler.(connHooks); ok {
		srv.ConnContext, srv.ConnState = hooks.ConnContext, hooks.ConnState
	}
	// A gateway sends the gRPC calls of a GRPCRoute to the backend over HTTP/2 without TLS.
	if _, ok := handler.(*backend.Server); ok {
		srv.Protocols = new(http.Protocols)
		srv.Protocols.SetHTTP1(true)
		srv.Protocols.SetUnencryptedHTTP2(true)
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	var lc net.ListenConfig
	ln, err := lc.Listen(ctx, "tcp", srv.Addr)
	if err != nil {
		return fmt.Errorf("listen on %s: %w", srv.Addr, err)
	}
	//nolint:gosec // G706: %q quotes the environment values, so they cannot forge log lines.
	log.Printf("role %q listening on %q", role, srv.Addr)
	return serve(ctx, srv, ln, shutdownDelay)
}

// runSetup is the one-shot role: it provisions the identity provider named by the config file and exits.
func runSetup(getenv env) error {
	path, err := required(getenv, "MOCK_SETUP_CONFIG")
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	if err := idpsetup.Run(ctx, path); err != nil {
		return fmt.Errorf("idp-setup: %w", err)
	}
	return nil
}

// serve answers on ln until ctx ends, keeps answering for delay (a gateway learns of a stopped pod a second or two
// late), then shuts down and returns only after the requests in flight finished or 5 s passed.
func serve(ctx context.Context, srv *http.Server, ln net.Listener, delay time.Duration) error {
	done := make(chan error, 1)
	go func() {
		<-ctx.Done()
		time.Sleep(delay)
		// ctx is already done here; the shutdown gets its own deadline.
		shutdown, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		done <- srv.Shutdown(shutdown)
	}()
	if err := srv.Serve(ln); !errors.Is(err, http.ErrServerClosed) {
		return fmt.Errorf("serve: %w", err)
	}
	return <-done
}

// newHandler builds the handler of role from the MOCK_ variables and returns it with its listen port; a missing or
// malformed variable fails here, before the server starts.
func newHandler(role string, getenv env) (http.Handler, string, error) {
	var handler http.Handler
	defaultPort := "8080"
	switch role {
	case "backend":
		cfg, err := backendConfig(getenv)
		if err != nil {
			return nil, "", err
		}
		handler = backend.New(cfg)
	case "idp":
		cfg, err := idpConfig(getenv)
		if err != nil {
			return nil, "", err
		}
		srv, err := idp.New(cfg)
		if err != nil {
			return nil, "", err
		}
		handler = srv
	case "api-key-validator":
		srv, err := apikeyvalidator.New()
		if err != nil {
			return nil, "", err
		}
		handler, defaultPort = srv, "8088"
	case "hostproxy":
		target, err := required(getenv, "MOCK_PROXY_TARGET")
		if err != nil {
			return nil, "", err
		}
		if handler, err = hostproxy.New(target); err != nil {
			return nil, "", err
		}
	case "webclient":
		cfg, err := webclientConfig(getenv)
		if err != nil {
			return nil, "", err
		}
		srv, err := webclient.New(cfg)
		if err != nil {
			return nil, "", err
		}
		handler = srv
	case "guide":
		cfg, err := guideConfig(getenv)
		if err != nil {
			return nil, "", err
		}
		srv, err := guide.New(cfg)
		if err != nil {
			return nil, "", err
		}
		handler = srv
	default:
		return nil, "", fmt.Errorf("MOCK_ROLE must be backend, idp, api-key-validator, webclient, guide, hostproxy or idp-setup, got %q", role)
	}
	port, err := listenPort(getenv, defaultPort)
	if err != nil {
		return nil, "", err
	}
	return handler, port, nil
}
