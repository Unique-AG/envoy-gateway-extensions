package backend

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	"google.golang.org/grpc"
	"google.golang.org/grpc/health"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/metadata"
)

// GRPCEchoPrefix names the response header that carries each x- header of a gRPC request back to the client: the health
// service answers only a status, so the identity the gateway added comes back as header metadata.
const GRPCEchoPrefix = "echo-"

// newGRPC returns the gRPC server of the backend: the standard health service, which reports SERVING.
func newGRPC() *grpc.Server {
	srv := grpc.NewServer(grpc.UnaryInterceptor(echoMetadata))
	healthpb.RegisterHealthServer(srv, health.NewServer())
	return srv
}

// isGRPC reports whether r is a gRPC call, which arrives over HTTP/2 only.
func isGRPC(r *http.Request) bool {
	return r.ProtoMajor == 2 && strings.HasPrefix(r.Header.Get("Content-Type"), "application/grpc")
}

func echoMetadata(ctx context.Context, req any, _ *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
	in, _ := metadata.FromIncomingContext(ctx)
	out := metadata.MD{}
	for name, values := range in {
		if strings.HasPrefix(name, "x-") {
			out.Set(GRPCEchoPrefix+name, values...)
		}
	}
	if err := grpc.SetHeader(ctx, out); err != nil {
		return nil, fmt.Errorf("echo the request metadata: %w", err)
	}
	return handler(ctx, req)
}
