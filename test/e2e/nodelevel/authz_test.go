package nodelevel

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"

	"github.com/Unique-AG/envoy-gateway-extensions/test/e2e/internal/cluster"
	"github.com/Unique-AG/envoy-gateway-extensions/test/e2e/internal/sandbox"
)

// T-47: restarting the authorization service under a steady load of both modes, by a rolling restart and by deleting a
// Ready pod, fails no request: the other replica answers while one stops, and the proxies leave a stopping pod first.
func TestT47AuthzRestartUnderLoad(t *testing.T) {
	env := sandbox.Get(t)
	env.Run(t, "T-47", func(r *sandbox.Recorder) {
		if env.Cfg.Authz.Workload == "" {
			r.Skipf("GATEWAY_AUTHZ_WORKLOAD is not set: the gateway module's e2e.env names the Deployment of the authorization service it calls, if any")
		}
		cs, _ := prepare(env, r, true)
		ctx := r.Context()
		ns, name, _ := sandbox.SplitNamespaced(env.Cfg.Authz.Workload)
		d, err := cs.AppsV1().Deployments(ns).Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			r.Fatalf("reading %s: %v", env.Cfg.Authz.Workload, err)
		}
		replicas, err := deploymentReplicas(ctx, cs, ns, name)
		if err != nil {
			r.Fatalf("reading %s: %v", env.Cfg.Authz.Workload, err)
		}
		if replicas < 2 {
			r.Skipf("%s has %d replica(s): a restart without failed requests needs at least 2, one to answer while the other stops", env.Cfg.Authz.Workload, replicas)
		}
		selector := metav1.FormatLabelSelector(d.Spec.Selector)
		onCleanup(r, "waiting for the rollout of "+env.Cfg.Authz.Workload, func() error {
			ctx, cancel := context.WithTimeout(context.Background(), restoreTimeout+time.Minute)
			defer cancel()
			return cluster.WaitRollout(ctx, cs, ns, name, restoreTimeout)
		})
		token := env.ValidToken(r)
		kinds := []loadRequest{
			{"jwt", sandbox.Request{Host: env.Cfg.Hosts.Services, Path: sandbox.EchoPath + "/t47", Header: sandbox.Bearer(token)}},
			{"api-key", sandbox.Request{Host: env.Cfg.Hosts.Services, Path: sandbox.VersionedEchoPath + "/t47", Header: sandbox.APIKeyHeader(sandbox.APIKeyValid)}},
		}
		readyPods := func() cluster.Topology {
			topo, err := cluster.Discover(ctx, cs, ns, selector)
			if err != nil {
				r.Fatalf("%v", err)
			}
			if len(topo.GatewayPods) < 2 {
				r.Fatalf("%d Ready pods of %s, the test needs 2 so one answers while the other stops", len(topo.GatewayPods), env.Cfg.Authz.Workload)
			}
			return topo
		}
		variants := []struct {
			name string
			// disrupt returns the pods that must be gone before the load stops.
			disrupt func(cluster.Topology) ([]corev1.Pod, error)
		}{
			{"rolling restart", func(topo cluster.Topology) ([]corev1.Pod, error) {
				return topo.GatewayPods, cluster.RestartDeployment(ctx, cs, ns, name)
			}},
			{"deleted Ready pod", func(topo cluster.Topology) ([]corev1.Pod, error) {
				// Worker 1 is never disrupted, as for the gateway's own pods.
				targets := topo.KillTargets()
				if len(targets) == 0 {
					return nil, fmt.Errorf("no Ready pod of %s outside worker 1 %q: pods per node %v", env.Cfg.Authz.Workload, topo.Worker1, topo.PodsPerNode())
				}
				return targets[:1], cluster.DeletePod(ctx, cs, targets[0])
			}},
		}
		client := sandbox.NewHTTPClient(env.Path, env.Roots, true)
		for _, v := range variants {
			topo := readyPods()
			load := startRequests(ctx, env, 20, client, kinds...)
			if err := load.waitAnswered(ctx, 100, time.Minute); err != nil {
				load.stop()
				r.Fatalf("%s: before the disruption: %v", v.name, err)
			}
			start := time.Now()
			gone, err := v.disrupt(topo)
			if err != nil {
				load.stop()
				r.Fatalf("%s: %v", v.name, err)
			}
			waitErr := waitReplaced(ctx, cs, ns, name, selector, int(replicas), gone)
			took := time.Since(start)
			// A tail after the last old pod has gone, so a failure of the endpoint change after it is counted too.
			tailErr := load.waitAnswered(ctx, load.answered()+100, time.Minute)
			summaries := load.summaries()
			names := make([]string, 0, len(gone))
			for _, p := range gone {
				names = append(names, p.Name+" on "+p.Spec.NodeName)
			}
			r.Logf("%s of %s: replaced %v in %s", v.name, env.Cfg.Authz.Workload, names, took.Round(100*time.Millisecond))
			if waitErr != nil {
				r.Errorf("%s: not done within the limit: %v", v.name, waitErr)
			}
			if tailErr != nil {
				r.Errorf("%s: after the disruption: %v", v.name, tailErr)
			}
			for _, s := range summaries {
				r.Logf("%s, %s requests: %d sent, %d failed %v, longest time without a successful answer %s",
					v.name, s.name, s.total, len(s.failed), statusCounts(s.byStatus), s.longestGap.Round(time.Millisecond))
				if len(s.failed) > 0 {
					r.Errorf("%s: %d of %d %s requests failed, want 0: %v", v.name, len(s.failed), s.total, s.name, first(s.failed, 10))
				}
			}
		}
	})
}

// waitReplaced waits until the gone pods no longer exist, the Deployment has finished its rollout and replicas pods are
// Ready again, read from the pods themselves.
func waitReplaced(ctx context.Context, cs kubernetes.Interface, ns, name, selector string, replicas int, gone []corev1.Pod) error {
	for _, p := range gone {
		if err := cluster.WaitPodGone(ctx, cs, p, 2*time.Minute); err != nil {
			return err
		}
	}
	if err := cluster.WaitRollout(ctx, cs, ns, name, 3*time.Minute); err != nil {
		return err
	}
	return cluster.WaitReadyPods(ctx, cs, ns, selector, replicas, time.Minute)
}

// statusCounts renders failures by status in a stable order, such as "403×3 transport error×1".
func statusCounts(byStatus map[string]int) string {
	parts := make([]string, 0, len(byStatus))
	for _, status := range slices.Sorted(maps.Keys(byStatus)) {
		parts = append(parts, fmt.Sprintf("%s×%d", status, byStatus[status]))
	}
	return "[" + strings.Join(parts, " ") + "]"
}
