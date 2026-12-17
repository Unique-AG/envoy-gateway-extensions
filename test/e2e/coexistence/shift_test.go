package coexistence

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Unique-AG/envoy-gateway-extensions/test/e2e/internal/cluster"
	"github.com/Unique-AG/envoy-gateway-extensions/test/e2e/internal/sandbox"
)

const (
	// phaseHold is how long the load runs at each weight once the weight applies.
	phaseHold = 20 * time.Second
	// applyLimit bounds the wait for a new weight to show in new connections.
	applyLimit = 30 * time.Second
	// settledRun is the number of new connections in a row on the expected gateway that shows a weight without a
	// share of the other one applied; at 50/50 a run this long by chance has a probability below one in a million.
	settledRun = 20
	// streamLimit is how long an open stream may stay silent before it counts as dropped (the backend sends one event
	// a second).
	streamLimit = 10 * time.Second
)

type side int

const (
	onPrimary side = iota
	onSecondary
)

func (s side) String() string { return [...]string{"primary", "secondary"}[s] }

// phase is one weight of the shift: the percentages of new connections on the primary and on the secondary.
type phase struct{ primary, secondary int }

func (p phase) String() string { return fmt.Sprintf("%d/%d", p.primary, p.secondary) }

// only is the one gateway the phase sends every new connection to, and false at a split.
func (p phase) only() (side, bool) {
	switch {
	case p.secondary == 0:
		return onPrimary, true
	case p.primary == 0:
		return onSecondary, true
	}
	return onPrimary, false
}

// classifier tells the gateways apart by the address the backend sees, which is a pod of one of them.
type classifier struct{ primaryPods cluster.Topology }

func (c classifier) side(remoteIP string) side {
	if _, ok := c.primaryPods.GatewayPodByIP(remoteIP); ok {
		return onPrimary
	}
	return onSecondary
}

// outcome is one request of the load: when it started, which gateway answered and what went wrong, if anything.
type outcome struct {
	kind    string
	started time.Time
	side    side
	err     error
}

// tally collects the outcomes of the load workers.
type tally struct {
	mu       sync.Mutex
	outcomes []outcome
}

func (t *tally) add(o outcome) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.outcomes = append(t.outcomes, o)
}

// between returns the outcomes of the requests started in [from, to).
func (t *tally) between(from, to time.Time) []outcome {
	t.mu.Lock()
	defer t.mu.Unlock()
	var out []outcome
	for _, o := range t.outcomes {
		if !o.started.Before(from) && o.started.Before(to) {
			out = append(out, o)
		}
	}
	return out
}

// load is the traffic T-40 keeps up through the shift: every request on a new connection through the default dial
// path, so the forwarder places each one by the weight in force.
type load struct {
	env      *sandbox.Env
	classify classifier
	token    string
}

func (l load) echo(ctx context.Context, client *http.Client, path string, header http.Header) (side, error) {
	resp, err := l.env.Do(ctx, sandbox.Request{Host: l.env.Cfg.Hosts.Services, Path: path, Header: header, Client: client})
	if err != nil {
		return 0, err
	}
	echo, ok := resp.Echo()
	if resp.Status != http.StatusOK || !ok {
		return 0, fmt.Errorf("%s: %d %s", path, resp.Status, sandbox.Snippet(resp.Body))
	}
	return l.classify.side(echo.RemoteIP()), nil
}

// websocket mints a ticket and opens a subscription with it, each on a new connection, so at a split the two often
// reach different gateways.
func (l load) websocket(ctx context.Context, client *http.Client) (side, error) {
	h := origin(l.env)
	h.Set("Authorization", "Bearer "+l.token)
	resp, err := l.env.Do(ctx, sandbox.Request{
		Method: http.MethodPost, Host: l.env.Cfg.Hosts.Services, Path: sandbox.TicketMintPath, Header: h, Client: client,
	})
	if err != nil {
		return 0, fmt.Errorf("mint: %w", err)
	}
	var tr sandbox.TicketResponse
	if resp.Status != http.StatusOK || json.Unmarshal(resp.Body, &tr) != nil || tr.Ticket == "" {
		return 0, fmt.Errorf("mint: %d %s", resp.Status, sandbox.Snippet(resp.Body))
	}
	sub, err := l.env.Subscribe(ctx, l.env.Cfg.Hosts.Services, ticketPath(tr.Ticket), origin(l.env), 1)
	if err != nil {
		return 0, fmt.Errorf("upgrade: %w", err)
	}
	defer sub.Close()
	ev, err := sub.Next(15 * time.Second)
	if err != nil {
		return 0, fmt.Errorf("subscription event: %w", err)
	}
	if ev.Data.Me.UserID != sandbox.UserID {
		return 0, fmt.Errorf("subscription event for user %q, want %q", ev.Data.Me.UserID, sandbox.UserID)
	}
	return l.classify.side(sub.Ack.Echo().RemoteIP()), nil
}

// kinds are the request types of the load, each run by a worker of its own.
func (l load) kinds() map[string]func(context.Context, *http.Client) (side, error) {
	return map[string]func(context.Context, *http.Client) (side, error){
		"jwt": func(ctx context.Context, c *http.Client) (side, error) {
			return l.echo(ctx, c, sandbox.EchoPath, sandbox.Bearer(l.token))
		},
		"api-key": func(ctx context.Context, c *http.Client) (side, error) {
			return l.echo(ctx, c, sandbox.VersionedEchoPath, sandbox.APIKeyHeader(sandbox.APIKeyValid))
		},
		"no-auth": func(ctx context.Context, c *http.Client) (side, error) {
			return l.echo(ctx, c, sandbox.ScopedEchoPath, nil)
		},
		"websocket": l.websocket,
	}
}

// run keeps one worker per kind busy until ctx ends.
func (l load) run(ctx context.Context, t *tally) *sync.WaitGroup {
	var wg sync.WaitGroup
	for kind, call := range l.kinds() {
		client := l.env.FreshClient()
		wg.Go(func() {
			for ctx.Err() == nil {
				started := time.Now()
				s, err := call(ctx, client)
				if ctx.Err() != nil && err != nil {
					return
				}
				t.add(outcome{kind: kind, started: started, side: s, err: err})
			}
		})
	}
	return &wg
}

// applied waits until new connections show the weight of p and returns when that happened: the first connection to
// the secondary at a split, else the first of settledRun connections in a row on the phase's one gateway.
func (l load) applied(ctx context.Context, p phase) (time.Time, error) {
	client := l.env.FreshClient()
	deadline := time.Now().Add(applyLimit)
	var runStart time.Time
	run := 0
	for time.Now().Before(deadline) {
		started := time.Now()
		s, err := l.echo(ctx, client, sandbox.ScopedEchoPath, nil)
		if err != nil {
			return time.Time{}, fmt.Errorf("probe while %s applies: %w", p, err)
		}
		want, single := p.only()
		if !single {
			if s == onSecondary {
				return started, nil
			}
			continue
		}
		if s != want {
			run = 0
			continue
		}
		if run == 0 {
			runStart = started
		}
		run++
		if run == settledRun {
			return runStart, nil
		}
	}
	return time.Time{}, fmt.Errorf("weight %s not in force after %s", p, applyLimit)
}

// openStreams are the long-lived connections opened before the shift; they must outlive every weight.
type openStreams struct {
	sse, ws *sandbox.LiveStream
}

func (o openStreams) check(r *sandbox.Recorder, when string) {
	r.Helper()
	for name, s := range map[string]*sandbox.LiveStream{"SSE stream": o.sse, "WebSocket subscription": o.ws} {
		if !s.Delivering(streamLimit) {
			r.Errorf("the %s opened at 100/0 stopped delivering %s", name, when)
		}
	}
}

func (o openStreams) close() {
	o.sse.Close()
	o.ws.Close()
}

// T-40: new connections move from the primary to the secondary in steps and back without a failed request, while
// the connections already open stay on the gateway they were opened on and keep delivering.
//
//nolint:paralleltest // The black-box suite shares the gateways and runs serially; this test moves their traffic.
func TestT40TrafficShiftAndRollback(t *testing.T) {
	sandbox.Long(t)
	env := sandbox.Get(t)
	env.Run(t, "T-40", func(r *sandbox.Recorder) {
		primary, secondary := pair(r, env)
		if len(env.Cfg.Coexistence.ShiftCommand) == 0 {
			r.Skipf("%v", sandbox.ErrNoShiftCommand)
		}
		if env.Cfg.Workload == "" || env.Cfg.PodSelector == "" {
			r.Skipf("needs GATEWAY_WORKLOAD and GATEWAY_POD_SELECTOR to tell the primary's pods from the secondary's")
		}
		namespace, _, err := sandbox.SplitNamespaced(env.Cfg.Workload)
		if err != nil {
			r.Fatalf("GATEWAY_WORKLOAD: %v", err)
		}
		topo, err := cluster.Discover(r.Context(), env.Kube(r), namespace, env.Cfg.PodSelector)
		if err != nil || len(topo.GatewayPods) == 0 {
			r.Fatalf("primary gateway pods %s in %s: %d found (%v)", env.Cfg.PodSelector, namespace, len(topo.GatewayPods), err)
		}
		classify := classifier{primaryPods: topo}
		r.Restore("rollback to 100/0", func() error {
			_, err := env.Shift(context.Background(), 100, 0)
			return err
		})
		if _, err := env.Shift(r.Context(), 100, 0); err != nil {
			r.Fatalf("start at 100/0: %v", err)
		}
		// The classifier must see each direct address as its own gateway, or the counts below mean nothing.
		for _, c := range []struct {
			gw   *sandbox.Env
			want side
		}{{primary, onPrimary}, {secondary, onSecondary}} {
			client := c.gw.FreshClient()
			for range settledRun {
				s, err := load{env: c.gw, classify: classify}.echo(r.Context(), client, sandbox.ScopedEchoPath, nil)
				if err != nil || s != c.want {
					r.Fatalf("%s dialled directly: answered by the %s (%v)", c.gw.Path, s, err)
				}
			}
		}

		token := env.ValidToken(r)
		l := load{env: env, classify: classify, token: token}
		if _, err := l.applied(r.Context(), phase{100, 0}); err != nil {
			r.Fatalf("before the shift: %v", err)
		}
		sse, err := env.OpenSSE(r.Context(), env.Cfg.Hosts.Services, sandbox.StreamSSEPath+"?events=100000&gap=1", sandbox.Bearer(token))
		if err != nil {
			r.Fatalf("opening the SSE stream: %v", err)
		}
		sub, err := env.Subscribe(r.Context(), env.Cfg.Hosts.Services, ticketPath(mint(r, env, token)), origin(env), 0)
		if err != nil {
			sse.Close()
			r.Fatalf("opening the WebSocket subscription: %v", err)
		}
		streams := openStreams{sse: sse.Follow(), ws: sub.Follow()}
		defer streams.close()
		if side := classify.side(sub.Ack.Echo().RemoteIP()); side != onPrimary {
			r.Fatalf("the WebSocket opened at 100/0 reached the %s", side)
		}
		streams.check(r, "before the shift")

		ctx, stop := context.WithCancel(r.Context())
		var results tally
		workers := l.run(ctx, &results)
		defer func() {
			stop()
			workers.Wait()
		}()

		for _, p := range []phase{{100, 0}, {50, 50}, {0, 100}, {100, 0}} {
			issued := time.Now()
			report, err := env.Shift(r.Context(), p.primary, p.secondary)
			if err != nil {
				r.Fatalf("shift to %s: %v", p, err)
			}
			written := time.Since(issued)
			at, err := l.applied(r.Context(), p)
			if err != nil {
				r.Fatalf("%v", err)
			}
			// The settled run proves the weight, so only requests started after it count: one started during the run
			// can still meet an Envoy worker thread that has not taken the new weights yet.
			from := time.Now()
			time.Sleep(phaseHold) // the load runs at this weight for the hold; nothing to poll for
			held := results.between(from, time.Now())
			summarize(r, p, held)
			r.Logf("%s: weight written in %s (%s), in force for new connections %s after the command started",
				p, written.Round(time.Millisecond), report, at.Sub(issued).Round(time.Millisecond))
			if want, single := p.only(); single {
				for _, o := range held {
					if o.err == nil && o.side != want {
						r.Errorf("%s: a %s request started after the weight applied reached the %s", p, o.kind, o.side)
						break
					}
				}
			}
			streams.check(r, "at "+p.String())
		}
		stop()
		workers.Wait()
		all := results.between(time.Time{}, time.Now())
		var failed []string
		for _, o := range all {
			if o.err != nil {
				failed = append(failed, fmt.Sprintf("%s at %s: %v", o.kind, o.started.Format("15:04:05.000"), o.err))
			}
		}
		r.Logf("load: %d requests, %d failed", len(all), len(failed))
		if len(failed) > 0 {
			r.Errorf("%d of %d requests failed through the shift, first: %s", len(failed), len(all),
				strings.Join(failed[:min(len(failed), 5)], "; "))
		}
	})
}

// summarize logs a phase's requests by kind and gateway, and fails a split that left one gateway without traffic.
func summarize(r *sandbox.Recorder, p phase, outcomes []outcome) {
	r.Helper()
	counts := map[string][2]int{}
	var bySide [2]int
	failed := 0
	for _, o := range outcomes {
		if o.err != nil {
			failed++
			continue
		}
		c := counts[o.kind]
		c[o.side]++
		counts[o.kind] = c
		bySide[o.side]++
	}
	kinds := []string{"jwt", "api-key", "no-auth", "websocket"}
	parts := make([]string, 0, len(kinds))
	for _, kind := range kinds {
		c := counts[kind]
		parts = append(parts, fmt.Sprintf("%s %d/%d", kind, c[onPrimary], c[onSecondary]))
	}
	r.Logf("%s: %d requests (primary/secondary: %s), %d failed", p, len(outcomes), strings.Join(parts, ", "), failed)
	if _, single := p.only(); !single && (bySide[onPrimary] == 0 || bySide[onSecondary] == 0) {
		r.Errorf("%s: the primary served %d and the secondary %d requests, want both to serve", p, bySide[onPrimary], bySide[onSecondary])
	}
	if len(outcomes) == 0 {
		r.Errorf("%s: no request completed during the hold", p)
	}
}
