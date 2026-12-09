package sandbox

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

type failingResolver struct{ calls int }

func (r *failingResolver) LookupHost(context.Context, string) ([]string, error) {
	r.calls++
	return nil, errors.New("no such host (stub)")
}

type fixedResolver struct{}

func (fixedResolver) LookupHost(context.Context, string) ([]string, error) {
	return []string{"127.0.0.1"}, nil
}

// testCA issues a CA and a server certificate for hosts.
func testCA(t *testing.T, hosts ...string) (caPEM []byte, cert tls.Certificate) {
	t.Helper()
	caKey, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	caTmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "suite test CA"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		IsCA:                  true,
		KeyUsage:              x509.KeyUsageCertSign,
		BasicConstraintsValid: true,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTmpl, caTmpl, &caKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	ca, _ := x509.ParseCertificate(caDER)
	leafKey, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	leafTmpl := &x509.Certificate{
		SerialNumber: big.NewInt(2),
		Subject:      pkix.Name{CommonName: hosts[0]},
		DNSNames:     hosts,
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	leafDER, err := x509.CreateCertificate(rand.Reader, leafTmpl, ca, &leafKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER}),
		tls.Certificate{Certificate: [][]byte{leafDER}, PrivateKey: leafKey}
}

func TestFailingResolverDialsFallbackWithHostAndServerName(t *testing.T) {
	t.Parallel()
	const host = "gateway.sandbox.test"
	caPEM, cert := testCA(t, host)
	type seen struct{ host, sni string }
	got := make(chan seen, 1)
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got <- seen{host: r.Host, sni: r.TLS.ServerName}
		_, _ = io.WriteString(w, "ok")
	}))
	srv.TLS = &tls.Config{Certificates: []tls.Certificate{cert}}
	srv.StartTLS()
	defer srv.Close()
	_, port, _ := net.SplitHostPort(srv.Listener.Addr().String())

	cfg, err := LoadConfig(env(map[string]string{
		"GATEWAY_DOMAIN":        "sandbox.test",
		"GATEWAY_PORT":          port,
		"GATEWAY_FALLBACK_ADDR": srv.Listener.Addr().String(),
	}))
	if err != nil {
		t.Fatal(err)
	}
	resolver := &failingResolver{}
	path, err := ChooseDialPath(context.Background(), cfg, resolver)
	if err != nil {
		t.Fatal(err)
	}
	var logged strings.Builder
	fmt.Fprintf(&logged, "%s", path)
	if path.Kind != PathFallback || resolver.calls != 1 {
		t.Fatalf("path %+v after %d lookups", path, resolver.calls)
	}
	for _, want := range []string{"fallback", srv.Listener.Addr().String(), "cannot resolve " + host} {
		if !strings.Contains(logged.String(), want) {
			t.Errorf("log line %q does not name %q", logged.String(), want)
		}
	}

	roots := x509.NewCertPool()
	roots.AppendCertsFromPEM(caPEM)
	resp, err := NewHTTPClient(path, roots, true).Get(cfg.URL(host, "/probe"))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	s := <-got
	if s.host != net.JoinHostPort(host, port) {
		t.Errorf("Host header %q, want %s:%s", s.host, host, port)
	}
	if s.sni != host {
		t.Errorf("TLS ServerName %q, want %q", s.sni, host)
	}
}

func TestDialPathPrefersAddrThenDNS(t *testing.T) {
	t.Parallel()
	cfg := Config{Hosts: Hosts{Services: "gateway.sandbox.test"}, Addr: "10.0.0.1:443", FallbackAddr: "127.0.0.1:8443"}
	path, err := ChooseDialPath(context.Background(), cfg, &failingResolver{})
	if err != nil || path.Kind != PathAddr || path.Addr != "10.0.0.1:443" {
		t.Fatalf("GATEWAY_ADDR: %+v %v", path, err)
	}
	cfg.Addr = ""
	path, err = ChooseDialPath(context.Background(), cfg, fixedResolver{})
	if err != nil || path.Kind != PathDNS || path.Addr != "" || !strings.HasPrefix(path.String(), "dial path: dns") {
		t.Fatalf("dns: %+v %v", path, err)
	}
	cfg.FallbackAddr = ""
	if _, err := ChooseDialPath(context.Background(), cfg, &failingResolver{}); err == nil ||
		!strings.Contains(err.Error(), "GATEWAY_FALLBACK_ADDR is not set") {
		t.Fatalf("no fallback: %v", err)
	}
}

func TestClientRejectsUnknownCA(t *testing.T) {
	t.Parallel()
	const host = "gateway.sandbox.test"
	_, cert := testCA(t, host)
	otherCA, _ := testCA(t, "other.test")
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	srv.TLS = &tls.Config{Certificates: []tls.Certificate{cert}}
	srv.StartTLS()
	defer srv.Close()
	roots := x509.NewCertPool()
	roots.AppendCertsFromPEM(otherCA)
	path := DialPath{Kind: PathFallback, Addr: srv.Listener.Addr().String()}
	resp, err := NewHTTPClient(path, roots, false).Get("https://" + host + "/")
	if err == nil {
		resp.Body.Close()
		t.Fatal("a certificate from another CA was accepted")
	}
}
