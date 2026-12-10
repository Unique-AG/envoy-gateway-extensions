// Package nodelevel tests behaviour across nodes and while the gateway, the backends or the services the gateway calls
// are disrupted or rotate keys (T-27, T-28, T-34 to T-38). The tests run serially, never delete a pod on or drain
// worker 1, and restore the cluster in t.Cleanup or on SIGINT/SIGTERM.
package nodelevel

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/client-go/kubernetes"

	"github.com/Unique-AG/envoy-gateway-extensions/test/e2e/internal/cluster"
	"github.com/Unique-AG/envoy-gateway-extensions/test/e2e/internal/sandbox"
)

const restoreTimeout = 5 * time.Minute

// pendingRestores are the restores of running tests; an interrupt runs them before the binary exits.
var pendingRestores = struct {
	sync.Mutex
	next int
	fns  map[int]func() error
}{fns: map[int]func() error{}}

// TestMain restores the cluster on SIGINT or SIGTERM, which would otherwise end the binary without t.Cleanup.
func TestMain(m *testing.M) {
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, syscall.SIGINT, syscall.SIGTERM)
	go func() {
		sig := <-signals
		fmt.Fprintf(os.Stderr, "nodelevel: %v: restoring the cluster before exit\n", sig)
		pendingRestores.Lock()
		for _, restore := range pendingRestores.fns {
			if err := restore(); err != nil {
				fmt.Fprintf(os.Stderr, "nodelevel: restore failed, run make sandbox/restore: %v\n", err)
			}
		}
		os.Exit(1)
	}()
	os.Exit(m.Run())
}

// nodeEnv is a node-level test's view of the cluster.
type nodeEnv struct {
	env       *sandbox.Env
	cs        kubernetes.Interface
	topo      cluster.Topology
	namespace string // of the gateway workload
	workload  string // name of the gateway Deployment
	replicas  int32  // the gateway Deployment's desired replicas
	backends  string // namespace of the backend apps (that of sandbox-echo)
}

var repair struct {
	sync.Once
	err error // of VerifySandbox; nil means the cluster is the kind sandbox and was repaired
}

// setup skips when a node-level precondition is missing and fails a disruptive test outside the kind sandbox; the
// first call repairs what a killed run left behind (cordoned workers, unfinished rollouts, backends on one worker).
func setup(env *sandbox.Env, r *sandbox.Recorder, disruptive bool) nodeEnv {
	r.Helper()
	cs := env.Kube(r)
	if env.Cfg.Workload == "" || env.Cfg.PodSelector == "" {
		r.Skipf("GATEWAY_WORKLOAD and GATEWAY_POD_SELECTOR are not set: the gateway module's e2e.env names them")
	}
	echo, _, err := cluster.ServicePods(r.Context(), cs, sandbox.EchoApp)
	if err != nil {
		r.Fatalf("%v", err)
	}
	backends := echo.Namespace
	repair.Do(func() {
		if repair.err = cluster.VerifySandbox(r.Context(), cs, env.Cfg.KubeContext); repair.err != nil {
			return
		}
		uncordoned, err := cluster.Repair(r.Context(), cs, restoreTimeout)
		if len(uncordoned) > 0 {
			r.Logf("uncordoned %v, left cordoned by an earlier run", uncordoned)
		}
		if err != nil {
			repair.err = fmt.Errorf("repairing the cluster left by an earlier run (make sandbox/restore): %w", err)
			return
		}
		restarted, err := cluster.Rebalance(r.Context(), cs, backends, restoreTimeout)
		if len(restarted) > 0 {
			r.Logf("restarted %v, left on one worker by an earlier run", restarted)
		}
		if err != nil {
			repair.err = fmt.Errorf("spreading the backends over the workers: %w", err)
		}
	})
	if repair.err != nil {
		if disruptive {
			r.Fatalf("%v", repair.err)
		}
		r.Logf("not the kind sandbox, nothing repaired: %v", repair.err)
	}
	ns, name, _ := sandbox.SplitNamespaced(env.Cfg.Workload)
	topo, err := cluster.Discover(r.Context(), cs, ns, env.Cfg.PodSelector)
	if err != nil {
		r.Fatalf("%v", err)
	}
	replicas, err := deploymentReplicas(r.Context(), cs, ns, name)
	if err != nil {
		r.Fatalf("reading %s: %v", env.Cfg.Workload, err)
	}
	if msg := topo.NodeLevelSkip(replicas); msg != "" {
		r.Skipf("%s", msg)
	}
	r.Logf("workers %v, worker 1 %q, gateway pods per node %v", topo.Workers, topo.Worker1, topo.PodsPerNode())
	if ready := len(topo.GatewayPods); ready < 2 {
		r.Fatalf("%d of the %d gateway replicas of %s are Ready, the node-level tests need at least 2", ready, replicas, env.Cfg.Workload)
	}
	return nodeEnv{env: env, cs: cs, topo: topo, namespace: ns, workload: name, replicas: replicas, backends: backends}
}

func (n nodeEnv) workloadRef() string { return n.namespace + "/" + n.workload }

// restoreOnCleanup uncordons node (when set), waits for the rollouts and spreads the backends over the workers again
// (a drain leaves them all on the other worker) once the test ends, whatever its result, or when the binary is
// interrupted.
func (n nodeEnv) restoreOnCleanup(r *sandbox.Recorder, node string, deployments ...string) {
	all := unique(append([]string{n.workloadRef()}, deployments...))
	restore := func() error {
		ctx, cancel := context.WithTimeout(context.Background(), 2*restoreTimeout+time.Minute)
		defer cancel()
		if err := cluster.Restore(ctx, n.cs, node, all, restoreTimeout); err != nil {
			return err
		}
		_, err := cluster.Rebalance(ctx, n.cs, n.backends, restoreTimeout)
		return err
	}
	onCleanup(r, "restoring the cluster", restore)
}

// onCleanup runs restore once the test ends, whatever its result, or when the binary is interrupted; a restore error
// fails the test outside the known-findings rule.
func onCleanup(r *sandbox.Recorder, what string, restore func() error) {
	pendingRestores.Lock()
	id := pendingRestores.next
	pendingRestores.next++
	pendingRestores.fns[id] = restore
	pendingRestores.Unlock()
	r.Restore(what, func() error {
		pendingRestores.Lock()
		delete(pendingRestores.fns, id)
		pendingRestores.Unlock()
		return restore()
	})
}

// echoThroughGateway sends one request on a new connection and returns the echo.
func (n nodeEnv) echoThroughGateway(r *sandbox.Recorder, client *http.Client, token string) (sandbox.Echo, error) {
	resp, err := n.env.Do(r.Context(), sandbox.Request{
		Host: n.env.Cfg.Hosts.Services, Path: sandbox.EchoPath + "/node-level",
		Header: sandbox.Bearer(token), Client: client,
	})
	if err != nil {
		return sandbox.Echo{}, err
	}
	echo, ok := resp.Echo()
	if resp.Status != http.StatusOK || !ok {
		return sandbox.Echo{}, fmt.Errorf("status %d %s", resp.Status, sandbox.Snippet(resp.Body))
	}
	return echo, nil
}

// podNode returns the node of the pod named name in pods.
func podNode(pods []corev1.Pod, name string) string {
	for _, p := range pods {
		if p.Name == name {
			return p.Spec.NodeName
		}
	}
	return ""
}

// targetPort resolves the container port behind the Service's first port on pod.
func targetPort(svc corev1.Service, pod corev1.Pod) int32 {
	port := svc.Spec.Ports[0]
	switch {
	case port.TargetPort.Type == intstr.Int && port.TargetPort.IntVal != 0:
		return port.TargetPort.IntVal
	case port.TargetPort.Type == intstr.String:
		for _, c := range pod.Spec.Containers {
			for _, cp := range c.Ports {
				if cp.Name == port.TargetPort.StrVal {
					return cp.ContainerPort
				}
			}
		}
	}
	return port.Port
}

// steadyLoad sends GET requests at a fixed rate, each on a new connection,
// and counts failures (transport errors and non-200 answers).
type steadyLoad struct {
	cancel context.CancelFunc
	wg     sync.WaitGroup
	mu     sync.Mutex
	total  int
	failed []string
}

func startLoad(ctx context.Context, env *sandbox.Env, perSecond int, path string) *steadyLoad {
	ctx, cancel := context.WithCancel(ctx)
	l := &steadyLoad{cancel: cancel}
	client := env.FreshClient()
	ticker := time.NewTicker(time.Second / time.Duration(perSecond))
	l.wg.Go(func() {
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case at := <-ticker.C:
				l.wg.Go(func() {
					resp, err := env.Do(context.WithoutCancel(ctx), sandbox.Request{
						Host: env.Cfg.Hosts.Services, Path: path, Client: client, Timeout: 15 * time.Second,
					})
					l.mu.Lock()
					defer l.mu.Unlock()
					l.total++
					switch {
					case err != nil:
						l.failed = append(l.failed, fmt.Sprintf("%s: %v", at.Format(time.TimeOnly), err))
					case resp.Status != http.StatusOK:
						l.failed = append(l.failed, fmt.Sprintf("%s: status %d", at.Format(time.TimeOnly), resp.Status))
					}
				})
			}
		}
	})
	return l
}

// stop ends the load, waits for requests in flight and returns the counts.
func (l *steadyLoad) stop() (int, []string) {
	l.cancel()
	l.wg.Wait()
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.total, l.failed
}

// deploymentReplicas reads spec.replicas of namespace/name.
func deploymentReplicas(ctx context.Context, cs kubernetes.Interface, namespace, name string) (int32, error) {
	d, err := cs.AppsV1().Deployments(namespace).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return 0, err
	}
	if d.Spec.Replicas == nil {
		return 1, nil
	}
	return *d.Spec.Replicas, nil
}

func unique(in []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, s := range in {
		if s != "" && !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}

func first(items []string, n int) []string {
	if len(items) > n {
		return items[:n]
	}
	return items
}
