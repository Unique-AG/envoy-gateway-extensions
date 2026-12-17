package sandbox

import (
	"context"
	"crypto/tls"
	"net"
	"strconv"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
)

// GRPCConn is a gRPC connection to host through the gateway, on the dial path and with the CA of the HTTP client. It is
// closed when the test ends.
func (e *Env) GRPCConn(r *Recorder, host string) *grpc.ClientConn {
	r.Helper()
	dialer := &net.Dialer{Timeout: 10 * time.Second}
	path := e.Path
	conn, err := grpc.NewClient("passthrough:///"+net.JoinHostPort(host, strconv.Itoa(e.Cfg.Port)),
		grpc.WithTransportCredentials(credentials.NewTLS(&tls.Config{RootCAs: e.Roots, ServerName: host, MinVersion: tls.VersionTLS12})),
		grpc.WithContextDialer(func(ctx context.Context, addr string) (net.Conn, error) {
			if path.Addr != "" {
				addr = path.Addr
			}
			return dialer.DialContext(ctx, "tcp", addr)
		}))
	if err != nil {
		r.Fatalf("gRPC client for %s: %v", host, err)
	}
	r.Cleanup(func() { _ = conn.Close() })
	return conn
}
