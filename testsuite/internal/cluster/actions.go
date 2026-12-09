package cluster

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	policyv1 "k8s.io/api/policy/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes"
)

// ProbeImage runs the in-cluster probe pods (wget only), pinned by digest.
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

// RestartDeployment triggers a rolling restart, as kubectl rollout restart does.
func RestartDeployment(ctx context.Context, cs kubernetes.Interface, namespace, name string) error {
	patch := fmt.Sprintf(`{"spec":{"template":{"metadata":{"annotations":{"kubectl.kubernetes.io/restartedAt":%q}}}}}`,
		time.Now().Format(time.RFC3339))
	if _, err := cs.AppsV1().Deployments(namespace).Patch(ctx, name, types.StrategicMergePatchType, []byte(patch), metav1.PatchOptions{}); err != nil {
		return fmt.Errorf("restarting deployment %s/%s: %w", namespace, name, err)
	}
	return nil
}

// WaitRollout waits until the Deployment has observed its spec and every
// replica is updated, Ready and available.
func WaitRollout(ctx context.Context, cs kubernetes.Interface, namespace, name string, timeout time.Duration) error {
	return poll(ctx, timeout, "rollout of "+namespace+"/"+name, func(ctx context.Context) (bool, string, error) {
		d, err := cs.AppsV1().Deployments(namespace).Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			return false, "", fmt.Errorf("reading deployment %s/%s: %w", namespace, name, err)
		}
		want := int32(1)
		if d.Spec.Replicas != nil {
			want = *d.Spec.Replicas
		}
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
	secs := int(spec.Timeout / time.Second)
	if secs < 1 {
		secs = 5
	}
	labels := map[string]string{"app.kubernetes.io/part-of": "sandbox-suite"}
	for k, v := range spec.Labels {
		labels[k] = v
	}
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{GenerateName: "suite-probe-", Namespace: spec.Namespace, Labels: labels},
		Spec: corev1.PodSpec{
			RestartPolicy:                 corev1.RestartPolicyNever,
			TerminationGracePeriodSeconds: new(int64),
			Containers: []corev1.Container{{
				Name:    "probe",
				Image:   ProbeImage,
				Command: []string{"wget", "-q", "-T", strconv.Itoa(secs), "-O", "-", spec.URL},
			}},
		},
	}
	if spec.Node != "" {
		pod.Spec.NodeSelector = map[string]string{"kubernetes.io/hostname": spec.Node}
	}
	created, err := cs.CoreV1().Pods(spec.Namespace).Create(ctx, pod, metav1.CreateOptions{})
	if err != nil {
		return false, "", fmt.Errorf("creating probe pod: %w", err)
	}
	defer func() {
		cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer cancel()
		_ = cs.CoreV1().Pods(spec.Namespace).Delete(cleanupCtx, created.Name, metav1.DeleteOptions{GracePeriodSeconds: new(int64)})
	}()
	var phase corev1.PodPhase
	err = poll(ctx, 2*time.Minute+spec.Timeout, "probe pod "+created.Name, func(ctx context.Context) (bool, string, error) {
		p, err := cs.CoreV1().Pods(spec.Namespace).Get(ctx, created.Name, metav1.GetOptions{})
		if err != nil {
			return false, "", fmt.Errorf("get probe pod %s: %w", created.Name, err)
		}
		phase = p.Status.Phase
		return phase == corev1.PodSucceeded || phase == corev1.PodFailed, "phase " + string(phase), nil
	})
	if err != nil {
		return false, "", err
	}
	logs, _ := podLogs(ctx, cs, spec.Namespace, created.Name)
	return phase == corev1.PodSucceeded, logs, nil
}

func podLogs(ctx context.Context, cs kubernetes.Interface, namespace, name string) (string, error) {
	stream, err := cs.CoreV1().Pods(namespace).GetLogs(name, &corev1.PodLogOptions{}).Stream(ctx)
	if err != nil {
		return "", fmt.Errorf("logs of %s/%s: %w", namespace, name, err)
	}
	defer stream.Close()
	b, err := io.ReadAll(io.LimitReader(stream, 64<<10))
	return string(b), err
}
