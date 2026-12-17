package wsticket

import (
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"

	"github.com/Unique-AG/envoy-gateway-extensions/services/envoy-gateway-ext-authz/internal/testutil/fakes"
)

// BenchmarkTicket mints and redeems against miniredis over the real Redis client, and against the in-memory store,
// which leaves the record's MAC and JSON alone.
func BenchmarkTicket(b *testing.B) {
	id := Identity{UserID: "user-1", CompanyID: "example-company", CompanyName: "Example Company", CompanyDomain: "example.test", Roles: []string{"api.read", "api.write"}}
	stores := []struct {
		name  string
		store func(*testing.B) Store
	}{
		{"miniredis", func(b *testing.B) Store {
			b.Helper()
			store, err := NewRedisStore(RedisConfig{Addr: miniredis.RunT(b).Addr(), Timeout: time.Second, Plaintext: true})
			if err != nil {
				b.Fatal(err)
			}
			b.Cleanup(func() { _ = store.Close() })
			return store
		}},
		{"in_memory", func(*testing.B) Store { return fakes.NewStore(nil) }},
	}
	for _, s := range stores {
		b.Run(s.name+"/mint", func(b *testing.B) {
			svc := New(Config{Secret: []byte("record-secret-of-the-benchmarks"), TTL: 20 * time.Second, KeyPrefix: "ws_ticket:"}, s.store(b))
			b.ReportAllocs()
			for b.Loop() {
				if _, err := svc.Mint(b.Context(), id); err != nil {
					b.Fatal(err)
				}
			}
		})
		b.Run(s.name+"/mint_and_redeem", func(b *testing.B) {
			svc := New(Config{Secret: []byte("record-secret-of-the-benchmarks"), TTL: 20 * time.Second, KeyPrefix: "ws_ticket:"}, s.store(b))
			b.ReportAllocs()
			for b.Loop() {
				t, err := svc.Mint(b.Context(), id)
				if err != nil {
					b.Fatal(err)
				}
				if _, err := svc.Redeem(b.Context(), t); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
