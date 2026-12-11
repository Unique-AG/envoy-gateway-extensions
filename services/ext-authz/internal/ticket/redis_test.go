package ticket

import (
	"crypto/tls"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
)

// plaintextStore is a store without TLS, as miniredis.RunT serves.
func plaintextStore(t *testing.T, cfg RedisConfig) *RedisStore {
	t.Helper()
	cfg.Plaintext = true
	store, err := NewRedisStore(cfg)
	if err != nil {
		t.Fatalf("new store: %v", err)
	}
	return store
}

// tlsRedis runs miniredis behind TLS with the certificate of httptest (valid for 127.0.0.1) and returns the server and a
// PEM file of that certificate, its only CA.
func tlsRedis(t *testing.T) (*miniredis.Miniredis, string) {
	t.Helper()
	ts := httptest.NewUnstartedServer(http.NotFoundHandler())
	ts.StartTLS()
	certs, caPEM := ts.TLS.Certificates, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: ts.Certificate().Raw})
	ts.Close()
	srv := miniredis.NewMiniRedis()
	if err := srv.StartTLS(&tls.Config{Certificates: certs, MinVersion: tls.VersionTLS12}); err != nil {
		t.Fatalf("start miniredis with TLS: %v", err)
	}
	t.Cleanup(srv.Close)
	caFile := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(caFile, caPEM, 0o600); err != nil {
		t.Fatal(err)
	}
	return srv, caFile
}

func TestRedisStoreTLS(t *testing.T) {
	t.Parallel()
	srv, caFile := tlsRedis(t)
	plain := miniredis.RunT(t)
	cases := []struct {
		name   string
		addr   string
		caFile string
		ok     bool
	}{
		{"server certificate signed by the CA file", srv.Addr(), caFile, true},
		{"server certificate unknown to the system roots", srv.Addr(), "", false},
		{"plaintext server", plain.Addr(), caFile, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			store, err := NewRedisStore(RedisConfig{Addr: c.addr, CAFile: c.caFile, Timeout: time.Second})
			if err != nil {
				t.Fatalf("new store: %v", err)
			}
			t.Cleanup(func() { _ = store.Close() })
			if _, err := store.Put(t.Context(), "k", "v", time.Second); (err == nil) != c.ok {
				t.Fatalf("put: %v, want success %t", err, c.ok)
			}
		})
	}
}

func TestNewRedisStoreErrors(t *testing.T) {
	t.Parallel()
	notPEM := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(notPEM, []byte("not a certificate"), 0o600); err != nil {
		t.Fatal(err)
	}
	cases := []struct{ name, addr, caFile string }{
		{"address without port", "redis.test", ""},
		{"missing CA file", "redis.test:6380", filepath.Join(t.TempDir(), "missing.pem")},
		{"CA file without a certificate", "redis.test:6380", notPEM},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			if _, err := NewRedisStore(RedisConfig{Addr: c.addr, CAFile: c.caFile, Timeout: time.Second}); err == nil {
				t.Fatal("want an error")
			}
		})
	}
}

func TestRedisStore(t *testing.T) {
	t.Parallel()
	srv := miniredis.RunT(t)
	srv.RequireAuth("store-password")
	store := plaintextStore(t, RedisConfig{Addr: srv.Addr(), Password: "store-password", DB: 7, Timeout: time.Second})
	t.Cleanup(func() { _ = store.Close() })
	ctx := t.Context()

	stored, err := store.Put(ctx, "ws_ticket:a", "record", 20*time.Second)
	if err != nil || !stored {
		t.Fatalf("first put: %t, %v", stored, err)
	}
	srv.Select(7)
	if ttl := srv.TTL("ws_ticket:a"); ttl != 20*time.Second {
		t.Errorf("TTL %s, want 20s", ttl)
	}
	if stored, err := store.Put(ctx, "ws_ticket:a", "other", time.Minute); err != nil || stored {
		t.Errorf("second put of the same key: %t, %v; want not stored", stored, err)
	}
	value, found, err := store.Take(ctx, "ws_ticket:a")
	if err != nil || !found || value != "record" {
		t.Fatalf("take: %q %t %v", value, found, err)
	}
	if _, found, err := store.Take(ctx, "ws_ticket:a"); err != nil || found {
		t.Errorf("second take: %t %v; want not found", found, err)
	}
	srv.FastForward(21 * time.Second)
	if _, err := store.Put(ctx, "ws_ticket:b", "x", time.Second); err != nil {
		t.Fatal(err)
	}
	srv.FastForward(2 * time.Second)
	if _, found, _ := store.Take(ctx, "ws_ticket:b"); found {
		t.Errorf("a record outlived its TTL")
	}
}

func TestRedisStoreDown(t *testing.T) {
	t.Parallel()
	srv := miniredis.RunT(t)
	store := plaintextStore(t, RedisConfig{Addr: srv.Addr(), Timeout: 200 * time.Millisecond})
	t.Cleanup(func() { _ = store.Close() })
	srv.Close()
	start := time.Now()
	if _, err := store.Put(t.Context(), "k", "v", time.Second); err == nil {
		t.Error("put on a stopped store succeeded")
	}
	if _, _, err := store.Take(t.Context(), "k"); err == nil {
		t.Error("take on a stopped store succeeded")
	}
	if took := time.Since(start); took > 2*time.Second {
		t.Errorf("took %s, want the 200 ms timeout", took)
	}
}

func TestRedisStoreWrongPassword(t *testing.T) {
	t.Parallel()
	srv := miniredis.RunT(t)
	srv.RequireAuth("right")
	store := plaintextStore(t, RedisConfig{Addr: srv.Addr(), Password: "wrong", Timeout: time.Second})
	if _, err := store.Put(t.Context(), "k", "v", time.Second); err == nil {
		t.Error("put with a wrong password succeeded")
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err == nil {
		t.Error("a second close reported no error")
	}
}
