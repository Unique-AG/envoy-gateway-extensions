// Package cluster reads the topology the node-level tests need and performs their disruptive actions through client-
// go: cordon, drain, pod deletion, rollout restart, probe pods and the restore that undoes them.
package cluster

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	coordinationv1 "k8s.io/api/coordination/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/client-go/kubernetes"
)

const (
	// IngressLabel marks worker 1, which holds the host port mappings and is never disrupted.
	IngressLabel     = "sandbox.unique.test/ingress"
	controlPlaneRole = "node-role.kubernetes.io/control-plane"
	l2LeasePrefix    = "cilium-l2announce-"
	l2LeaseNamespace = "kube-system"
)

// Topology is what the node-level tests know about the cluster.
type Topology struct {
	Workers     []string     // worker node names, sorted
	Worker1     string       // the node labelled IngressLabel=true, "" when none
	GatewayPods []corev1.Pod // Ready gateway pods
}

// Discover lists the workers and the Ready gateway pods (selector in namespace).
func Discover(ctx context.Context, cs kubernetes.Interface, namespace, selector string) (Topology, error) {
	nodes, err := cs.CoreV1().Nodes().List(ctx, metav1.ListOptions{})
	if err != nil {
		return Topology{}, fmt.Errorf("listing nodes: %w", err)
	}
	var topo Topology
	for _, n := range nodes.Items {
		if _, cp := n.Labels[controlPlaneRole]; cp {
			continue
		}
		topo.Workers = append(topo.Workers, n.Name)
		if n.Labels[IngressLabel] == "true" {
			topo.Worker1 = n.Name
		}
	}
	slices.Sort(topo.Workers)
	pods, err := cs.CoreV1().Pods(namespace).List(ctx, metav1.ListOptions{LabelSelector: selector})
	if err != nil {
		return Topology{}, fmt.Errorf("listing gateway pods %s in %s: %w", selector, namespace, err)
	}
	for _, p := range pods.Items {
		if PodReady(p) {
			topo.GatewayPods = append(topo.GatewayPods, p)
		}
	}
	return topo, nil
}

// VerifySandbox returns an error unless kubeContext is kind-<name>, every node is a kind node of cluster <name>
// and one worker carries IngressLabel=true: the disruptive tests run only against the kind sandbox.
func VerifySandbox(ctx context.Context, cs kubernetes.Interface, kubeContext string) error {
	name, ok := strings.CutPrefix(kubeContext, "kind-")
	if !ok || name == "" {
		return fmt.Errorf("kube context %q is not a kind context: disruptive tests run only against the kind sandbox", kubeContext)
	}
	nodes, err := cs.CoreV1().Nodes().List(ctx, metav1.ListOptions{})
	if err != nil {
		return fmt.Errorf("listing nodes: %w", err)
	}
	ingress := 0
	for _, n := range nodes.Items {
		// kind sets kind://<provider>/<cluster>/<node> as the provider ID of every node.
		parts := strings.Split(strings.TrimPrefix(n.Spec.ProviderID, "kind://"), "/")
		if !strings.HasPrefix(n.Spec.ProviderID, "kind://") || len(parts) != 3 || parts[1] != name {
			return fmt.Errorf("node %s has provider ID %q, want kind://<provider>/%s/%s: context %q is not the kind sandbox",
				n.Name, n.Spec.ProviderID, name, n.Name, kubeContext)
		}
		if n.Labels[IngressLabel] == "true" {
			ingress++
		}
	}
	if len(nodes.Items) == 0 || ingress != 1 {
		return fmt.Errorf("want exactly one node labelled %s=true (worker 1, never disrupted), found %d of %d nodes",
			IngressLabel, ingress, len(nodes.Items))
	}
	return nil
}

// Repair undoes what a killed node-level run left behind: it uncordons every cordoned worker and waits for every
// Deployment's rollout. It returns the uncordoned workers. Call it only after VerifySandbox.
func Repair(ctx context.Context, cs kubernetes.Interface, timeout time.Duration) ([]string, error) {
	nodes, err := cs.CoreV1().Nodes().List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, fmt.Errorf("listing nodes: %w", err)
	}
	var uncordoned []string
	var errs []error
	for _, n := range nodes.Items {
		if _, cp := n.Labels[controlPlaneRole]; cp || !n.Spec.Unschedulable {
			continue
		}
		if err := SetUnschedulable(ctx, cs, n.Name, false); err != nil {
			errs = append(errs, err)
			continue
		}
		uncordoned = append(uncordoned, n.Name)
	}
	deployments, err := cs.AppsV1().Deployments("").List(ctx, metav1.ListOptions{})
	if err != nil {
		return uncordoned, errors.Join(append(errs, fmt.Errorf("listing deployments: %w", err))...)
	}
	for _, d := range deployments.Items {
		if err := WaitRollout(ctx, cs, d.Namespace, d.Name, timeout); err != nil {
			errs = append(errs, err)
		}
	}
	return uncordoned, errors.Join(errs...)
}

// NodeLevelSkip is the skip message when the sandbox is configured too small (workers and the gateway's desired
// replicas), "" otherwise. A missing Ready replica is no reason to skip: the tests fail on it.
func (t Topology) NodeLevelSkip(replicas int32) string {
	if len(t.Workers) >= 2 && replicas >= 2 {
		return ""
	}
	return fmt.Sprintf("node-level: needs ≥ 2 workers and ≥ 2 gateway replicas, found %d workers and %d replicas (the sandbox has two workers; set GATEWAY_REPLICAS)",
		len(t.Workers), replicas)
}

// PodsPerNode counts gateway pods per node.
func (t Topology) PodsPerNode() map[string]int {
	out := map[string]int{}
	for _, p := range t.GatewayPods {
		out[p.Spec.NodeName]++
	}
	return out
}

// GatewayPodByIP finds the gateway pod with ip.
func (t Topology) GatewayPodByIP(ip string) (corev1.Pod, bool) {
	return PodByIP(t.GatewayPods, ip)
}

// KillTargets are the gateway pods the tests may delete: only on workers other than worker 1 (never on the control
// plane), none when worker 1 is unknown.
func (t Topology) KillTargets() []corev1.Pod {
	if t.Worker1 == "" {
		return nil
	}
	var out []corev1.Pod
	for _, p := range t.GatewayPods {
		if p.Spec.NodeName != t.Worker1 && slices.Contains(t.Workers, p.Spec.NodeName) {
			out = append(out, p)
		}
	}
	return out
}

// DrainTarget picks a worker other than worker 1 that runs a gateway replica,
// preferring the one with the most backend pods.
func (t Topology) DrainTarget(backendPods []corev1.Pod) (string, error) {
	best, bestBackends := "", -1
	for _, p := range t.KillTargets() {
		node := p.Spec.NodeName
		n := 0
		for _, b := range backendPods {
			if b.Spec.NodeName == node {
				n++
			}
		}
		if n > bestBackends || (n == bestBackends && node < best) {
			best, bestBackends = node, n
		}
	}
	if best == "" {
		return "", fmt.Errorf("no worker other than worker 1 (%q) runs a gateway replica", t.Worker1)
	}
	return best, nil
}

// Disruptive checks the sandbox skips, keyed for CiliumL2Skip.
const (
	CheckSpreadTraffic  = "T-35 traffic"
	CheckRollingRestart = "T-36"
	CheckOtherReplica   = "T-37 other replica"
	CheckNodeDrain      = "T-38"
)

// CiliumL2Skip returns the skip message of a check the L2 announcement makes
// meaningless ("" for a check that runs): Local policy serves only from the
// L2 lease holder.
func CiliumL2Skip(check string) string {
	switch check {
	case CheckSpreadTraffic, CheckOtherReplica:
		return "cilium-l2: Local policy serves from the L2 lease holder's pod only"
	case CheckRollingRestart:
		return "cilium-l2: the L2 lease move drops 2 to 7 requests per restart, measured"
	case CheckNodeDrain:
		return "cilium-l2: draining the lease holder moves the lease and drops requests by design"
	}
	return ""
}

// L2LeaseHolder returns the node holding the Cilium L2 announcement lease of
// the LoadBalancer Service that selects the gateway pod gw.
func L2LeaseHolder(ctx context.Context, cs kubernetes.Interface, gw corev1.Pod) (string, error) {
	svcs, err := cs.CoreV1().Services(gw.Namespace).List(ctx, metav1.ListOptions{})
	if err != nil {
		return "", fmt.Errorf("listing Services in %s: %w", gw.Namespace, err)
	}
	var names []string
	for _, svc := range svcs.Items {
		if svc.Spec.Type == corev1.ServiceTypeLoadBalancer && len(svc.Spec.Selector) > 0 &&
			labels.SelectorFromSet(svc.Spec.Selector).Matches(labels.Set(gw.Labels)) {
			names = append(names, svc.Name)
		}
	}
	if len(names) != 1 {
		return "", fmt.Errorf("want one LoadBalancer Service in %s selecting pod %s, found %v", gw.Namespace, gw.Name, names)
	}
	// Cilium 1.20 names the lease <namespace>.<service>, older releases <namespace>-<service>.
	var lease *coordinationv1.Lease
	var name string
	for _, sep := range []string{".", "-"} {
		name = l2LeasePrefix + gw.Namespace + sep + names[0]
		lease, err = cs.CoordinationV1().Leases(l2LeaseNamespace).Get(ctx, name, metav1.GetOptions{})
		if !apierrors.IsNotFound(err) {
			break
		}
	}
	if err != nil {
		return "", fmt.Errorf("reading lease %s/%s: %w", l2LeaseNamespace, name, err)
	}
	if lease.Spec.HolderIdentity == nil || *lease.Spec.HolderIdentity == "" {
		return "", fmt.Errorf("lease %s/%s has no holder", l2LeaseNamespace, name)
	}
	return *lease.Spec.HolderIdentity, nil
}

// PodReady reports the Ready condition of a running pod.
func PodReady(p corev1.Pod) bool {
	if p.DeletionTimestamp != nil || p.Status.Phase != corev1.PodRunning {
		return false
	}
	for _, c := range p.Status.Conditions {
		if c.Type == corev1.PodReady {
			return c.Status == corev1.ConditionTrue
		}
	}
	return false
}

// PodByIP finds the pod with ip in pods.
func PodByIP(pods []corev1.Pod, ip string) (corev1.Pod, bool) {
	for _, p := range pods {
		for _, pip := range p.Status.PodIPs {
			if pip.IP == ip {
				return p, true
			}
		}
		if p.Status.PodIP == ip {
			return p, true
		}
	}
	return corev1.Pod{}, false
}

// ServicePods finds the Service name in any namespace, or namespace/name, and returns it with its Ready pods.
func ServicePods(ctx context.Context, cs kubernetes.Interface, name string) (corev1.Service, []corev1.Pod, error) {
	namespace := ""
	if ns, n, ok := strings.Cut(name, "/"); ok {
		namespace, name = ns, n
	}
	svcs, err := cs.CoreV1().Services(namespace).List(ctx, metav1.ListOptions{FieldSelector: "metadata.name=" + name})
	if err != nil {
		return corev1.Service{}, nil, fmt.Errorf("finding Service %s: %w", name, err)
	}
	if len(svcs.Items) != 1 {
		return corev1.Service{}, nil, fmt.Errorf("want one Service named %s, found %d", name, len(svcs.Items))
	}
	svc := svcs.Items[0]
	sel := metav1.FormatLabelSelector(&metav1.LabelSelector{MatchLabels: svc.Spec.Selector})
	pods, err := cs.CoreV1().Pods(svc.Namespace).List(ctx, metav1.ListOptions{LabelSelector: sel})
	if err != nil {
		return svc, nil, fmt.Errorf("listing pods of Service %s/%s: %w", svc.Namespace, name, err)
	}
	var ready []corev1.Pod
	for _, p := range pods.Items {
		if PodReady(p) {
			ready = append(ready, p)
		}
	}
	return svc, ready, nil
}

// ServicesSelecting names the Services in namespace whose selector matches a pod with podLabels, so a probe pod that
// borrows a workload's labels can be checked to receive none of its traffic.
func ServicesSelecting(ctx context.Context, cs kubernetes.Interface, namespace string, podLabels map[string]string) ([]string, error) {
	svcs, err := cs.CoreV1().Services(namespace).List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, fmt.Errorf("listing Services in %s: %w", namespace, err)
	}
	var names []string
	for _, svc := range svcs.Items {
		if len(svc.Spec.Selector) > 0 && labels.SelectorFromSet(svc.Spec.Selector).Matches(labels.Set(podLabels)) {
			names = append(names, svc.Name)
		}
	}
	slices.Sort(names)
	return names, nil
}

// poll calls check every pollInterval until it returns true, an error, or timeout.
func poll(ctx context.Context, timeout time.Duration, what string, check func(context.Context) (bool, string, error)) error {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	last := ""
	for {
		ok, state, err := check(ctx)
		if err != nil {
			return err
		}
		if ok {
			return nil
		}
		last = state
		select {
		case <-ctx.Done():
			return fmt.Errorf("%s: not done after %s: %s", what, timeout, last)
		case <-time.After(pollInterval):
		}
	}
}
