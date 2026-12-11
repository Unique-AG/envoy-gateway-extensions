package ticket

import (
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
)

func TestRedisStore(t *testing.T) {
	t.Parallel()
	srv := miniredis.RunT(t)
	srv.RequireAuth("store-password")
	store := NewRedisStore(RedisConfig{Addr: srv.Addr(), Password: "store-password", DB: 7, Timeout: time.Second})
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
	store := NewRedisStore(RedisConfig{Addr: srv.Addr(), Timeout: 200 * time.Millisecond})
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
	store := NewRedisStore(RedisConfig{Addr: srv.Addr(), Password: "wrong", Timeout: time.Second})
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
