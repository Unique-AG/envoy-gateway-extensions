package nodelevel

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"

	"github.com/Unique-AG/envoy-gateway-extensions/test/e2e/internal/cluster"
	"github.com/Unique-AG/envoy-gateway-extensions/test/e2e/internal/sandbox"
)

// T-34: pods reach pods on other workers by pod IP and ClusterIP, and the
// gateway reaches a backend on another node.
func TestT34CrossNodeTraffic(t *testing.T) {
	env := sandbox.Get(t)
	env.Run(t, "T-34", func(r *sandbox.Recorder) {
		n := setup(env, r, false)
		if env.Cfg.IdP.Service == "" {
			r.Skipf("GATEWAY_IDP_SERVICE is not set: the identity provider module's e2e.env names the Service to probe")
		}
		svc, pods, err := cluster.ServicePods(r.Context(), n.cs, env.Cfg.IdP.Service)
		if err != nil || len(pods) == 0 {
			r.Fatalf("identity provider pods: %v (found %d)", err, len(pods))
		}
		target := pods[0]
		probeNode := ""
		for _, w := range n.topo.Workers {
			if w != target.Spec.NodeName {
				probeNode = w
				break
			}
		}
		if probeNode == "" {
			r.Fatalf("no worker other than %s for the probe pod", target.Spec.NodeName)
		}
		urls := map[string]string{
			"pod IP":    fmt.Sprintf("http://%s:%d%s", target.Status.PodIP, targetPort(svc, target), env.Cfg.IdP.HealthPath),
			"ClusterIP": fmt.Sprintf("http://%s:%d%s", svc.Spec.ClusterIP, svc.Spec.Ports[0].Port, env.Cfg.IdP.HealthPath),
		}
		for kind, url := range urls {
			ok, out, err := cluster.RunProbe(r.Context(), n.cs, cluster.ProbePod{Namespace: svc.Namespace, Node: probeNode, URL: url, Timeout: 10 * time.Second})
			switch {
			case err != nil:
				r.Errorf("probe pod on %s to %s by %s: %v", probeNode, target.Spec.NodeName, kind, err)
			case !ok:
				r.Errorf("probe pod on %s cannot reach %s on %s by %s: %s", probeNode, target.Name, target.Spec.NodeName, kind, sandbox.Snippet([]byte(out)))
			}
		}

		_, backends, err := cluster.ServicePods(r.Context(), n.cs, sandbox.EchoApp)
		if err != nil {
			r.Fatalf("%v", err)
		}
		token := env.ValidToken(r)
		client := env.FreshClient()
		var seen []string
		for i := 0; i < 50; i++ {
			echo, err := n.echoThroughGateway(r, client, token)
			if err != nil {
				r.Fatalf("request %d through the gateway: %v", i+1, err)
			}
			gw, ok := n.topo.GatewayPodByIP(echo.RemoteIP())
			if !ok {
				r.Fatalf("the backend saw remote %s, which is no gateway pod", echo.RemoteAddr)
			}
			backendNode := podNode(backends, echo.Instance)
			if backendNode == "" {
				r.Fatalf("backend instance %q is no Ready %s pod", echo.Instance, sandbox.EchoApp)
			}
			if gw.Spec.NodeName != backendNode {
				r.Logf("gateway %s on %s reached backend %s on %s", gw.Name, gw.Spec.NodeName, echo.Instance, backendNode)
				return
			}
			seen = append(seen, gw.Spec.NodeName+"→"+backendNode)
		}
		r.Errorf("50 requests never crossed nodes between gateway and backend (gateway→backend nodes: %v); "+
			"place %s replicas on another worker than the serving gateway pod", unique(seen), sandbox.EchoApp)
	})
}

// T-35: one Ready gateway replica per worker, and new connections spread
// over at least two of them.
func TestT35GatewayReplicaSpread(t *testing.T) {
	env := sandbox.Get(t)
	env.Run(t, "T-35", func(r *sandbox.Recorder) {
		n := setup(env, r, false)
		if got := len(n.topo.GatewayPods); got != int(n.replicas) {
			r.Errorf("%d Ready gateway pods, want the %d replicas of %s", got, n.replicas, n.workloadRef())
		}
		for node, count := range n.topo.PodsPerNode() {
			if !slices.Contains(n.topo.Workers, node) {
				r.Errorf("%d gateway pod(s) on %s, which is no worker", count, node)
			}
			if count != 1 {
				r.Errorf("%d gateway pods on %s, want exactly one per worker", count, node)
			}
		}
		if skip := cluster.CiliumL2Skip(cluster.CheckSpreadTraffic, env.Cfg.IngressMode); skip != "" {
			r.Logf("traffic check skipped: %s", skip)
			return
		}
		token := env.ValidToken(r)
		client := env.FreshClient()
		served := map[string]int{}
		for i := 0; i < 50; i++ {
			echo, err := n.echoThroughGateway(r, client, token)
			if err != nil {
				r.Fatalf("request %d: %v", i+1, err)
			}
			gw, ok := n.topo.GatewayPodByIP(echo.RemoteIP())
			if !ok {
				r.Fatalf("the backend saw remote %s, which is no gateway pod", echo.RemoteAddr)
			}
			served[gw.Name]++
		}
		r.Logf("50 new connections served by %v", served)
		if len(served) < 2 {
			r.Errorf("50 new connections were served by %d gateway pod(s), want at least 2", len(served))
		}
	})
}

// T-36: a rolling restart of the gateway drops no new request.
func TestT36RollingRestart(t *testing.T) {
	sandbox.Long(t)
	env := sandbox.Get(t)
	env.Run(t, "T-36", func(r *sandbox.Recorder) {
		if skip := cluster.CiliumL2Skip(cluster.CheckRollingRestart, env.Cfg.IngressMode); skip != "" {
			r.Skipf("%s", skip)
		}
		n := setup(env, r, true)
		n.restoreOnCleanup(r, "")
		load := startLoad(r.Context(), env, 20, sandbox.EchoProbePath)
		time.Sleep(3 * time.Second)
		start := time.Now()
		if err := cluster.RestartDeployment(r.Context(), n.cs, n.namespace, n.workload); err != nil {
			load.stop()
			r.Fatalf("%v", err)
		}
		rolloutErr := cluster.WaitRollout(r.Context(), n.cs, n.namespace, n.workload, 5*time.Minute)
		took := time.Since(start)
		time.Sleep(5 * time.Second)
		total, failed := load.stop()
		r.Logf("rolling restart took %s; %d requests, %d failed", took.Round(time.Second), total, len(failed))
		if rolloutErr != nil {
			r.Errorf("restart not done within 5 min: %v", rolloutErr)
		}
		if len(failed) > 0 {
			r.Errorf("%d of %d requests failed during the restart, want 0; first: %v", len(failed), total, first(failed, 5))
		}
	})
}

// liveStream is one open stream and where it runs.
type liveStream struct {
	*sandbox.LiveStream
	kind    string // "websocket" or "sse"
	gateway string // pod name
	backend string // pod name
}

// T-37: deleting the gateway pod, then the backend pod, under open streams
// ends the affected streams promptly, reconnects work and other streams go on.
func TestT37PodKillOpenStreams(t *testing.T) {
	sandbox.Long(t)
	env := sandbox.Get(t)
	env.Run(t, "T-37", func(r *sandbox.Recorder) {
		n := setup(env, r, true)
		const streamEnd = 30 * time.Second
		token := env.ValidToken(r)
		host := env.Cfg.Hosts.Services
		ctx := r.Context()

		var streams []*liveStream
		r.Cleanup(func() {
			for _, s := range streams {
				s.Close()
			}
		})
		open := func() {
			for range 4 {
				sub, err := env.Subscribe(ctx, host, sandbox.GraphQLPath, sandbox.Bearer(token), 0)
				if err != nil {
					r.Fatalf("opening a subscription: %v", err)
				}
				gw, _ := n.topo.GatewayPodByIP(sandbox.Echo{RemoteAddr: sub.Ack.RemoteAddr}.RemoteIP())
				streams = append(streams, &liveStream{LiveStream: sub.Follow(), kind: "websocket", gateway: gw.Name, backend: sub.Ack.Instance})
				sse, err := env.OpenSSE(ctx, host, sandbox.StreamSSEPath+"?events=100000&gap=1", sandbox.Bearer(token))
				if err != nil {
					r.Fatalf("opening an SSE stream: %v", err)
				}
				ev, err := sse.Next(15 * time.Second)
				if err != nil {
					r.Fatalf("first SSE event: %v", err)
				}
				gw, _ = n.topo.GatewayPodByIP(sandbox.Echo{RemoteAddr: ev.RemoteAddr}.RemoteIP())
				streams = append(streams, &liveStream{LiveStream: sse.Follow(), kind: "sse", gateway: gw.Name, backend: ev.Instance})
			}
		}
		onPod := func(name string, backend bool) []*liveStream {
			var out []*liveStream
			for _, s := range streams {
				if (!backend && s.gateway == name) || (backend && s.backend == name) {
					out = append(out, s)
				}
			}
			return out
		}

		// Pick the gateway pod: in cilium-l2 the one on the lease holder, else
		// any outside worker 1 that carries streams.
		candidates := n.topo.KillTargets()
		if env.Cfg.IngressMode == sandbox.ModeCiliumL2 {
			holder, err := cluster.L2LeaseHolder(ctx, n.cs, n.namespace)
			if err != nil {
				r.Fatalf("%v", err)
			}
			if holder == n.topo.Worker1 {
				r.Skipf("cilium-l2: the L2 lease holder is worker 1 (%s), which node-level tests never disrupt", holder)
			}
			candidates = slices.DeleteFunc(candidates, func(p corev1.Pod) bool { return p.Spec.NodeName != holder })
		}
		var victim corev1.Pod
		for round := 0; round < 3 && victim.Name == ""; round++ {
			open()
			for _, p := range candidates {
				if len(onPod(p.Name, false)) > 0 {
					victim = p
					break
				}
			}
		}
		if victim.Name == "" {
			r.Fatalf("none of %d streams runs on a gateway pod outside worker 1", len(streams))
		}
		n.restoreOnCleanup(r, "")
		affected := onPod(victim.Name, false)
		var others []*liveStream
		for _, s := range streams {
			if s.gateway != victim.Name && s.gateway != "" {
				others = append(others, s)
			}
		}
		r.Logf("deleting gateway pod %s on %s carrying %d of %d streams", victim.Name, victim.Spec.NodeName, len(affected), len(streams))
		deleted := time.Now()
		if err := cluster.DeletePod(ctx, n.cs, victim); err != nil {
			r.Fatalf("%v", err)
		}
		expectEnded(r, "gateway pod "+victim.Name, affected, streamEnd)
		if skip := cluster.CiliumL2Skip(cluster.CheckOtherReplica, env.Cfg.IngressMode); skip != "" {
			r.Logf("other-replica check skipped: %s", skip)
		} else {
			for _, s := range others {
				if s.Ended() {
					continue
				}
				// Events buffered before the deletion prove nothing: count only those that arrived after it.
				for i := 0; i < 3; i++ {
					if err := s.NextAfter(deleted, 10*time.Second); err != nil {
						r.Errorf("%s stream on the other replica %s stopped receiving events after the deletion: %v", s.kind, s.gateway, err)
						s.End()
						break
					}
				}
			}
		}
		expectReconnect(r, env, token, "after the gateway pod deletion")

		// Later the backend pods: one per stream kind, never on worker 1.
		deployments := []string{}
		for _, app := range []string{sandbox.EchoApp, sandbox.StreamApp} {
			_, pods, err := cluster.ServicePods(ctx, n.cs, app)
			if err != nil {
				r.Fatalf("%v", err)
			}
			var backend corev1.Pod
			var hit []*liveStream
			// A stream counts only if it delivers a fresh event now: one that ended meanwhile still has its end queued
			// and would pass for a prompt end after the deletion. Fresh streams land on the backends again.
			for round := 0; round < 3 && backend.Name == ""; round++ {
				if round > 0 {
					open()
				}
				for _, p := range pods {
					if p.Spec.NodeName == n.topo.Worker1 {
						continue
					}
					if hit = delivering(onPod(p.Name, true)); len(hit) > 0 {
						backend = p
						break
					}
				}
			}
			if backend.Name == "" {
				r.Errorf("backend phase for %s not run: no %s pod outside worker 1 carries a live stream, also after opening fresh streams", app, app)
				continue
			}
			dep, err := cluster.OwningDeployment(ctx, n.cs, backend)
			if err != nil {
				r.Fatalf("%v", err)
			}
			deployments = append(deployments, dep)
			n.restoreOnCleanup(r, "", dep)
			r.Logf("deleting backend pod %s on %s carrying %d live streams", backend.Name, backend.Spec.NodeName, len(hit))
			if err := cluster.DeletePod(ctx, n.cs, backend); err != nil {
				r.Fatalf("%v", err)
			}
			expectEnded(r, "backend pod "+backend.Name, hit, streamEnd)
		}
		if len(deployments) > 0 {
			expectReconnect(r, env, token, "after the backend pod deletion")
		}
	})
}

// delivering keeps the streams that deliver a fresh event within the backend's one-second cadence plus slack.
func delivering(streams []*liveStream) []*liveStream {
	var out []*liveStream
	for _, s := range streams {
		if s.Delivering(3 * time.Second) {
			out = append(out, s)
		}
	}
	return out
}

// expectEnded checks that every stream ends with a close or EOF within limit.
func expectEnded(r *sandbox.Recorder, cause string, streams []*liveStream, limit time.Duration) {
	r.Helper()
	deadline := time.Now().Add(limit)
	for _, s := range streams {
		for !s.Ended() {
			left := time.Until(deadline)
			if left <= 0 {
				r.Errorf("%s stream via %s still open %s after deleting %s (hangs)", s.kind, s.gateway, limit, cause)
				break
			}
			_, _ = s.Next(left) // marks the stream ended on its close, EOF or error
		}
		s.End()
	}
}

// expectReconnect opens new SSE streams and new WebSocket subscriptions until one of each delivers an event; every
// connection attempt, event wait and retry pause ends with E2E_READY_TIMEOUT.
func expectReconnect(r *sandbox.Recorder, env *sandbox.Env, token, when string) {
	r.Helper()
	ctx, cancel := context.WithTimeout(r.Context(), env.Cfg.ReadyTimeout)
	defer cancel()
	host := env.Cfg.Hosts.Services
	eventWait := func() time.Duration {
		deadline, _ := ctx.Deadline()
		return min(10*time.Second, time.Until(deadline))
	}
	attempts := []struct {
		kind string
		try  func() error
	}{
		{"SSE", func() error {
			s, err := env.OpenSSE(ctx, host, sandbox.StreamSSEPath+"?events=1&gap=1", sandbox.Bearer(token))
			if err != nil {
				return err
			}
			defer s.Close()
			_, err = s.Next(eventWait())
			return err
		}},
		{"WebSocket", func() error {
			sub, err := env.Subscribe(ctx, host, sandbox.GraphQLPath, sandbox.Bearer(token), 1)
			if err != nil {
				return err
			}
			defer sub.Close()
			_, err = sub.Next(eventWait())
			return err
		}},
	}
	for _, a := range attempts {
		for {
			err := a.try()
			if err == nil {
				break
			}
			select {
			case <-ctx.Done():
				r.Errorf("no successful %s reconnect within %s %s: %v", a.kind, env.Cfg.ReadyTimeout, when, err)
				return
			case <-time.After(time.Second):
			}
		}
	}
}

// T-38: draining a worker under steady traffic drops no new request and the
// evicted pods become Ready elsewhere.
func TestT38NodeDrain(t *testing.T) {
	sandbox.Long(t)
	env := sandbox.Get(t)
	env.Run(t, "T-38", func(r *sandbox.Recorder) {
		if skip := cluster.CiliumL2Skip(cluster.CheckNodeDrain, env.Cfg.IngressMode); skip != "" {
			r.Skipf("%s", skip)
		}
		n := setup(env, r, true)
		ctx := r.Context()
		// A backend with every replica on the drained worker has none left to serve; its pod spec spreads the
		// replicas, so a short wait covers pods still starting after an earlier test.
		if err := cluster.WaitSpread(ctx, n.cs, n.backends, 2*time.Minute); err != nil {
			r.Fatalf("before the drain every backend needs Ready replicas on two workers: %v", err)
		}
		_, backends, err := cluster.ServicePods(ctx, n.cs, sandbox.EchoApp)
		if err != nil {
			r.Fatalf("%v", err)
		}
		node, err := n.topo.DrainTarget(backends)
		if err != nil {
			r.Fatalf("%v", err)
		}
		if node == n.topo.Worker1 {
			r.Fatalf("drain target is worker 1")
		}
		n.restoreOnCleanup(r, node)
		r.Logf("draining %s", node)

		load := startLoad(ctx, env, 10, sandbox.EchoProbePath)
		time.Sleep(3 * time.Second)
		evicted, drainErr := cluster.Drain(ctx, n.cs, node, 5*time.Minute)
		// The Deployments of the pods Drain listed after the cordon, also after a failed eviction: the checks and the
		// restore wait for each. The restore uncordons first, so a replica Pending on the cordon can come back.
		var deployments []string
		for _, p := range evicted {
			dep, err := cluster.OwningDeployment(ctx, n.cs, p)
			if err != nil {
				r.Errorf("%v", err)
				continue
			}
			deployments = append(deployments, dep)
		}
		deployments = unique(deployments)
		n.restoreOnCleanup(r, node, deployments...)
		r.Logf("Deployments of the evicted pods: %v", deployments)
		if drainErr != nil {
			load.stop()
			r.Fatalf("drain (PodDisruptionBudgets honoured): %v", drainErr)
		}
		freeWorker := len(n.topo.Workers) > len(n.topo.GatewayPods)
		for _, dep := range deployments {
			ns, name, _ := strings.Cut(dep, "/")
			if dep == n.workloadRef() && !freeWorker {
				r.Logf("%s: the evicted replica stays Pending until uncordon (one replica per worker, no free worker)", dep)
				continue
			}
			if err := cluster.WaitRollout(ctx, n.cs, ns, name, 3*time.Minute); err != nil {
				r.Errorf("pods of %s not Ready elsewhere after the drain: %v", dep, err)
			}
		}
		time.Sleep(5 * time.Second)
		total, failed := load.stop()
		r.Logf("evicted %d pods from %s; %d requests, %d failed", len(evicted), node, total, len(failed))
		if len(failed) > 0 {
			r.Errorf("%d of %d requests failed during the drain, want 0; first: %v", len(failed), total, first(failed, 5))
		}
		if resp := env.MustDo(r, sandbox.Request{Host: env.Cfg.Hosts.Services, Path: sandbox.EchoProbePath}); resp.Status != http.StatusOK {
			r.Errorf("after the drain: probe status %d", resp.Status)
		}
	})
}
