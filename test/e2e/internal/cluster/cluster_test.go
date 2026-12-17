package cluster

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	coordinationv1 "k8s.io/api/coordination/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"
)

const (
	gwNamespace = "system"
	gwSelector  = "app.kubernetes.io/name=gateway"
)

func node(name string, labels map[string]string) *corev1.Node {
	return &corev1.Node{
		ObjectMeta: metav1.ObjectMeta{Name: name, Labels: labels},
		Spec:       corev1.NodeSpec{ProviderID: "kind://docker/gateway-sandbox/" + name},
	}
}

func pod(namespace, name, nodeName, ip string, labels map[string]string) *corev1.Pod {
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: name, Labels: labels},
		Spec:       corev1.PodSpec{NodeName: nodeName},
		Status: corev1.PodStatus{
			Phase:  corev1.PodRunning,
			PodIP:  ip,
			PodIPs: []corev1.PodIP{{IP: ip}},
			Conditions: []corev1.PodCondition{{
				Type: corev1.PodReady, Status: corev1.ConditionTrue,
			}},
		},
	}
}

// sandboxCluster builds a control-plane, workers worker nodes (the first one
// labelled as worker 1) and one gateway pod on each of the first replicas workers.
func sandboxCluster(workers, replicas int) []runtime.Object {
	objs := []runtime.Object{node("gateway-sandbox-control-plane", map[string]string{controlPlaneRole: ""})}
	gw := map[string]string{"app.kubernetes.io/name": "gateway"}
	for i := 1; i <= workers; i++ {
		name := "gateway-sandbox-worker"
		if i > 1 {
			name = fmt.Sprintf("gateway-sandbox-worker%d", i)
		}
		labels := map[string]string{}
		if i == 1 {
			labels[IngressLabel] = "true"
		}
		objs = append(objs, node(name, labels))
		if i <= replicas {
			objs = append(objs, pod(gwNamespace, fmt.Sprintf("kong-gateway-%d", i), name, fmt.Sprintf("10.244.%d.10", i), gw))
		}
	}
	return objs
}

func discover(t *testing.T, workers, replicas int) Topology {
	t.Helper()
	topo, err := Discover(context.Background(), fake.NewClientset(sandboxCluster(workers, replicas)...), gwNamespace, gwSelector)
	if err != nil {
		t.Fatal(err)
	}
	return topo
}

func TestNodeLevelSkipNamesTheCounts(t *testing.T) {
	t.Parallel()
	cases := []struct {
		workers, ready int
		replicas       int32
		want           string
	}{
		{1, 1, 1, "node-level: needs ≥ 2 workers and ≥ 2 gateway replicas, found 1 workers and 1 replicas (the sandbox has two workers; set GATEWAY_REPLICAS)"},
		{2, 1, 1, "node-level: needs ≥ 2 workers and ≥ 2 gateway replicas, found 2 workers and 1 replicas (the sandbox has two workers; set GATEWAY_REPLICAS)"},
		{1, 1, 2, "node-level: needs ≥ 2 workers and ≥ 2 gateway replicas, found 1 workers and 2 replicas (the sandbox has two workers; set GATEWAY_REPLICAS)"},
		// A configured replica that is not Ready is a failure of the tests, not a reason to skip them.
		{2, 1, 2, ""},
		{2, 2, 2, ""},
		{3, 2, 2, ""},
	}
	for _, c := range cases {
		t.Run(fmt.Sprintf("%d workers %d of %d replicas ready", c.workers, c.ready, c.replicas), func(t *testing.T) {
			t.Parallel()
			topo := discover(t, c.workers, c.ready)
			if got := topo.NodeLevelSkip(c.replicas); got != c.want {
				t.Fatalf("got %q, want %q", got, c.want)
			}
		})
	}
}

func TestDiscoverIgnoresControlPlaneAndUnreadyPods(t *testing.T) {
	t.Parallel()
	objs := sandboxCluster(2, 2)
	notReady := pod(gwNamespace, "kong-gateway-pending", "", "", map[string]string{"app.kubernetes.io/name": "gateway"})
	notReady.Status.Phase = corev1.PodPending
	objs = append(objs, notReady)
	topo, err := Discover(context.Background(), fake.NewClientset(objs...), gwNamespace, gwSelector)
	if err != nil {
		t.Fatal(err)
	}
	if len(topo.Workers) != 2 || topo.Worker1 != "gateway-sandbox-worker" || len(topo.GatewayPods) != 2 {
		t.Fatalf("topology %+v", topo)
	}
	if got := topo.PodsPerNode(); got["gateway-sandbox-worker"] != 1 || got["gateway-sandbox-worker2"] != 1 {
		t.Fatalf("pods per node %v", got)
	}
	if p, ok := topo.GatewayPodByIP("10.244.2.10"); !ok || p.Name != "kong-gateway-2" {
		t.Fatalf("pod by IP: %v %v", p.Name, ok)
	}
}

func TestWorkerOneIsNeverATarget(t *testing.T) {
	t.Parallel()
	topo := discover(t, 3, 3)
	for _, p := range topo.KillTargets() {
		if p.Spec.NodeName == topo.Worker1 {
			t.Fatalf("kill target %s runs on worker 1", p.Name)
		}
	}
	if len(topo.KillTargets()) != 2 {
		t.Fatalf("want 2 kill targets, got %d", len(topo.KillTargets()))
	}
	backends := []corev1.Pod{
		*pod("apps", "sandbox-echo-a", "gateway-sandbox-worker", "10.244.1.20", nil),
		*pod("apps", "sandbox-echo-b", "gateway-sandbox-worker", "10.244.1.21", nil),
		*pod("apps", "sandbox-echo-c", "gateway-sandbox-worker3", "10.244.3.20", nil),
	}
	target, err := topo.DrainTarget(backends)
	if err != nil {
		t.Fatal(err)
	}
	if target != "gateway-sandbox-worker3" {
		t.Fatalf("drain target %s, want the non-ingress worker with most backends", target)
	}

	only := discover(t, 2, 1)
	if _, err := only.DrainTarget(nil); err == nil || !strings.Contains(err.Error(), "worker 1") {
		t.Fatalf("with the only replica on worker 1: %v", err)
	}
}

func TestGatewayPodOnTheControlPlaneIsNoTarget(t *testing.T) {
	t.Parallel()
	objs := append(sandboxCluster(2, 1),
		pod(gwNamespace, "kong-gateway-cp", "gateway-sandbox-control-plane", "10.244.0.10", map[string]string{"app.kubernetes.io/name": "gateway"}))
	topo, err := Discover(context.Background(), fake.NewClientset(objs...), gwNamespace, gwSelector)
	if err != nil {
		t.Fatal(err)
	}
	if got := topo.KillTargets(); len(got) != 0 {
		t.Fatalf("kill targets %v, want none: one replica is on worker 1, the other on the control plane", got)
	}
	if _, err := topo.DrainTarget(nil); err == nil {
		t.Fatal("the control plane was chosen as drain target")
	}
}

func TestWorkerOneUnknownMeansNoTargets(t *testing.T) {
	t.Parallel()
	topo := discover(t, 3, 3)
	topo.Worker1 = ""
	if got := topo.KillTargets(); len(got) != 0 {
		t.Fatalf("without worker 1 every gateway pod is a kill target: %d", len(got))
	}
	if _, err := topo.DrainTarget(nil); err == nil {
		t.Fatal("without worker 1 a drain target was chosen")
	}
}

func TestVerifySandbox(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	if err := VerifySandbox(ctx, fake.NewClientset(sandboxCluster(2, 2)...), "kind-gateway-sandbox"); err != nil {
		t.Fatalf("sandbox refused: %v", err)
	}
	cases := map[string]struct {
		objs    []runtime.Object
		context string
		want    string
	}{
		"not a kind context": {sandboxCluster(2, 2), "managed-cluster", "not a kind context"},
		"other kind cluster": {sandboxCluster(2, 2), "kind-other", "is not the kind sandbox"},
		"cloud nodes": {[]runtime.Object{&corev1.Node{
			ObjectMeta: metav1.ObjectMeta{Name: "managed-1", Labels: map[string]string{IngressLabel: "true"}},
			Spec:       corev1.NodeSpec{ProviderID: "cloud:///zone/managed-1"},
		}}, "kind-gateway-sandbox", "is not the kind sandbox"},
		"no worker 1": {
			[]runtime.Object{node("gateway-sandbox-worker", nil), node("gateway-sandbox-worker2", nil)},
			"kind-gateway-sandbox", "want exactly one node labelled",
		},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			err := VerifySandbox(ctx, fake.NewClientset(c.objs...), c.context)
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("got %v, want an error containing %q", err, c.want)
			}
		})
	}
}

func TestRepairUncordonsWorkersAndWaitsForEveryDeployment(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	objs := append(sandboxCluster(2, 2), deployment(gwNamespace, "kong-gateway", 2), deployment("apps", "sandbox-echo", 1))
	cs := fake.NewClientset(objs...)
	_ = SetUnschedulable(ctx, cs, "gateway-sandbox-worker2", true)
	go func() {
		time.Sleep(1500 * time.Millisecond)
		_, _ = cs.AppsV1().Deployments("apps").UpdateStatus(ctx, deployment("apps", "sandbox-echo", 2), metav1.UpdateOptions{})
	}()
	uncordoned, err := Repair(ctx, cs, 20*time.Second)
	if err != nil || len(uncordoned) != 1 || uncordoned[0] != "gateway-sandbox-worker2" {
		t.Fatalf("uncordoned %v, err %v", uncordoned, err)
	}
	if d, _ := cs.AppsV1().Deployments("apps").Get(ctx, "sandbox-echo", metav1.GetOptions{}); d.Status.ReadyReplicas != 2 {
		t.Fatal("Repair returned before sandbox-echo finished its rollout")
	}
	if n, _ := cs.CoreV1().Nodes().Get(ctx, "gateway-sandbox-worker2", metav1.GetOptions{}); n.Spec.Unschedulable {
		t.Fatal("worker still cordoned")
	}
}

func TestCiliumL2SkipMessages(t *testing.T) {
	t.Parallel()
	want := map[string]string{
		CheckSpreadTraffic:  "cilium-l2: Local policy serves from the L2 lease holder's pod only",
		CheckRollingRestart: "cilium-l2: the L2 lease move drops 2 to 7 requests per restart, measured",
		CheckOtherReplica:   "cilium-l2: Local policy serves from the L2 lease holder's pod only",
		CheckNodeDrain:      "cilium-l2: draining the lease holder moves the lease and drops requests by design",
	}
	for check, msg := range want {
		if got := CiliumL2Skip(check); got != msg {
			t.Errorf("%s: got %q, want %q", check, got, msg)
		}
	}
	if got := CiliumL2Skip("T-01"); got != "" {
		t.Errorf("a check without a skip: got %q", got)
	}
}

func lbService(name string, selector map[string]string) *corev1.Service {
	return &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{Namespace: gwNamespace, Name: name},
		Spec:       corev1.ServiceSpec{Type: corev1.ServiceTypeLoadBalancer, Selector: selector},
	}
}

func l2Lease(service, holder string) *coordinationv1.Lease {
	return &coordinationv1.Lease{
		ObjectMeta: metav1.ObjectMeta{Namespace: "kube-system", Name: "cilium-l2announce-" + gwNamespace + "-" + service},
		Spec:       coordinationv1.LeaseSpec{HolderIdentity: &holder},
	}
}

func l2LeaseDotted(service, holder string) *coordinationv1.Lease {
	l := l2Lease(service, holder)
	l.Name = "cilium-l2announce-" + gwNamespace + "." + service
	return l
}

func TestL2LeaseHolder(t *testing.T) {
	t.Parallel()
	kong := map[string]string{"app.kubernetes.io/name": "gateway"}
	envoy := map[string]string{"app.kubernetes.io/name": "envoy"}
	gw := *pod(gwNamespace, "kong-gateway-1", "gateway-sandbox-worker2", "10.244.2.10", map[string]string{"app.kubernetes.io/name": "gateway", "pod-template-hash": "x"})
	lock := &coordinationv1.Lease{ObjectMeta: metav1.ObjectMeta{Namespace: "kube-system", Name: "cilium-operator-resource-lock"}}
	clusterIP := &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{Namespace: gwNamespace, Name: "kong-admin"},
		Spec:       corev1.ServiceSpec{Type: corev1.ServiceTypeClusterIP, Selector: kong},
	}
	tests := []struct {
		name    string
		objs    []runtime.Object
		want    string
		wantErr string
	}{
		{
			name: "one gateway",
			objs: []runtime.Object{lbService("kong-gateway-proxy", kong), clusterIP, l2Lease("kong-gateway-proxy", "gateway-sandbox-worker2"), lock},
			want: "gateway-sandbox-worker2",
		},
		{
			name: "lease named by the dotted form of Cilium 1.20",
			objs: []runtime.Object{lbService("kong-gateway-proxy", kong), l2LeaseDotted("kong-gateway-proxy", "gateway-sandbox-worker2")},
			want: "gateway-sandbox-worker2",
		},
		{
			name: "two gateways side by side",
			objs: []runtime.Object{
				lbService("kong-gateway-proxy", kong), l2Lease("kong-gateway-proxy", "gateway-sandbox-worker2"),
				lbService("envoy-gateway-proxy", envoy), l2Lease("envoy-gateway-proxy", "gateway-sandbox-worker"),
			},
			want: "gateway-sandbox-worker2",
		},
		{
			name:    "no lease",
			objs:    []runtime.Object{lbService("kong-gateway-proxy", kong), lock},
			wantErr: "reading lease",
		},
		{
			name:    "no LoadBalancer Service",
			objs:    []runtime.Object{clusterIP},
			wantErr: "want one LoadBalancer Service",
		},
		{
			name:    "two LoadBalancer Services select the pod",
			objs:    []runtime.Object{lbService("a", kong), lbService("b", kong)},
			wantErr: "want one LoadBalancer Service",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, err := L2LeaseHolder(context.Background(), fake.NewClientset(tt.objs...), gw)
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("err = %v, want one containing %q", err, tt.wantErr)
				}
				return
			}
			if err != nil || got != tt.want {
				t.Fatalf("got %q %v, want %q", got, err, tt.want)
			}
		})
	}
}

func deployment(namespace, name string, ready int32) *appsv1.Deployment {
	replicas := int32(2)
	return &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: name, Generation: 2},
		Spec:       appsv1.DeploymentSpec{Replicas: &replicas},
		Status: appsv1.DeploymentStatus{
			ObservedGeneration: 2, Replicas: replicas, UpdatedReplicas: ready,
			ReadyReplicas: ready, AvailableReplicas: ready, UnavailableReplicas: replicas - ready,
		},
	}
}

func TestRestoreUncordonsAndWaitsForTheRollout(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	objs := append(sandboxCluster(2, 2), deployment(gwNamespace, "kong-gateway", 1))
	cs := fake.NewClientset(objs...)
	if err := SetUnschedulable(ctx, cs, "gateway-sandbox-worker2", true); err != nil {
		t.Fatal(err)
	}
	ready := make(chan time.Time, 1)
	go func() {
		time.Sleep(1500 * time.Millisecond)
		_, _ = cs.AppsV1().Deployments(gwNamespace).UpdateStatus(ctx, deployment(gwNamespace, "kong-gateway", 2), metav1.UpdateOptions{})
		ready <- time.Now()
	}()
	if err := Restore(ctx, cs, "gateway-sandbox-worker2", []string{"system/kong-gateway"}, 20*time.Second); err != nil {
		t.Fatal(err)
	}
	if time.Now().Before(<-ready) {
		t.Fatal("Restore returned before the rollout finished")
	}
	n, err := cs.CoreV1().Nodes().Get(ctx, "gateway-sandbox-worker2", metav1.GetOptions{})
	if err != nil || n.Spec.Unschedulable {
		t.Fatalf("node still cordoned: %v", err)
	}
}

func TestRestoreReportsAStuckRolloutAndStillUncordons(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	objs := append(sandboxCluster(2, 2), deployment(gwNamespace, "kong-gateway", 1))
	cs := fake.NewClientset(objs...)
	_ = SetUnschedulable(ctx, cs, "gateway-sandbox-worker2", true)
	err := Restore(ctx, cs, "gateway-sandbox-worker2", []string{"system/kong-gateway"}, 1500*time.Millisecond)
	if err == nil || !strings.Contains(err.Error(), "rollout of system/kong-gateway") {
		t.Fatalf("got %v", err)
	}
	n, _ := cs.CoreV1().Nodes().Get(ctx, "gateway-sandbox-worker2", metav1.GetOptions{})
	if n.Spec.Unschedulable {
		t.Fatal("node still cordoned after a failed rollout wait")
	}
}

func TestDrainableSkipsDaemonSetAndMirrorPods(t *testing.T) {
	t.Parallel()
	ds := pod("kube-system", "cilium-x", "n", "", nil)
	ds.OwnerReferences = []metav1.OwnerReference{{Kind: "DaemonSet", Name: "cilium"}}
	mirror := pod("kube-system", "etcd", "n", "", nil)
	mirror.Annotations = map[string]string{corev1.MirrorPodAnnotationKey: "x"}
	app := pod("apps", "sandbox-echo-a", "n", "", nil)
	if drainable(*ds) || drainable(*mirror) || !drainable(*app) {
		t.Fatal("drain selection wrong")
	}
}

func TestDrainTimeoutBoundsTheWholeDrain(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	// Only pods on the drained node: the fake clientset ignores the spec.nodeName field selector.
	objs := append(sandboxCluster(2, 0),
		pod("apps", "sandbox-echo-a", "gateway-sandbox-worker2", "10.244.2.20", nil),
		pod("apps", "sandbox-echo-b", "gateway-sandbox-worker2", "10.244.2.21", nil))
	cs := fake.NewClientset(objs...)
	cs.PrependReactor("create", "pods", func(action k8stesting.Action) (bool, runtime.Object, error) {
		if action.GetSubresource() != "eviction" {
			return false, nil, nil
		}
		return true, nil, apierrors.NewTooManyRequests("blocked by a PodDisruptionBudget", 1)
	})
	const timeout = 2 * time.Second
	start := time.Now()
	evict, err := Drain(ctx, cs, "gateway-sandbox-worker2", timeout)
	took := time.Since(start)
	if err == nil {
		t.Fatal("drain against a blocking PodDisruptionBudget succeeded")
	}
	// Both pods are blocked: a timeout per eviction would take twice as long.
	if took > timeout+time.Second {
		t.Fatalf("drain took %s with a timeout of %s", took, timeout)
	}
	if len(evict) != 2 {
		t.Fatalf("want the 2 pods it meant to evict, got %d", len(evict))
	}
	n, _ := cs.CoreV1().Nodes().Get(ctx, "gateway-sandbox-worker2", metav1.GetOptions{})
	if !n.Spec.Unschedulable {
		t.Fatal("node not cordoned")
	}
}

// backendDeployment is a rolled-out Deployment of two replicas in apps selecting app.kubernetes.io/instance=name,
// with its Ready pods on the given nodes.
func backendDeployment(name string, nodes ...string) []runtime.Object {
	labels := map[string]string{"app.kubernetes.io/instance": name}
	d := deployment("apps", name, 2)
	d.Spec.Selector = &metav1.LabelSelector{MatchLabels: labels}
	objs := make([]runtime.Object, 0, 1+len(nodes))
	objs = append(objs, d)
	for i, n := range nodes {
		objs = append(objs, pod("apps", fmt.Sprintf("%s-%d", name, i), n, fmt.Sprintf("10.244.9.%d", i+1), labels))
	}
	return objs
}

func TestWaitSpreadNamesTheDeploymentOnOneWorker(t *testing.T) {
	t.Parallel()
	objs := sandboxCluster(2, 0)
	objs = append(objs, backendDeployment("sandbox-echo", "gateway-sandbox-worker", "gateway-sandbox-worker")...)
	objs = append(objs, backendDeployment("sandbox-stream", "gateway-sandbox-worker", "gateway-sandbox-worker2")...)
	err := WaitSpread(context.Background(), fake.NewClientset(objs...), "apps", 1500*time.Millisecond)
	want := "sandbox-echo has Ready pods per node map[gateway-sandbox-worker:2]"
	if err == nil || !strings.Contains(err.Error(), want) || strings.Contains(err.Error(), "sandbox-stream") {
		t.Fatalf("got %v, want an error naming only %q", err, want)
	}
}

func TestWaitSpreadCountsOnlyReadyPodsOnWorkers(t *testing.T) {
	t.Parallel()
	objs := sandboxCluster(2, 0)
	objs = append(objs, backendDeployment("sandbox-echo", "gateway-sandbox-worker", "gateway-sandbox-control-plane")...)
	objs = append(objs, backendDeployment("sandbox-web", "gateway-sandbox-worker", "gateway-sandbox-worker2")...)
	notReady, ok := objs[len(objs)-1].(*corev1.Pod)
	if !ok {
		t.Fatal("the last object is not the second sandbox-web pod")
	}
	notReady.Status.Conditions[0].Status = corev1.ConditionFalse
	err := WaitSpread(context.Background(), fake.NewClientset(objs...), "apps", 1500*time.Millisecond)
	if err == nil || !strings.Contains(err.Error(), "sandbox-echo has") || !strings.Contains(err.Error(), "sandbox-web has") {
		t.Fatalf("got %v, want both Deployments named (control-plane pod, unready pod)", err)
	}
}

func TestWaitSpreadNeedsTwoWorkers(t *testing.T) {
	t.Parallel()
	objs := append(sandboxCluster(1, 0), backendDeployment("sandbox-echo", "gateway-sandbox-worker", "gateway-sandbox-worker")...)
	if err := WaitSpread(context.Background(), fake.NewClientset(objs...), "apps", time.Second); err != nil {
		t.Fatalf("one worker: got %v, want no wait", err)
	}
}

func TestRebalanceRestartsOnlyTheDeploymentOnOneWorker(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	objs := sandboxCluster(2, 0)
	objs = append(objs, backendDeployment("sandbox-echo", "gateway-sandbox-worker", "gateway-sandbox-worker")...)
	objs = append(objs, backendDeployment("sandbox-stream", "gateway-sandbox-worker", "gateway-sandbox-worker2")...)
	cs := fake.NewClientset(objs...)
	// The fake has no scheduler: once the restart lands, one pod of the restarted Deployment moves to worker 2.
	restarts := make(chan string, 4)
	cs.PrependReactor("patch", "deployments", func(action k8stesting.Action) (bool, runtime.Object, error) {
		if patch, ok := action.(k8stesting.PatchAction); ok {
			restarts <- patch.GetName()
		}
		return false, nil, nil
	})
	go func() {
		name := <-restarts
		p, err := cs.CoreV1().Pods("apps").Get(ctx, name+"-1", metav1.GetOptions{})
		if err != nil {
			return
		}
		p.Spec.NodeName = "gateway-sandbox-worker2"
		_, _ = cs.CoreV1().Pods("apps").Update(ctx, p, metav1.UpdateOptions{})
	}()
	restarted, err := Rebalance(ctx, cs, "apps", 10*time.Second)
	if err != nil || len(restarted) != 1 || restarted[0] != "apps/sandbox-echo" {
		t.Fatalf("restarted %v, err %v; want only apps/sandbox-echo", restarted, err)
	}
}

func TestRebalanceReportsAReplicaThatStaysOnOneWorker(t *testing.T) {
	t.Parallel()
	objs := append(sandboxCluster(2, 0), backendDeployment("sandbox-echo", "gateway-sandbox-worker", "gateway-sandbox-worker")...)
	restarted, err := Rebalance(context.Background(), fake.NewClientset(objs...), "apps", 1500*time.Millisecond)
	if len(restarted) != 1 || err == nil || !strings.Contains(err.Error(), "sandbox-echo has Ready pods per node") {
		t.Fatalf("restarted %v, err %v; want the restart and an error naming sandbox-echo", restarted, err)
	}
}

func TestScaleDeploymentWaitsForThePodsAndReturnsTheOldReplicas(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	d := deployment("apps", "repo", 2)
	d.Spec.Selector = &metav1.LabelSelector{MatchLabels: map[string]string{"app": "repo"}}
	cs := fake.NewClientset(d, pod("apps", "repo-a", "w1", "10.0.0.1", map[string]string{"app": "repo"}))
	// The fake has no controller: the pod goes and the status follows a moment after the patch.
	go func() {
		time.Sleep(1500 * time.Millisecond)
		_ = cs.CoreV1().Pods("apps").Delete(ctx, "repo-a", metav1.DeleteOptions{})
		zero := deployment("apps", "repo", 0)
		zero.Spec.Replicas, zero.Status.Replicas, zero.Status.UnavailableReplicas = new(int32), 0, 0
		_, _ = cs.AppsV1().Deployments("apps").UpdateStatus(ctx, zero, metav1.UpdateOptions{})
	}()
	before, err := ScaleDeployment(ctx, cs, "apps", "repo", 0, 20*time.Second)
	if err != nil || before != 2 {
		t.Fatalf("before %d err %v, want 2 and no error", before, err)
	}
	if pods, _ := cs.CoreV1().Pods("apps").List(ctx, metav1.ListOptions{}); len(pods.Items) != 0 {
		t.Fatalf("ScaleDeployment returned with %d pods left", len(pods.Items))
	}
}

func TestScaleDeploymentReportsAMissingDeployment(t *testing.T) {
	t.Parallel()
	if _, err := ScaleDeployment(context.Background(), fake.NewClientset(), "apps", "none", 0, time.Second); err == nil ||
		!strings.Contains(err.Error(), "apps/none") {
		t.Fatalf("got %v", err)
	}
}

func TestDenyIngressSelectsTheDeploymentPodsAndAllowIngressRemovesIt(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	d := deployment("apps", "repo", 2)
	d.Spec.Selector = &metav1.LabelSelector{MatchLabels: map[string]string{"app": "repo"}}
	cs := fake.NewClientset(d)
	if err := DenyIngress(ctx, cs, "apps", "repo"); err != nil {
		t.Fatal(err)
	}
	policies, _ := cs.NetworkingV1().NetworkPolicies("apps").List(ctx, metav1.ListOptions{})
	if len(policies.Items) != 1 || policies.Items[0].Spec.PodSelector.MatchLabels["app"] != "repo" || len(policies.Items[0].Spec.Ingress) != 0 {
		t.Fatalf("policies %+v, want one without ingress rules selecting app=repo", policies.Items)
	}
	for range 2 {
		if err := AllowIngress(ctx, cs, "apps", "repo"); err != nil {
			t.Fatalf("AllowIngress: %v", err)
		}
	}
	if policies, _ := cs.NetworkingV1().NetworkPolicies("apps").List(ctx, metav1.ListOptions{}); len(policies.Items) != 0 {
		t.Fatalf("%d policies left", len(policies.Items))
	}
}

func TestConnectionsReadEachContainersExitCode(t *testing.T) {
	t.Parallel()
	terminated := func(name string, code int32) corev1.ContainerStatus {
		return corev1.ContainerStatus{Name: name, State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{ExitCode: code}}}
	}
	targets := []string{"10.96.0.1:443", "10.96.0.20:9001"}
	logs := map[string]string{"connect-0": "10.96.0.1 (10.96.0.1:443) open\n", "connect-1": "nc: 10.96.0.20 (10.96.0.20:9001): Connection timed out\n"}
	cases := []struct {
		name     string
		statuses []corev1.ContainerStatus
		want     []Connection
		wantErr  string
	}{
		{
			name:     "one open, one dropped",
			statuses: []corev1.ContainerStatus{terminated("connect-1", 1), terminated("connect-0", 0)},
			want: []Connection{
				{Target: targets[0], Open: true, Output: "10.96.0.1 (10.96.0.1:443) open"},
				{Target: targets[1], Open: false, Output: "nc: 10.96.0.20 (10.96.0.20:9001): Connection timed out"},
			},
		},
		{
			name:     "a container that never ran is an error, not a refusal",
			statuses: []corev1.ContainerStatus{terminated("connect-0", 0), {Name: "connect-1"}},
			wantErr:  "container connect-1 for 10.96.0.20:9001 has not terminated",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			done := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "suite-probe-x"}, Status: corev1.PodStatus{ContainerStatuses: c.statuses}}
			got, err := connections(done, targets, logs)
			if c.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), c.wantErr) {
					t.Fatalf("err %v, want %q", err, c.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if fmt.Sprint(got) != fmt.Sprint(c.want) {
				t.Fatalf("got %+v, want %+v", got, c.want)
			}
		})
	}
}

func TestRunConnectProbeRefusesBadTargetsBeforeCreatingAPod(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		targets []string
		wantErr string
	}{
		{"no targets", nil, "without targets"},
		{"target without port", []string{"10.96.0.1"}, `target "10.96.0.1"`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			cs := fake.NewClientset()
			_, err := RunConnectProbe(context.Background(), cs, ConnectProbe{Namespace: "system", Targets: c.targets})
			if err == nil || !strings.Contains(err.Error(), c.wantErr) {
				t.Fatalf("err %v, want %q", err, c.wantErr)
			}
			if pods, _ := cs.CoreV1().Pods("system").List(context.Background(), metav1.ListOptions{}); len(pods.Items) != 0 {
				t.Fatalf("%d pods created", len(pods.Items))
			}
		})
	}
}

func TestServicesSelectingNamesOnlyMatchingSelectors(t *testing.T) {
	t.Parallel()
	svc := func(name string, selector map[string]string) *corev1.Service {
		return &corev1.Service{ObjectMeta: metav1.ObjectMeta{Namespace: "system", Name: name}, Spec: corev1.ServiceSpec{Selector: selector}}
	}
	cs := fake.NewClientset(
		svc("proxy", map[string]string{"component": "proxy", "name": "envoy"}),
		svc("proxy-metrics", map[string]string{"component": "proxy"}),
		svc("headless-without-selector", nil),
		&corev1.Service{ObjectMeta: metav1.ObjectMeta{Namespace: "apps", Name: "other-namespace"}, Spec: corev1.ServiceSpec{Selector: map[string]string{"component": "proxy"}}},
	)
	got, err := ServicesSelecting(context.Background(), cs, "system", map[string]string{"component": "proxy", "managed-by": "x"})
	if err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(got) != "[proxy-metrics]" {
		t.Fatalf("got %v, want [proxy-metrics]", got)
	}
}

func TestWaitReadyPodsCountsOnlyReadyPodsNotBeingDeleted(t *testing.T) {
	t.Parallel()
	sel := map[string]string{"app": "authz"}
	deleting := pod("system", "authz-old", "w1", "10.0.0.3", sel)
	deleting.DeletionTimestamp = &metav1.Time{Time: time.Now()}
	pending := pod("system", "authz-new", "w2", "", sel)
	pending.Status.Phase = corev1.PodPending
	cases := []struct {
		name    string
		pods    []runtime.Object
		wantErr bool
	}{
		{"two Ready", []runtime.Object{pod("system", "authz-a", "w1", "10.0.0.1", sel), pod("system", "authz-b", "w2", "10.0.0.2", sel)}, false},
		{"one Ready, one being deleted", []runtime.Object{pod("system", "authz-a", "w1", "10.0.0.1", sel), deleting}, true},
		{"one Ready, one Pending", []runtime.Object{pod("system", "authz-a", "w1", "10.0.0.1", sel), pending}, true},
		{"two Ready and one being deleted", []runtime.Object{pod("system", "authz-a", "w1", "10.0.0.1", sel), pod("system", "authz-b", "w2", "10.0.0.2", sel), deleting}, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			err := WaitReadyPods(context.Background(), fake.NewClientset(c.pods...), "system", "app=authz", 2, 1500*time.Millisecond)
			if (err != nil) != c.wantErr {
				t.Fatalf("err %v, want error %t", err, c.wantErr)
			}
		})
	}
}
