package ticket

import (
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/Unique-AG/envoy-gateway-extensions/test/e2e/internal/sandbox"
)

// replicationLag bounds how long a replica may take to hold a key its primary just wrote.
const replicationLag = 10 * time.Second

// clusterTickets is how many tickets T-49 mints: the chance that all of them hash to one of three primaries is 3^-11.
const clusterTickets = 12

func byRole(nodes []sandbox.RedisNode, role string) []sandbox.RedisNode {
	var out []sandbox.RedisNode
	for _, n := range nodes {
		if n.Role == role {
			out = append(out, n)
		}
	}
	return out
}

// T-48: in a replication the replica follows the primary: its master link is up, and a ticket minted through the
// gateway lands on the primary and reaches the replica.
func TestT48TicketStoreReplication(t *testing.T) {
	env := sandbox.Get(t)
	env.Run(t, "T-48", func(r *sandbox.Recorder) {
		nodes := env.TicketStoreNodes(r, sandbox.TicketStoreReplication)
		primaries, replicas := byRole(nodes, sandbox.RedisPrimary), byRole(nodes, sandbox.RedisReplica)
		if len(primaries) != 1 || len(replicas) == 0 {
			r.Fatalf("%d primaries and %d replicas, want one primary and at least one replica", len(primaries), len(replicas))
		}
		primary := primaries[0].Pod
		for _, n := range replicas {
			info := sandbox.RedisInfo(env.RedisCLI(r, n.Pod, "info", "replication"))
			if info["master_link_status"] != "up" {
				r.Errorf("replica %s: master_link_status %q, want up", n.Pod.Name, info["master_link_status"])
			}
		}

		before := env.RedisKeys(r, primary)
		mint(env, r, env.ValidToken(r))
		added := sandbox.NewKeys(before, env.RedisKeys(r, primary))
		if len(added) == 0 {
			r.Fatalf("minting a ticket added no key on the primary %s", primary.Name)
		}
		r.Logf("the ticket's record %s is on the primary %s", added[0], primary.Name)
		for _, n := range replicas {
			if !sandbox.Eventually(r, replicationLag, func() bool { return env.RedisHas(r, n.Pod, added[0]) }) {
				r.Errorf("replica %s does not hold %s after %s", n.Pod.Name, added[0], replicationLag)
			} else {
				r.Logf("replica %s holds %s", n.Pod.Name, added[0])
			}
		}
	})
}

// T-49: in a Redis Cluster the tickets spread over more than one primary, and each ticket opens exactly one upgrade
// whichever primary holds it.
func TestT49TicketStoreCluster(t *testing.T) {
	env := sandbox.Get(t)
	env.Run(t, "T-49", func(r *sandbox.Recorder) {
		primaries := byRole(env.TicketStoreNodes(r, sandbox.TicketStoreCluster), sandbox.RedisPrimary)
		if len(primaries) < 2 {
			r.Fatalf("%d primaries, want a cluster of at least two", len(primaries))
		}
		before := map[string][]string{}
		for _, n := range primaries {
			if state := sandbox.RedisInfo(env.RedisCLI(r, n.Pod, "cluster", "info"))["cluster_state"]; state != "ok" {
				r.Fatalf("primary %s: cluster_state %q, want ok", n.Pod.Name, state)
			}
			before[n.Pod.Name] = env.RedisKeys(r, n.Pod)
		}

		token := env.ValidToken(r)
		tickets := make([]string, 0, clusterTickets)
		for range clusterTickets {
			tickets = append(tickets, mint(env, r, token).Ticket)
		}
		holding := 0
		for _, n := range primaries {
			added := len(sandbox.NewKeys(before[n.Pod.Name], env.RedisKeys(r, n.Pod)))
			r.Logf("primary %s: %d new records", n.Pod.Name, added)
			if added > 0 {
				holding++
			}
		}
		if holding < 2 {
			r.Errorf("the %d tickets' records sit on %d primaries, want at least two", clusterTickets, holding)
		}

		origin := http.Header{"Origin": {allowedOrigin(env)}}
		for i, tk := range tickets {
			sub, err := env.Subscribe(r.Context(), env.Cfg.Hosts.Services, ticketPath(tk), origin, 1)
			if err != nil {
				r.Errorf("ticket %d: first upgrade: %v", i, err)
				continue
			}
			sub.Close()
			_, err = env.Subscribe(r.Context(), env.Cfg.Hosts.Services, ticketPath(tk), origin, 1)
			expectRefused(r, fmt.Sprintf("ticket %d reused", i), err)
		}
	})
}
