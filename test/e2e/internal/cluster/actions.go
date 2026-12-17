package cluster

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"slices"
	"strconv"
	"strings"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	policyv1 "k8s.io/api/policy/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes"
)

// ProbeImage runs the in-cluster probe pods (wget and nc only), pinned by digest.
const ProbeImage = "busybox:1.37.0@sha256:a7dbc319b1438115a207e11930dc4bb3e643dcb3ec0bdd694bb36cd8fad289ec"

const pollInterval = time.Second

// SetUnschedulable cordons (true) or uncordons (false) a node.
func SetUnschedulable(ctx context.Context, cs kubernetes.Interface, node string, unschedulable bool) error {
	patch := fmt.Sprintf(`{"spec":{"unschedulable":%t}}`, unschedulable)
	if _, err := cs.CoreV1().Nodes().Patch(ctx, node, types.MergePatchType, []byte(patch), metav1.PatchOptions{}); err != nil {
		return fmt.Errorf("setting unschedulable=%t on %s: %w", unschedulable, node, err)
	}
	return nil
}

// Drain cordons node and evicts its pods except DaemonSet and mirror pods through the Eviction API, retrying a
// PodDisruptionBudget block; it returns the evicted pods once they are gone. timeout bounds the whole drain, and on
// an error the returned pods are those it meant to evict. The caller uncordons, also after an error.
func Drain(ctx context.Context, cs kubernetes.Interface, node string, timeout time.Duration) ([]corev1.Pod, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	if err := SetUnschedulable(ctx, cs, node, true); err != nil {
		return nil, err
	}
	pods, err := cs.CoreV1().Pods("").List(ctx, metav1.ListOptions{FieldSelector: "spec.nodeName=" + node})
	if err != nil {
		return nil, fmt.Errorf("listing pods on %s: %w", node, err)
	}
	var evict []corev1.Pod
	for _, p := range pods.Items {
		if drainable(p) {
			evict = append(evict, p)
		}
	}
	for _, p := range evict {
		eviction := &policyv1.Eviction{ObjectMeta: metav1.ObjectMeta{Namespace: p.Namespace, Name: p.Name}}
		err := poll(ctx, timeout, "evicting "+p.Namespace+"/"+p.Name, func(ctx context.Context) (bool, string, error) {
			err := cs.CoreV1().Pods(p.Namespace).EvictV1(ctx, eviction)
			switch {
			case err == nil, apierrors.IsNotFound(err):
				return true, "", nil
			case apierrors.IsTooManyRequests(err):
				return false, "blocked by a PodDisruptionBudget: " + err.Error(), nil
			default:
				return false, "", fmt.Errorf("evict %s/%s: %w", p.Namespace, p.Name, err)
			}
		})
		if err != nil {
			return evict, err
		}
	}
	for _, p := range evict {
		if err := WaitPodGone(ctx, cs, p, timeout); err != nil {
			return evict, err
		}
	}
	return evict, nil
}

func drainable(p corev1.Pod) bool {
	if _, mirror := p.Annotations[corev1.MirrorPodAnnotationKey]; mirror {
		return false
	}
	if p.Status.Phase == corev1.PodSucceeded || p.Status.Phase == corev1.PodFailed {
		return false
	}
	for _, o := range p.OwnerReferences {
		if o.Kind == "DaemonSet" {
			return false
		}
	}
	return true
}

// DeletePod deletes a pod with its normal grace period.
func DeletePod(ctx context.Context, cs kubernetes.Interface, p corev1.Pod) error {
	err := cs.CoreV1().Pods(p.Namespace).Delete(ctx, p.Name, metav1.DeleteOptions{})
	if err != nil && !apierrors.IsNotFound(err) {
		return fmt.Errorf("deleting pod %s/%s: %w", p.Namespace, p.Name, err)
	}
	return nil
}

// WaitPodGone waits until the pod object (same UID) no longer exists.
func WaitPodGone(ctx context.Context, cs kubernetes.Interface, p corev1.Pod, timeout time.Duration) error {
	return poll(ctx, timeout, "pod "+p.Namespace+"/"+p.Name+" to go away", func(ctx context.Context) (bool, string, error) {
		cur, err := cs.CoreV1().Pods(p.Namespace).Get(ctx, p.Name, metav1.GetOptions{})
		if apierrors.IsNotFound(err) || (err == nil && cur.UID != p.UID) {
			return true, "", nil
		}
		if err != nil {
			return false, "", fmt.Errorf("get pod %s/%s: %w", p.Namespace, p.Name, err)
		}
		return false, "phase " + string(cur.Status.Phase), nil
	})
}

// WaitReadyPods waits until want pods in namespace that selector matches are Ready and none is being deleted. Unlike
// WaitRollout it reads the pods, so it cannot pass on a Deployment status written before a pod was deleted.
func WaitReadyPods(ctx context.Context, cs kubernetes.Interface, namespace, selector string, want int, timeout time.Duration) error {
	return poll(ctx, timeout, fmt.Sprintf("%d Ready pods %s in %s", want, selector, namespace), func(ctx context.Context) (bool, string, error) {
		pods, err := cs.CoreV1().Pods(namespace).List(ctx, metav1.ListOptions{LabelSelector: selector})
		if err != nil {
			return false, "", fmt.Errorf("listing pods %s in %s: %w", selector, namespace, err)
		}
		ready := 0
		for _, p := range pods.Items {
			if PodReady(p) {
				ready++
			}
		}
		return ready == want && len(pods.Items) == want, fmt.Sprintf("%d of %d pods Ready", ready, len(pods.Items)), nil
	})
}

// RestartDeployment triggers a rolling restart, as kubectl rollout restart does.
func RestartDeployment(ctx context.Context, cs kubernetes.Interface, namespace, name string) error {
	patch := fmt.Sprintf(`{"spec":{"template":{"metadata":{"annotations":{"kubectl.kubernetes.io/restartedAt":%q}}}}}`,
		time.Now().Format(time.RFC3339))
	if _, err := cs.AppsV1().Deployments(namespace).Patch(ctx, name, types.StrategicMergePatchType, []byte(patch), metav1.PatchOptions{}); err != nil {
		return fmt.Errorf("restarting deployment %s/%s: %w", namespace, name, err)
	}
	return nil
}

// ScaleDeployment sets the Deployment's replicas and waits until its rollout is done and no other pod of it is left,
// terminating ones included. It returns the replicas it had before.
func ScaleDeployment(ctx context.Context, cs kubernetes.Interface, namespace, name string, want int32, timeout time.Duration) (int32, error) {
	d, err := cs.AppsV1().Deployments(namespace).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return 0, fmt.Errorf("reading deployment %s/%s: %w", namespace, name, err)
	}
	before := replicas(*d)
	patch := fmt.Sprintf(`{"spec":{"replicas":%d}}`, want)
	if _, err := cs.AppsV1().Deployments(namespace).Patch(ctx, name, types.MergePatchType, []byte(patch), metav1.PatchOptions{}); err != nil {
		return before, fmt.Errorf("scaling deployment %s/%s to %d: %w", namespace, name, want, err)
	}
	if err := WaitRollout(ctx, cs, namespace, name, timeout); err != nil {
		return before, err
	}
	selector := metav1.FormatLabelSelector(d.Spec.Selector)
	return before, poll(ctx, timeout, fmt.Sprintf("pods of %s/%s down to %d", namespace, name, want), func(ctx context.Context) (bool, string, error) {
		pods, err := cs.CoreV1().Pods(namespace).List(ctx, metav1.ListOptions{LabelSelector: selector})
		if err != nil {
			return false, "", fmt.Errorf("listing pods of %s/%s: %w", namespace, name, err)
		}
		return len(pods.Items) == int(want), fmt.Sprintf("%d pods", len(pods.Items)), nil
	})
}

// DenyIngress black-holes the pods of the Deployment with a NetworkPolicy that admits no ingress: a CNI that enforces
// it drops the packets, so callers wait for their own timeouts instead of getting a refusal. AllowIngress removes it.
func DenyIngress(ctx context.Context, cs kubernetes.Interface, namespace, name string) error {
	d, err := cs.AppsV1().Deployments(namespace).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return fmt.Errorf("reading deployment %s/%s: %w", namespace, name, err)
	}
	policy := &networkingv1.NetworkPolicy{
		ObjectMeta: metav1.ObjectMeta{Name: denyIngressPolicy(name), Namespace: namespace},
		Spec: networkingv1.NetworkPolicySpec{
			PodSelector: *d.Spec.Selector,
			PolicyTypes: []networkingv1.PolicyType{networkingv1.PolicyTypeIngress},
		},
	}
	if _, err := cs.NetworkingV1().NetworkPolicies(namespace).Create(ctx, policy, metav1.CreateOptions{}); err != nil {
		return fmt.Errorf("denying ingress to %s/%s: %w", namespace, name, err)
	}
	return nil
}

// AllowIngress removes the policy of DenyIngress; a missing one is no error.
func AllowIngress(ctx context.Context, cs kubernetes.Interface, namespace, name string) error {
	err := cs.NetworkingV1().NetworkPolicies(namespace).Delete(ctx, denyIngressPolicy(name), metav1.DeleteOptions{})
	if err != nil && !apierrors.IsNotFound(err) {
		return fmt.Errorf("allowing ingress to %s/%s again: %w", namespace, name, err)
	}
	return nil
}

func denyIngressPolicy(deployment string) string { return "e2e-deny-ingress-" + deployment }

// WaitRollout waits until the Deployment has observed its spec and every
// replica is updated, Ready and available.
func WaitRollout(ctx context.Context, cs kubernetes.Interface, namespace, name string, timeout time.Duration) error {
	return poll(ctx, timeout, "rollout of "+namespace+"/"+name, func(ctx context.Context) (bool, string, error) {
		d, err := cs.AppsV1().Deployments(namespace).Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			return false, "", fmt.Errorf("reading deployment %s/%s: %w", namespace, name, err)
		}
		want := replicas(*d)
		s := d.Status
		done := s.ObservedGeneration >= d.Generation && s.UpdatedReplicas == want && s.ReadyReplicas == want &&
			s.AvailableReplicas == want && s.Replicas == want && s.UnavailableReplicas == 0
		return done, fmt.Sprintf("want %d, updated %d, ready %d, available %d, total %d",
			want, s.UpdatedReplicas, s.ReadyReplicas, s.AvailableReplicas, s.Replicas), nil
	})
}

// Restore undoes a node-level test: uncordon node (when set) and wait for every listed Deployment (namespace/name) to
// finish its rollout. It keeps going after an error so one failure does not leave the rest broken.
func Restore(ctx context.Context, cs kubernetes.Interface, node string, deployments []string, timeout time.Duration) error {
	var errs []error
	if node != "" {
		if err := SetUnschedulable(ctx, cs, node, false); err != nil {
			errs = append(errs, err)
		}
	}
	for _, d := range deployments {
		ns, name, ok := strings.Cut(d, "/")
		if !ok {
			errs = append(errs, fmt.Errorf("deployment %q is not namespace/name", d))
			continue
		}
		if err := WaitRollout(ctx, cs, ns, name, timeout); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// WaitSpread waits until every Deployment in namespace with at least two desired replicas has Ready pods on at least
// two workers, so that draining one worker leaves each a serving replica; with fewer than two workers there is
// nothing to wait for. On timeout the error names each Deployment that is not spread, with its Ready pods per node.
func WaitSpread(ctx context.Context, cs kubernetes.Interface, namespace string, timeout time.Duration) error {
	return poll(ctx, timeout, "Ready replicas of the Deployments in "+namespace+" on two workers",
		func(ctx context.Context) (bool, string, error) {
			unspread, err := unspreadDeployments(ctx, cs, namespace)
			return len(unspread) == 0, describeSpread(unspread), err
		})
}

// Rebalance waits for the rollout of every Deployment in namespace with at least two desired replicas, restarts each
// one whose Ready pods sit on a single worker, and waits until all are spread (WaitSpread). The restart spreads the
// replicas only when their pod spec asks for it (a topology spread constraint, or an anti-affinity that counts the
// new revision's pods only); nothing moves pods back after a drain. It returns the restarted Deployments as
// namespace/name.
func Rebalance(ctx context.Context, cs kubernetes.Interface, namespace string, timeout time.Duration) ([]string, error) {
	deployments, err := cs.AppsV1().Deployments(namespace).List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, fmt.Errorf("listing deployments in %s: %w", namespace, err)
	}
	for _, d := range deployments.Items {
		if replicas(d) >= 2 {
			if err := WaitRollout(ctx, cs, d.Namespace, d.Name, timeout); err != nil {
				return nil, err
			}
		}
	}
	unspread, err := unspreadDeployments(ctx, cs, namespace)
	if err != nil {
		return nil, err
	}
	var restarted []string
	for name := range unspread {
		if err := RestartDeployment(ctx, cs, namespace, name); err != nil {
			return restarted, err
		}
		restarted = append(restarted, namespace+"/"+name)
		if err := WaitRollout(ctx, cs, namespace, name, timeout); err != nil {
			return restarted, err
		}
	}
	slices.Sort(restarted)
	return restarted, WaitSpread(ctx, cs, namespace, timeout)
}

// unspreadDeployments maps each Deployment in namespace with at least two desired replicas whose Ready pods are on
// fewer than two workers to its Ready pods per node; it is empty with fewer than two workers.
func unspreadDeployments(ctx context.Context, cs kubernetes.Interface, namespace string) (map[string]map[string]int, error) {
	nodes, err := cs.CoreV1().Nodes().List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, fmt.Errorf("listing nodes: %w", err)
	}
	workers := map[string]bool{}
	for _, n := range nodes.Items {
		if _, cp := n.Labels[controlPlaneRole]; !cp {
			workers[n.Name] = true
		}
	}
	if len(workers) < 2 {
		return nil, nil
	}
	deployments, err := cs.AppsV1().Deployments(namespace).List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, fmt.Errorf("listing deployments in %s: %w", namespace, err)
	}
	out := map[string]map[string]int{}
	for _, d := range deployments.Items {
		if replicas(d) < 2 || d.Spec.Selector == nil {
			continue
		}
		pods, err := cs.CoreV1().Pods(namespace).List(ctx, metav1.ListOptions{LabelSelector: metav1.FormatLabelSelector(d.Spec.Selector)})
		if err != nil {
			return nil, fmt.Errorf("listing pods of deployment %s/%s: %w", namespace, d.Name, err)
		}
		perNode := map[string]int{}
		onWorkers := 0
		for _, p := range pods.Items {
			if !PodReady(p) {
				continue
			}
			if perNode[p.Spec.NodeName] == 0 && workers[p.Spec.NodeName] {
				onWorkers++
			}
			perNode[p.Spec.NodeName]++
		}
		if onWorkers < 2 {
			out[d.Name] = perNode
		}
	}
	return out, nil
}

func describeSpread(unspread map[string]map[string]int) string {
	parts := make([]string, 0, len(unspread))
	for name, perNode := range unspread {
		parts = append(parts, fmt.Sprintf("%s has Ready pods per node %v", name, perNode))
	}
	slices.Sort(parts)
	return strings.Join(parts, "; ")
}

func replicas(d appsv1.Deployment) int32 {
	if d.Spec.Replicas == nil {
		return 1
	}
	return *d.Spec.Replicas
}

// OwningDeployment returns namespace/name of the Deployment that owns pod
// through its ReplicaSet, or "" when it has none.
func OwningDeployment(ctx context.Context, cs kubernetes.Interface, p corev1.Pod) (string, error) {
	for _, o := range p.OwnerReferences {
		if o.Kind != "ReplicaSet" {
			continue
		}
		rs, err := cs.AppsV1().ReplicaSets(p.Namespace).Get(ctx, o.Name, metav1.GetOptions{})
		if err != nil {
			return "", fmt.Errorf("reading ReplicaSet %s/%s: %w", p.Namespace, o.Name, err)
		}
		for _, ro := range rs.OwnerReferences {
			if ro.Kind == "Deployment" {
				return p.Namespace + "/" + ro.Name, nil
			}
		}
	}
	return "", nil
}

// ProbePod describes a short-lived pod that runs one wget.
type ProbePod struct {
	Namespace string
	Node      string // "" lets the scheduler choose
	Labels    map[string]string
	URL       string
	Timeout   time.Duration // of the wget itself
}

// RunProbe runs a probe pod to completion and deletes it. It returns whether
// wget succeeded and its output.
func RunProbe(ctx context.Context, cs kubernetes.Interface, spec ProbePod) (bool, string, error) {
	container := corev1.Container{
		Name:    "probe",
		Image:   ProbeImage,
		Command: []string{"wget", "-q", "-T", probeSeconds(spec.Timeout), "-O", "-", spec.URL},
	}
	done, logs, err := runPod(ctx, cs, spec.Namespace, spec.Node, spec.Labels, []corev1.Container{container}, spec.Timeout)
	if err != nil {
		return false, "", err
	}
	return done.Status.Phase == corev1.PodSucceeded, logs[container.Name], nil
}

// ConnectProbe describes a short-lived pod that opens one TCP connection to each target and sends nothing.
type ConnectProbe struct {
	Namespace string
	Labels    map[string]string
	Targets   []string      // host:port
	Timeout   time.Duration // of each connect
}

// Connection is the outcome of one target of a ConnectProbe.
type Connection struct {
	Target string
	Open   bool   // the TCP handshake completed
	Output string // what the connect printed, such as "Connection timed out" for dropped packets
}

// RunConnectProbe runs a ConnectProbe to completion and deletes it. Each target has a container of its own, so every
// connect has its own exit code and none waits for another; the results are in the order of the targets.
func RunConnectProbe(ctx context.Context, cs kubernetes.Interface, spec ConnectProbe) ([]Connection, error) {
	if len(spec.Targets) == 0 {
		return nil, errors.New("connect probe without targets")
	}
	containers := make([]corev1.Container, 0, len(spec.Targets))
	for i, target := range spec.Targets {
		host, port, err := net.SplitHostPort(target)
		if err != nil {
			return nil, fmt.Errorf("connect probe target %q: %w", target, err)
		}
		containers = append(containers, corev1.Container{
			Name:    fmt.Sprintf("connect-%d", i),
			Image:   ProbeImage,
			Command: []string{"nc", "-v", "-z", "-w", probeSeconds(spec.Timeout), host, port},
		})
	}
	done, logs, err := runPod(ctx, cs, spec.Namespace, "", spec.Labels, containers, spec.Timeout)
	if err != nil {
		return nil, err
	}
	return connections(done, spec.Targets, logs)
}

// connections reads each container's exit code of a finished connect probe.
func connections(done *corev1.Pod, targets []string, logs map[string]string) ([]Connection, error) {
	exit := map[string]int32{}
	for _, s := range done.Status.ContainerStatuses {
		if s.State.Terminated != nil {
			exit[s.Name] = s.State.Terminated.ExitCode
		}
	}
	out := make([]Connection, 0, len(targets))
	for i, target := range targets {
		name := fmt.Sprintf("connect-%d", i)
		code, ok := exit[name]
		if !ok {
			return nil, fmt.Errorf("connect probe %s: container %s for %s has not terminated", done.Name, name, target)
		}
		out = append(out, Connection{Target: target, Open: code == 0, Output: strings.TrimSpace(logs[name])})
	}
	return out, nil
}

func probeSeconds(timeout time.Duration) string {
	secs := int(timeout / time.Second)
	if secs < 1 {
		secs = 5
	}
	return strconv.Itoa(secs)
}

// runPod runs a pod with containers until it succeeds or fails and deletes it. It returns the finished pod and each
// container's log.
func runPod(ctx context.Context, cs kubernetes.Interface, namespace, node string, podLabels map[string]string,
	containers []corev1.Container, timeout time.Duration,
) (*corev1.Pod, map[string]string, error) {
	labels := map[string]string{"app.kubernetes.io/part-of": "sandbox-suite"}
	for k, v := range podLabels {
		labels[k] = v
	}
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{GenerateName: "suite-probe-", Namespace: namespace, Labels: labels},
		Spec: corev1.PodSpec{
			RestartPolicy:                 corev1.RestartPolicyNever,
			TerminationGracePeriodSeconds: new(int64),
			Containers:                    containers,
		},
	}
	if node != "" {
		pod.Spec.NodeSelector = map[string]string{"kubernetes.io/hostname": node}
	}
	created, err := cs.CoreV1().Pods(namespace).Create(ctx, pod, metav1.CreateOptions{})
	if err != nil {
		return nil, nil, fmt.Errorf("creating probe pod: %w", err)
	}
	defer func() {
		cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer cancel()
		_ = cs.CoreV1().Pods(namespace).Delete(cleanupCtx, created.Name, metav1.DeleteOptions{GracePeriodSeconds: new(int64)})
	}()
	var done *corev1.Pod
	err = poll(ctx, 2*time.Minute+timeout, "probe pod "+created.Name, func(ctx context.Context) (bool, string, error) {
		p, err := cs.CoreV1().Pods(namespace).Get(ctx, created.Name, metav1.GetOptions{})
		if err != nil {
			return false, "", fmt.Errorf("get probe pod %s: %w", created.Name, err)
		}
		done = p
		return p.Status.Phase == corev1.PodSucceeded || p.Status.Phase == corev1.PodFailed, "phase " + string(p.Status.Phase), nil
	})
	if err != nil {
		return nil, nil, err
	}
	logs := map[string]string{}
	for _, c := range containers {
		logs[c.Name], _ = podLogs(ctx, cs, namespace, created.Name, c.Name)
	}
	return done, logs, nil
}

func podLogs(ctx context.Context, cs kubernetes.Interface, namespace, name, container string) (string, error) {
	stream, err := cs.CoreV1().Pods(namespace).GetLogs(name, &corev1.PodLogOptions{Container: container}).Stream(ctx)
	if err != nil {
		return "", fmt.Errorf("logs of %s/%s: %w", namespace, name, err)
	}
	defer stream.Close()
	b, err := io.ReadAll(io.LimitReader(stream, 64<<10))
	return string(b), err
}
