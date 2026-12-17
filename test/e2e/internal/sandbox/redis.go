package sandbox

import (
	"bytes"
	"slices"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/tools/remotecommand"
)

// Redis roles as ROLE answers them.
const (
	RedisPrimary = "master"
	RedisReplica = "slave"
)

// RedisNode is one pod of the ticket store and the role it answers with.
type RedisNode struct {
	Pod  corev1.Pod
	Role string
}

// TicketStoreNodes returns the running pods of GATEWAY_TICKET_REDIS_PODS with their roles. It skips the test, naming
// the input, unless GATEWAY_TICKET_REDIS_TOPOLOGY is topology.
func (e *Env) TicketStoreNodes(r *Recorder, topology string) []RedisNode {
	r.Helper()
	if got := e.Cfg.TicketStore.Topology; got != topology {
		r.Skipf("GATEWAY_TICKET_REDIS_TOPOLOGY is %q: this test needs a %s ticket store", got, topology)
	}
	pods, err := e.Kube(r).CoreV1().Pods(metav1.NamespaceAll).List(r.Context(), metav1.ListOptions{LabelSelector: e.Cfg.TicketStore.Pods})
	if err != nil {
		r.Fatalf("list the ticket store's pods %q: %v", e.Cfg.TicketStore.Pods, err)
	}
	var nodes []RedisNode
	for _, p := range pods.Items {
		if p.Status.Phase != corev1.PodRunning || p.DeletionTimestamp != nil {
			continue
		}
		role, _, _ := strings.Cut(e.RedisCLI(r, p, "role"), "\n")
		nodes = append(nodes, RedisNode{Pod: p, Role: strings.TrimSpace(role)})
	}
	if len(nodes) == 0 {
		r.Fatalf("no running pod matches GATEWAY_TICKET_REDIS_PODS %q", e.Cfg.TicketStore.Pods)
	}
	return nodes
}

// RedisCLI runs redis-cli with args in the pod, which authenticates it on its own (REDISCLI_AUTH), and returns the
// answer.
func (e *Env) RedisCLI(r *Recorder, pod corev1.Pod, args ...string) string {
	r.Helper()
	return e.Exec(r, pod, append([]string{"redis-cli"}, args...)...)
}

// RedisKeys returns the keys a node holds, as db/key, from the databases INFO keyspace lists.
func (e *Env) RedisKeys(r *Recorder, pod corev1.Pod) []string {
	r.Helper()
	var keys []string
	for _, db := range RedisKeyspaceDBs(RedisInfo(e.RedisCLI(r, pod, "info", "keyspace"))) {
		for _, k := range strings.Fields(e.RedisCLI(r, pod, "-n", db, "--scan")) {
			keys = append(keys, db+"/"+k)
		}
	}
	return keys
}

// RedisHas reports whether a node holds a key given as db/key.
func (e *Env) RedisHas(r *Recorder, pod corev1.Pod, key string) bool {
	r.Helper()
	db, k, _ := strings.Cut(key, "/")
	return strings.TrimSpace(e.RedisCLI(r, pod, "-n", db, "exists", k)) == "1"
}

// Exec runs command in the pod's first container and returns its standard output; a failure ends the test with the
// standard error.
func (e *Env) Exec(r *Recorder, pod corev1.Pod, command ...string) string {
	r.Helper()
	cs := e.Kube(r)
	req := cs.CoreV1().RESTClient().Post().Resource("pods").Namespace(pod.Namespace).Name(pod.Name).SubResource("exec").
		VersionedParams(&corev1.PodExecOptions{Container: pod.Spec.Containers[0].Name, Command: command, Stdout: true, Stderr: true}, scheme.ParameterCodec)
	exec, err := remotecommand.NewWebSocketExecutor(e.kubeREST, "GET", req.URL().String())
	if err != nil {
		r.Fatalf("exec in %s/%s: %v", pod.Namespace, pod.Name, err)
	}
	var stdout, stderr bytes.Buffer
	if err := exec.StreamWithContext(r.Context(), remotecommand.StreamOptions{Stdout: &stdout, Stderr: &stderr}); err != nil {
		r.Fatalf("exec %q in %s/%s: %v: %s", strings.Join(command, " "), pod.Namespace, pod.Name, err, Snippet(stderr.Bytes()))
	}
	return stdout.String()
}

// RedisInfo parses the key:value lines of an INFO or CLUSTER INFO answer.
func RedisInfo(out string) map[string]string {
	info := map[string]string{}
	for line := range strings.Lines(out) {
		k, v, ok := strings.Cut(strings.TrimSpace(line), ":")
		if ok && !strings.HasPrefix(k, "#") {
			info[k] = v
		}
	}
	return info
}

// RedisKeyspaceDBs returns the numbers of the databases an INFO keyspace answer lists, in order.
func RedisKeyspaceDBs(info map[string]string) []string {
	var dbs []string
	for k := range info {
		if n, ok := strings.CutPrefix(k, "db"); ok && n != "" {
			dbs = append(dbs, n)
		}
	}
	slices.Sort(dbs)
	return dbs
}

// NewKeys returns the keys of after that before lacks.
func NewKeys(before, after []string) []string {
	var added []string
	for _, k := range after {
		if !slices.Contains(before, k) {
			added = append(added, k)
		}
	}
	return added
}

// Eventually polls check every 200 ms until it holds or timeout passes, and reports whether it held.
func Eventually(r *Recorder, timeout time.Duration, check func() bool) bool {
	r.Helper()
	deadline := time.Now().Add(timeout)
	for {
		if check() {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		select {
		case <-r.Context().Done():
			return false
		case <-time.After(200 * time.Millisecond):
		}
	}
}
