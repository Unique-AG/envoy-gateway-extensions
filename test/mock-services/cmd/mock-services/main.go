// Command mock-services runs one of the sandbox roles chosen by SANDBOX_ROLE:
// backend, idp or apprepo.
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
	"strconv"
	"syscall"
	"time"

	"github.com/Unique-AG/envoy-gateway-extensions/test/mock-services/internal/apprepo"
	"github.com/Unique-AG/envoy-gateway-extensions/test/mock-services/internal/backend"
	"github.com/Unique-AG/envoy-gateway-extensions/test/mock-services/internal/idp"
)

// shutdownDelay is how long the server keeps answering after SIGTERM before it closes its listener.
const shutdownDelay = 3 * time.Second

func main() {
	if err := run(); err != nil {
		log.Fatalf("mock-services: %v", err)
	}
}

func run() error {
	role := os.Getenv("SANDBOX_ROLE")
	handler, defaultPort, err := newHandler(role)
	if err != nil {
		return err
	}
	port := getenv("SANDBOX_PORT", defaultPort)

	srv := &http.Server{
		Addr:              ":" + port,
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
		MaxHeaderBytes:    1 << 20,
		// No read or write timeout: uploads, slow answers and streams run for minutes.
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

func newHandler(role string) (http.Handler, string, error) {
	switch role {
	case "backend":
		instance := getenv("SANDBOX_INSTANCE", "")
		if instance == "" {
			instance, _ = os.Hostname()
		}
		limit, err := strconv.ParseInt(getenv("SANDBOX_UPLOAD_LIMIT", "536870912"), 10, 64)
		if err != nil {
			return nil, "", fmt.Errorf("SANDBOX_UPLOAD_LIMIT must be a byte count: %w", err)
		}
		if limit < 0 {
			return nil, "", fmt.Errorf("SANDBOX_UPLOAD_LIMIT must be a byte count, got %d", limit)
		}
		return backend.New(backend.Config{Instance: instance, UploadLimit: limit}), "8080", nil
	case "idp":
		srv, err := idp.New(idp.Config{
			Issuer:    getenv("SANDBOX_IDP_ISSUER", idp.DefaultIssuer),
			ProjectID: getenv("SANDBOX_IDP_PROJECT_ID", idp.DefaultProjectID),
		})
		return srv, "8080", err
	case "apprepo":
		srv, err := apprepo.New()
		return srv, "8088", err
	default:
		return nil, "", fmt.Errorf("SANDBOX_ROLE must be backend, idp or apprepo, got %q", role)
	}
}

func getenv(name, def string) string {
	if value := os.Getenv(name); value != "" {
		return value
	}
	return def
}
