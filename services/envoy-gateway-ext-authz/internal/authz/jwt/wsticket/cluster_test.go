package wsticket

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"
)

// A real Redis Cluster is the only way to see MOVED and ASK: miniredis answers as a one-node cluster and never
// redirects. make test/redis-cluster runs this test inside the sandbox's cluster.
const (
	envClusterAddrs    = "TEST_REDIS_CLUSTER_ADDRS"
	envClusterPassword = "TEST_REDIS_PASSWORD"
	// redis-cli's password variable, set in the sandbox's Redis pods, so the test needs none of its own there.
	envRedisCLIAuth = "REDISCLI_AUTH"
)

// realCluster is the seed list and password of the cluster under test; the test is skipped without a seed list.
func realCluster(t *testing.T) ([]string, string) {
	t.Helper()
	raw := strings.TrimSpace(os.Getenv(envClusterAddrs))
	if raw == "" {
		t.Skipf("%s is not set: it names the seed nodes (host:port, comma-separated) of a Redis Cluster to test against", envClusterAddrs)
	}
	password := os.Getenv(envClusterPassword)
	if password == "" {
		password = os.Getenv(envRedisCLIAuth)
	}
	return strings.Split(raw, ","), password
}

// clusterAdmin reads and changes the cluster around the store: slot owners, node IDs and the slot migration.
type clusterAdmin struct {
	password string
	cluster  *redis.ClusterClient
	nodes    map[string]*redis.Client // by address as CLUSTER SLOTS announces it
}

func newClusterAdmin(t *testing.T, seeds []string, password string) *clusterAdmin {
	t.Helper()
	a := &clusterAdmin{
		password: password, nodes: map[string]*redis.Client{},
		cluster: redis.NewClusterClient(&redis.ClusterOptions{Addrs: seeds, Password: password, Protocol: 2, DisableIdentity: true}),
	}
	t.Cleanup(func() {
		_ = a.cluster.Close()
		for _, c := range a.nodes {
			_ = c.Close()
		}
	})
	return a
}

// primaries returns the address of every primary, sorted.
func (a *clusterAdmin) primaries(ctx context.Context, t *testing.T) []string {
	t.Helper()
	var mu sync.Mutex
	var out []string
	err := a.cluster.ForEachMaster(ctx, func(_ context.Context, c *redis.Client) error {
		mu.Lock()
		defer mu.Unlock()
		out = append(out, c.Options().Addr)
		return nil
	})
	if err != nil {
		t.Fatalf("list the primaries: %v", err)
	}
	slices.Sort(out)
	return out
}

// node is a plain client of one node: it sees MOVED and ASK as errors instead of following them.
func (a *clusterAdmin) node(addr string) *redis.Client {
	if c, ok := a.nodes[addr]; ok {
		return c
	}
	c := redis.NewClient(&redis.Options{Addr: addr, Password: a.password, Protocol: 2, DisableIdentity: true, MaxRetries: -1})
	a.nodes[addr] = c
	return c
}

// owner is the address of the primary that holds the key's slot, as the cluster says now.
func (a *clusterAdmin) owner(ctx context.Context, t *testing.T, key string) string {
	t.Helper()
	a.cluster.ReloadState(ctx)
	c, err := a.cluster.MasterForKey(ctx, key)
	if err != nil {
		t.Fatalf("owner of %s: %v", key, err)
	}
	return c.Options().Addr
}

func (a *clusterAdmin) id(ctx context.Context, t *testing.T, addr string) string {
	t.Helper()
	id, err := a.node(addr).ClusterMyID(ctx).Result()
	if err != nil {
		t.Fatalf("CLUSTER MYID of %s: %v", addr, err)
	}
	return id
}

func (a *clusterAdmin) do(ctx context.Context, t *testing.T, addr string, args ...any) {
	t.Helper()
	if err := a.node(addr).Do(ctx, args...).Err(); err != nil {
		t.Fatalf("%v on %s: %v", args, addr, err)
	}
}

// holds reports whether the node at addr stores key, asking as a migration's target does when asking is set; a node
// that answers with a redirect (MOVED or ASK) does not hold it, and the redirect is returned.
func (a *clusterAdmin) holds(ctx context.Context, t *testing.T, addr, key string, asking bool) (bool, string) {
	t.Helper()
	pipe := a.node(addr).Pipeline()
	if asking {
		pipe.Do(ctx, "ASKING")
	}
	exists := pipe.Exists(ctx, key)
	_, err := pipe.Exec(ctx)
	if msg := fmt.Sprint(err); strings.HasPrefix(msg, "MOVED ") || strings.HasPrefix(msg, "ASK ") {
		return false, msg
	}
	if err != nil {
		t.Fatalf("EXISTS %s on %s: %v", key, addr, err)
	}
	return exists.Val() == 1, ""
}

// migrate moves an empty slot from one primary to another the way a resharding does: the target imports, the source
// migrates, then every primary learns the new owner. ask runs while both sides are in the middle of the move.
func (a *clusterAdmin) migrate(ctx context.Context, t *testing.T, slot int64, from, to string, ask func()) {
	t.Helper()
	fromID, toID := a.id(ctx, t, from), a.id(ctx, t, to)
	a.do(ctx, t, to, "CLUSTER", "SETSLOT", slot, "IMPORTING", fromID)
	a.do(ctx, t, from, "CLUSTER", "SETSLOT", slot, "MIGRATING", toID)
	if ask != nil {
		ask()
	}
	a.do(ctx, t, to, "CLUSTER", "SETSLOT", slot, "NODE", toID)
	a.do(ctx, t, from, "CLUSTER", "SETSLOT", slot, "NODE", toID)
	for _, p := range a.primaries(ctx, t) {
		if p != from && p != to {
			a.do(ctx, t, p, "CLUSTER", "SETSLOT", slot, "NODE", toID)
		}
	}
}

func clusterStore(t *testing.T, seeds []string, password string, timeout time.Duration) *RedisStore {
	t.Helper()
	store, err := NewRedisStore(RedisConfig{ClusterNodes: seeds, Password: password, Timeout: timeout, Plaintext: true})
	if err != nil {
		t.Fatalf("new store: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store
}

// testKey is a key no other run uses, so runs against the same cluster never meet.
func testKey(name string) string {
	return fmt.Sprintf("ws_ticket:cluster-test:%d:%s", time.Now().UnixNano(), name)
}

func TestRedisStoreRealCluster(t *testing.T) {
	seeds, password := realCluster(t)
	ctx := t.Context()
	admin := newClusterAdmin(t, seeds, password)
	primaries := admin.primaries(ctx, t)
	t.Logf("primaries: %v", primaries)
	if len(primaries) < 2 {
		t.Fatalf("the cluster has %d primary, want at least 2 to see a redirect", len(primaries))
	}

	t.Run("records land on every primary and are taken once", func(t *testing.T) {
		store := clusterStore(t, seeds, password, 2*time.Second)
		keys := map[string][]string{}
		for i := range 300 {
			key := testKey(strconv.Itoa(i))
			if stored, err := store.Put(ctx, key, "record-"+key, time.Minute); err != nil || !stored {
				t.Fatalf("put %s: %t, %v", key, stored, err)
			}
			owner := admin.owner(ctx, t, key)
			if held, _ := admin.holds(ctx, t, owner, key, false); !held {
				t.Fatalf("%s is not on its slot's primary %s", key, owner)
			}
			keys[owner] = append(keys[owner], key)
		}
		for _, p := range primaries {
			t.Logf("%s holds %d of 300 records, for example %s", p, len(keys[p]), keys[p][0])
			if len(keys[p]) == 0 {
				t.Errorf("no record on %s", p)
			}
		}
		for _, owned := range keys {
			for _, key := range owned {
				if value, found, err := store.Take(ctx, key); err != nil || !found || value != "record-"+key {
					t.Fatalf("take %s: %q %t %v", key, value, found, err)
				}
				if _, found, err := store.Take(ctx, key); err != nil || found {
					t.Fatalf("second take of %s: %t %v; want not found", key, found, err)
				}
			}
		}
	})

	t.Run("concurrent takes of one record redeem it once", func(t *testing.T) {
		store := clusterStore(t, seeds, password, 2*time.Second)
		key := testKey("race")
		if stored, err := store.Put(ctx, key, "record", time.Minute); err != nil || !stored {
			t.Fatalf("put: %t, %v", stored, err)
		}
		var found atomic.Int32
		var wg sync.WaitGroup
		for range 32 {
			wg.Go(func() {
				_, ok, err := store.Take(ctx, key)
				if err != nil {
					t.Errorf("take: %v", err)
				}
				if ok {
					found.Add(1)
				}
			})
		}
		wg.Wait()
		if n := found.Load(); n != 1 {
			t.Errorf("%d of 32 concurrent takes found the record, want 1", n)
		}
	})

	t.Run("a record expires after its lifetime", func(t *testing.T) {
		store := clusterStore(t, seeds, password, 2*time.Second)
		key := testKey("ttl")
		if stored, err := store.Put(ctx, key, "record", time.Second); err != nil || !stored {
			t.Fatalf("put: %t, %v", stored, err)
		}
		if ttl := admin.cluster.PTTL(ctx, key).Val(); ttl <= 0 || ttl > time.Second {
			t.Fatalf("TTL %s right after the put, want up to 1s", ttl)
		}
		deadline := time.Now().Add(5 * time.Second)
		for admin.cluster.Exists(ctx, key).Val() == 1 {
			if time.Now().After(deadline) {
				t.Fatal("the record outlived its 1s lifetime by 4s")
			}
			time.Sleep(50 * time.Millisecond)
		}
		if _, found, err := store.Take(ctx, key); err != nil || found {
			t.Errorf("take after expiry: %t %v; want not found", found, err)
		}
	})

	t.Run("ASK and MOVED during a slot migration are followed", func(t *testing.T) {
		store := clusterStore(t, seeds, password, 2*time.Second)
		cc, ok := store.client.(*redis.ClusterClient)
		if !ok {
			t.Fatalf("client %T, want a cluster client", store.client)
		}
		// The hash tag puts every key of this subtest into one slot.
		tag := fmt.Sprintf("{redirect-%d}", time.Now().UnixNano())
		warm, asked, moved := "ws_ticket:"+tag+"warm", "ws_ticket:"+tag+"asked", "ws_ticket:"+tag+"moved"
		slot, err := admin.cluster.ClusterKeySlot(ctx, warm).Result()
		if err != nil {
			t.Fatal(err)
		}
		from := admin.owner(ctx, t, warm)
		to := primaries[(slices.Index(primaries, from)+1)%len(primaries)]
		// The first command loads the store's slot map, which the migration then makes stale.
		if _, err := store.Put(ctx, warm, "x", time.Minute); err != nil {
			t.Fatal(err)
		}
		if _, _, err := store.Take(ctx, warm); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if admin.owner(context.WithoutCancel(ctx), t, warm) == to {
				admin.migrate(context.WithoutCancel(ctx), t, slot, to, from, nil)
			}
		})
		storeView := func(key string) string {
			c, err := cc.MasterForKey(ctx, key)
			if err != nil {
				t.Fatal(err)
			}
			return c.Options().Addr
		}

		admin.migrate(ctx, t, slot, from, to, func() {
			// The source no longer has the key and is migrating the slot, so it answers ASK.
			if view := storeView(asked); view != from {
				t.Fatalf("the store routes slot %d to %s before the migration, want %s", slot, view, from)
			}
			if stored, err := store.Put(ctx, asked, "record", time.Minute); err != nil || !stored {
				t.Fatalf("put during the migration: %t, %v", stored, err)
			}
			onSource, redirect := admin.holds(ctx, t, from, asked, false)
			onTarget, _ := admin.holds(ctx, t, to, asked, true)
			if onSource || !onTarget || !strings.HasPrefix(redirect, "ASK ") {
				t.Fatalf("the record put during the migration: on the source %t (%q), on the target %t; want only on %s, the source answering ASK",
					onSource, redirect, onTarget, to)
			}
			t.Logf("slot %d migrating from %s to %s: the store sent SET to %s, which answers %q, and the record is on %s",
				slot, from, to, from, redirect, to)
			if value, found, err := store.Take(ctx, asked); err != nil || !found || value != "record" {
				t.Fatalf("take during the migration: %q %t %v", value, found, err)
			}
		})

		if view := storeView(moved); view != from {
			t.Fatalf("the store's slot map moved on its own to %s; the MOVED would not be exercised", view)
		}
		if stored, err := store.Put(ctx, moved, "record", time.Minute); err != nil || !stored {
			t.Fatalf("put after the migration: %t, %v", stored, err)
		}
		onOwner, _ := admin.holds(ctx, t, to, moved, false)
		_, redirect := admin.holds(ctx, t, from, moved, false)
		if !onOwner || !strings.HasPrefix(redirect, "MOVED ") {
			t.Fatalf("the record put after the migration: on the new owner %s %t, the old owner answers %q; want the record there and MOVED",
				to, onOwner, redirect)
		}
		// The MOVED makes the client reload its slot map in the background.
		for deadline := time.Now().Add(5 * time.Second); storeView(moved) != to; time.Sleep(50 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatalf("the store still routes slot %d to %s 5s after the MOVED, want %s", slot, from, to)
			}
		}
		t.Logf("slot %d moved to %s: the store sent SET to %s, which answers %q, and the record is on %s", slot, to, from, redirect, to)
		if _, found, err := store.Take(ctx, moved); err != nil || !found {
			t.Fatalf("take after the migration: %t %v", found, err)
		}
	})

	t.Run("an unreachable seed node is skipped", func(t *testing.T) {
		store := clusterStore(t, append([]string{"127.0.0.1:1"}, seeds...), password, 2*time.Second)
		key := testKey("seed")
		if stored, err := store.Put(ctx, key, "record", time.Minute); err != nil || !stored {
			t.Fatalf("put: %t, %v", stored, err)
		}
		if _, found, err := store.Take(ctx, key); err != nil || !found {
			t.Fatalf("take: %t %v", found, err)
		}
	})

	t.Run("no reachable seed node is an error", func(t *testing.T) {
		store := clusterStore(t, []string{"127.0.0.1:1", "127.0.0.1:2"}, password, 300*time.Millisecond)
		reqCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		if _, err := store.Put(reqCtx, testKey("dead"), "record", time.Minute); err == nil {
			t.Error("put without a reachable node succeeded")
		}
		if _, _, err := store.Take(reqCtx, testKey("dead")); err == nil {
			t.Error("take without a reachable node succeeded")
		}
	})

	t.Run("a primary that does not answer fails its slots only", func(t *testing.T) {
		store := clusterStore(t, seeds, password, 500*time.Millisecond)
		var onPaused, onOther string
		paused := primaries[len(primaries)-1]
		for i := 0; onPaused == "" || onOther == ""; i++ {
			key := testKey(fmt.Sprint("pause-", i))
			if admin.owner(ctx, t, key) == paused {
				onPaused = key
			} else {
				onOther = key
			}
		}
		// Warm the connections first, so the pause meets an open pool rather than a dial.
		for _, key := range []string{onPaused, onOther} {
			if _, err := store.Put(ctx, key, "warm", time.Minute); err != nil {
				t.Fatal(err)
			}
			if _, _, err := store.Take(ctx, key); err != nil {
				t.Fatal(err)
			}
		}
		const pause = 3 * time.Second
		admin.do(ctx, t, paused, "CLIENT", "PAUSE", pause.Milliseconds(), "ALL")
		start := time.Now()
		reqCtx, cancel := context.WithTimeout(ctx, time.Second)
		_, err := store.Put(reqCtx, onPaused, "record", time.Minute)
		cancel()
		if err == nil {
			t.Fatalf("put to the paused primary %s succeeded", paused)
		}
		if took := time.Since(start); took > 1500*time.Millisecond {
			t.Errorf("the failed put took %s, want the 1s deadline", took)
		}
		t.Logf("put to the paused primary %s: %v after %s", paused, err, time.Since(start).Round(time.Millisecond))
		if stored, err := store.Put(ctx, onOther, "record", time.Minute); err != nil || !stored {
			t.Errorf("put to another primary while %s is paused: %t, %v", paused, stored, err)
		}
		if _, found, err := store.Take(ctx, onOther); err != nil || !found {
			t.Errorf("take from another primary while %s is paused: %t %v", paused, found, err)
		}
		deadline := start.Add(pause + 5*time.Second)
		for {
			_, err := store.Put(ctx, onPaused, "record", time.Minute)
			if err == nil {
				break
			}
			if time.Now().After(deadline) || errors.Is(err, context.Canceled) {
				t.Fatalf("the primary %s still fails after its pause: %v", paused, err)
			}
			time.Sleep(100 * time.Millisecond)
		}
		if _, found, err := store.Take(ctx, onPaused); err != nil || !found {
			t.Errorf("take after the pause: %t %v", found, err)
		}
	})
}
