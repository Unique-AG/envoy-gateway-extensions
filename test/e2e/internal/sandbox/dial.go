package sandbox

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"net/http"
	"time"
)

// Dial path kinds, named in the log so a run states how it reached the gateway.
const (
	PathDNS      = "dns"
	PathAddr     = "addr"
	PathFallback = "fallback"
)

// Resolver is the part of net.Resolver the dial path decision needs.
type Resolver interface {
	LookupHost(ctx context.Context, host string) ([]string, error)
}

// DialPath says where TCP connections go; the URL, Host header and TLS
// ServerName always stay those of the requested host.
type DialPath struct {
	Kind   string
	Addr   string // empty for PathDNS
	Reason string
}

func (p DialPath) String() string {
	if p.Kind == PathDNS {
		return "dial path: dns (" + p.Reason + ")"
	}
	return fmt.Sprintf("dial path: %s %s (%s)", p.Kind, p.Addr, p.Reason)
}

// ChooseDialPath resolves the services host once: GATEWAY_ADDR wins, then DNS, then GATEWAY_FALLBACK_ADDR (a domain
// without public DNS, public DNS blocked by DNS-rebind protection, or no internet DNS). Without a fallback a resolution failure is an error.
func ChooseDialPath(ctx context.Context, cfg Config, r Resolver) (DialPath, error) {
	if cfg.Addr != "" {
		return DialPath{Kind: PathAddr, Addr: cfg.Addr, Reason: "GATEWAY_ADDR is set"}, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	addrs, err := r.LookupHost(ctx, cfg.Hosts.Services)
	if err == nil && len(addrs) > 0 {
		return DialPath{Kind: PathDNS, Reason: fmt.Sprintf("%s resolves to %v", cfg.Hosts.Services, addrs)}, nil
	}
	if err == nil {
		err = errors.New("no addresses")
	}
	if cfg.FallbackAddr == "" {
		return DialPath{}, fmt.Errorf("cannot resolve %s (%w) and GATEWAY_FALLBACK_ADDR is not set", cfg.Hosts.Services, err)
	}
	return DialPath{
		Kind:   PathFallback,
		Addr:   cfg.FallbackAddr,
		Reason: fmt.Sprintf("cannot resolve %s: %v", cfg.Hosts.Services, err),
	}, nil
}

// NewHTTPClient verifies TLS against roots (nil: system pool), never follows redirects and speaks HTTP/1.1 only, for
// WebSocket upgrades; keepAlive false opens a connection per request to spread requests over gateway replicas.
func NewHTTPClient(path DialPath, roots *x509.CertPool, keepAlive bool) *http.Client {
	dialer := &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}
	transport := &http.Transport{
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			if path.Addr != "" {
				addr = path.Addr
			}
			return dialer.DialContext(ctx, network, addr)
		},
		TLSClientConfig:       &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12},
		TLSHandshakeTimeout:   10 * time.Second,
		DisableKeepAlives:     !keepAlive,
		MaxIdleConnsPerHost:   16,
		IdleConnTimeout:       5 * time.Minute,
		ExpectContinueTimeout: time.Second,
		ForceAttemptHTTP2:     false,
		TLSNextProto:          map[string]func(string, *tls.Conn) http.RoundTripper{},
	}
	return &http.Client{
		Transport: transport,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}
