// Package gatewaywide tests behaviour every route shares: probes, client IP,
// metrics, the network policy contracts and the cost of authentication (T-23 to T-26, T-41, T-46).
package gatewaywide

import (
	"fmt"
	"net"
	"net/http"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/util/intstr"

	"github.com/Unique-AG/envoy-gateway-extensions/test/e2e/internal/cluster"
	"github.com/Unique-AG/envoy-gateway-extensions/test/e2e/internal/sandbox"
)

// T-23: every probe route answers 200 without authentication.
func TestT23HealthProbes(t *testing.T) {
	env := sandbox.Get(t)
	env.Run(t, "T-23", func(r *sandbox.Recorder) {
		for _, path := range sandbox.ProbePaths {
			resp := env.MustDo(r, sandbox.Request{Host: env.Cfg.Hosts.Services, Path: path})
			if resp.Status != http.StatusOK {
				r.Errorf("%s: status %d, want 200", path, resp.Status)
			}
		}
	})
}

// T-24: a client-sent X-Forwarded-For never becomes the client IP the backend sees.
func TestT24ClientIP(t *testing.T) {
	env := sandbox.Get(t)
	env.Run(t, "T-24", func(r *sandbox.Recorder) {
		const spoofed = "203.0.113.66"
		h := sandbox.Bearer(env.ValidToken(r))
		h.Set("X-Forwarded-For", spoofed)
		h.Set("X-Real-IP", spoofed)
		echo := env.MustEcho(r, sandbox.Request{Host: env.Cfg.Hosts.Services, Path: sandbox.EchoPath + "/t24", Header: h})
		sandbox.ExpectClientIPNotSpoofed(r, echo, spoofed)
	})
}

// T-25: the route's status-code, latency and bandwidth series rise after known requests, and so does the counter of
// refused requests, read where the gateway module says it lives (GATEWAY_SECURITY_METRIC_*).
func TestT25Metrics(t *testing.T) {
	env := sandbox.Get(t)
	env.Run(t, "T-25", func(r *sandbox.Recorder) {
		if env.Cfg.MetricsURL == "" {
			r.Skipf("GATEWAY_METRICS_URL is not set: no gateway metrics endpoint to check")
		}
		const scrapers, requests = 16, 20
		// Counters live per replica; each scraper keeps one connection, so
		// with 16 of them at least one sits on a replica that served traffic.
		all := make([]*sandbox.MetricsScraper, 0, scrapers)
		before := make([]sandbox.Metrics, 0, scrapers)
		for range scrapers {
			s := sandbox.NewMetricsScraper(env.Cfg.MetricsURL)
			m, err := s.Scrape(r.Context())
			if err != nil {
				r.Fatalf("scraping %s: %v", env.Cfg.MetricsURL, err)
			}
			all, before = append(all, s), append(before, m)
		}
		// The refusals may be counted by pods of their own, which the suite reads through the API server.
		var security *sandbox.PodScraper
		var securityBefore sandbox.Metrics
		if sec := env.Cfg.Security; sec.OnPods() {
			security = sandbox.NewPodScraper(env.Kube(r), sec.Namespace, sec.Selector, sec.Port, sec.Path)
			m, err := security.Scrape(r.Context())
			if err != nil {
				r.Fatalf("scraping the security counter: %v", err)
			}
			securityBefore = m
		}
		token := env.ValidToken(r)
		fresh := env.FreshClient()
		for i := range requests {
			ok := env.MustDo(r, sandbox.Request{Host: env.Cfg.Hosts.Services, Path: sandbox.EchoPath + "/t25", Header: sandbox.Bearer(token), Client: fresh})
			bad := env.MustDo(r, sandbox.Request{Host: env.Cfg.Hosts.Services, Path: sandbox.EchoPath + "/t25", Header: sandbox.Bearer("not-a-jwt"), Client: fresh})
			if ok.Status != http.StatusOK || bad.Status < 400 {
				r.Fatalf("request %d: valid token %d, malformed token %d", i+1, ok.Status, bad.Status)
			}
		}
		// Each family of the route's series must rise on its own, named the way gateways commonly name them.
		families := []struct {
			name  string
			match func(name string, labels map[string]string) bool
		}{
			{"status-code", func(_ string, labels map[string]string) bool {
				for label := range labels {
					if strings.Contains(label, "code") || strings.Contains(label, "status") {
						return true
					}
				}
				return false
			}},
			{"latency", func(name string, _ map[string]string) bool {
				return strings.Contains(name, "latency") || strings.Contains(name, "duration") || strings.Contains(name, "_time")
			}},
			{"bandwidth", func(name string, _ map[string]string) bool {
				return strings.Contains(name, "bandwidth") || strings.Contains(name, "bytes")
			}},
		}
		isSecurity := func(series string) bool {
			name, _ := sandbox.ParseSeries(series)
			return env.Cfg.Security.Pattern.MatchString(name)
		}
		// A proxy may publish histograms only when it flushes its statistics, some seconds after the requests, so the
		// scrape repeats until every series has risen or the deadline passes.
		rises := make([]float64, len(families))
		securityRise := 0.0
		measure := func() {
			r.Helper()
			for i, s := range all {
				m, err := s.Scrape(r.Context())
				if err != nil {
					r.Fatalf("scraping again: %v", err)
				}
				for f, family := range families {
					rises[f] = max(rises[f], m.Rise(before[i], func(series string) bool {
						name, labels := sandbox.ParseSeries(series)
						return strings.Contains(series, sandbox.EchoApp) && !strings.Contains(series, sandbox.EchoV2App) && family.match(name, labels)
					}))
				}
				if security == nil {
					securityRise = max(securityRise, m.Rise(before[i], isSecurity))
				}
			}
			if security != nil {
				m, err := security.Scrape(r.Context())
				if err != nil {
					r.Fatalf("scraping the security counter again: %v", err)
				}
				securityRise = m.Rise(securityBefore, isSecurity)
			}
		}
		risen := func() bool {
			return securityRise >= 1 && !slices.ContainsFunc(rises, func(v float64) bool { return v < 1 })
		}
		deadline := time.Now().Add(30 * time.Second)
		for measure(); !risen() && time.Now().Before(deadline); measure() {
			select {
			case <-r.Context().Done():
				r.Fatalf("waiting for the series to rise: %v", r.Context().Err())
			case <-time.After(time.Second):
			}
		}
		r.Logf("largest rise seen by one replica: route series %v (status-code, latency, bandwidth), security series %v (of %d each)",
			rises, securityRise, requests)
		for f, family := range families {
			if rises[f] < 1 {
				r.Errorf("no %s series labelled %s rose after %d requests", family.name, sandbox.EchoApp, requests)
			}
		}
		if securityRise < 1 {
			r.Errorf("no security counter matching %q rose after %d malformed tokens", env.Cfg.Security.Pattern, requests)
		}
	})
}

// T-26: the backend admits a pod with the gateway label and refuses the same request from a pod without it.
func TestT26NetworkPolicyContract(t *testing.T) {
	env := sandbox.Get(t)
	env.Run(t, "T-26", func(r *sandbox.Recorder) {
		const capability = "cilium-network-policy"
		if !env.Cfg.HasCapability(capability) {
			r.Skipf("E2E_CAPABILITIES lacks %s: the CNI does not enforce the backend network policies", capability)
		}
		cs := env.Kube(r)
		resp := env.MustDo(r, sandbox.Request{Host: env.Cfg.Hosts.Services, Path: sandbox.EchoProbePath})
		if resp.Status != http.StatusOK {
			r.Errorf("through the gateway: %s answered %d, want 200", sandbox.EchoProbePath, resp.Status)
		}
		svc, _, err := cluster.ServicePods(r.Context(), cs, sandbox.EchoApp)
		if err != nil {
			r.Fatalf("%v", err)
		}
		if len(svc.Spec.Ports) == 0 {
			r.Fatalf("Service %s/%s has no ports", svc.Namespace, svc.Name)
		}
		target := fmt.Sprintf("http://%s.%s.svc.cluster.local:%d/probe", svc.Name, svc.Namespace, svc.Spec.Ports[0].Port)
		probe := func(namespace string, labels map[string]string) (bool, string) {
			ok, out, err := cluster.RunProbe(r.Context(), cs, cluster.ProbePod{Namespace: namespace, Labels: labels, URL: target, Timeout: 5 * time.Second})
			if err != nil {
				r.Fatalf("probe pod in %s for %s: %v", namespace, target, err)
			}
			return ok, out
		}
		// The contract label without app.kubernetes.io/instance, so no gateway Service selects the probe pod.
		if ok, out := probe(sandbox.GatewayNamespace, map[string]string{"app.kubernetes.io/name": "gateway"}); !ok {
			r.Fatalf("a pod with the gateway label in %s cannot reach %s, so a refusal would prove nothing: %s",
				sandbox.GatewayNamespace, target, sandbox.Snippet([]byte(out)))
		}
		if ok, out := probe(svc.Namespace, nil); ok {
			r.Errorf("a pod without the gateway label reached %s: %s", target, sandbox.Snippet([]byte(out)))
		}
	})
}

// T-46: the authorization service admits the gateway's proxies on its gRPC ports and no other pod on any of its ports.
// A stand-in for a proxy (its namespace and labels) must connect, so a refusal cannot be a broken probe, and every probe
// pod first reaches the API server's Service, so a refusal cannot be a pod without network.
func TestT46AuthzNetworkPolicy(t *testing.T) {
	env := sandbox.Get(t)
	env.Run(t, "T-46", func(r *sandbox.Recorder) {
		const capability = "cilium-network-policy"
		if !env.Cfg.HasCapability(capability) {
			r.Skipf("E2E_CAPABILITIES lacks %s: the CNI does not enforce network policies", capability)
		}
		if env.Cfg.Authz.Service == "" {
			r.Skipf("GATEWAY_AUTHZ_SERVICE is not set: the gateway module's e2e.env names the authorization service it calls, if any")
		}
		if env.Cfg.Workload == "" || env.Cfg.PodSelector == "" {
			r.Skipf("GATEWAY_WORKLOAD and GATEWAY_POD_SELECTOR are not set: the stand-in for a proxy takes the gateway pods' namespace and labels")
		}
		cs := env.Kube(r)
		ctx := r.Context()
		for _, c := range []struct {
			mode string
			req  sandbox.Request
		}{
			{"JWT", sandbox.Request{Host: env.Cfg.Hosts.Services, Path: sandbox.EchoPath + "/t46", Header: sandbox.Bearer(env.ValidToken(r))}},
			{"API-key", sandbox.Request{Host: env.Cfg.Hosts.Services, Path: sandbox.VersionedEchoPath + "/t46", Header: sandbox.APIKeyHeader(sandbox.APIKeyValid)}},
		} {
			resp := env.MustDo(r, c.req)
			if _, ok := resp.Echo(); resp.Status != http.StatusOK || !ok {
				r.Fatalf("%s request through the gateway: want 200 from the backend, got %d %s; the proxies do not get their answer from the service",
					c.mode, resp.Status, sandbox.Snippet(resp.Body))
			}
		}

		svc, pods, err := cluster.ServicePods(ctx, cs, env.Cfg.Authz.Service)
		if err != nil {
			r.Fatalf("%v", err)
		}
		if len(pods) == 0 || svc.Spec.ClusterIP == "" || svc.Spec.ClusterIP == corev1.ClusterIPNone {
			r.Fatalf("Service %s needs a ClusterIP and Ready pods, has ClusterIP %q and %d Ready pods", env.Cfg.Authz.Service, svc.Spec.ClusterIP, len(pods))
		}
		api, err := cs.CoreV1().Services(metav1.NamespaceDefault).Get(ctx, "kubernetes", metav1.GetOptions{})
		if err != nil || len(api.Spec.Ports) == 0 {
			r.Fatalf("the API server's Service default/kubernetes, the reachability check of every probe pod: %v", err)
		}
		control := net.JoinHostPort(api.Spec.ClusterIP, strconv.Itoa(int(api.Spec.Ports[0].Port)))
		targets := []string{control}
		grpcPorts := 0
		for _, p := range svc.Spec.Ports {
			targets = append(targets, net.JoinHostPort(svc.Spec.ClusterIP, strconv.Itoa(int(p.Port))))
			if grpcPort(p) {
				grpcPorts++
				continue
			}
			// The port listens, so a refusal on it is the policy's: the API server's pod proxy reads it from the node.
			if !strings.Contains(p.Name, "metrics") {
				r.Logf("port %s (%d): no positive control, only the refusals are checked", p.Name, p.Port)
				continue
			}
			port := podPort(p, pods[0])
			if _, err := cs.CoreV1().Pods(svc.Namespace).ProxyGet("http", pods[0].Name, port, "/metrics", nil).DoRaw(ctx); err != nil {
				r.Fatalf("port %s of pod %s/%s does not answer /metrics through the API server's pod proxy, so a refusal would prove nothing: %v",
					port, svc.Namespace, pods[0].Name, err)
			}
		}
		if grpcPorts == 0 {
			r.Fatalf("Service %s has no gRPC port (appProtocol kubernetes.io/h2c or grpc, or a name grpc or grpc-*)", env.Cfg.Authz.Service)
		}

		proxyNamespace, _, _ := sandbox.SplitNamespaced(env.Cfg.Workload)
		proxyLabels, err := labels.ConvertSelectorToLabelsMap(env.Cfg.PodSelector)
		if err != nil {
			r.Fatalf("GATEWAY_POD_SELECTOR %q must list label=value pairs for the stand-in for a proxy: %v", env.Cfg.PodSelector, err)
		}
		echo, _, err := cluster.ServicePods(ctx, cs, sandbox.EchoApp)
		if err != nil {
			r.Fatalf("%v", err)
		}
		sources := []struct {
			name, namespace string
			labels          map[string]string
			admitted        bool
		}{
			{"a pod with the gateway pods' labels in " + proxyNamespace, proxyNamespace, proxyLabels, true},
			{"a pod without labels in " + proxyNamespace, proxyNamespace, nil, false},
			{"a pod with the gateway pods' labels in " + echo.Namespace, echo.Namespace, proxyLabels, false},
		}
		for _, src := range sources {
			if src.labels != nil {
				used, err := cluster.ServicesSelecting(ctx, cs, src.namespace, src.labels)
				if err != nil {
					r.Fatalf("%v", err)
				}
				if len(used) > 0 {
					r.Fatalf("%s would receive the traffic of the Services %v; the gateway pods need a label no Service selects", src.name, used)
				}
			}
			conns, err := cluster.RunConnectProbe(ctx, cs, cluster.ConnectProbe{Namespace: src.namespace, Labels: src.labels, Targets: targets, Timeout: 5 * time.Second})
			if err != nil {
				r.Fatalf("probe pod, %s: %v", src.name, err)
			}
			if !conns[0].Open {
				r.Fatalf("%s cannot reach the API server's Service %s, so a refusal would prove nothing: %s", src.name, control, conns[0].Output)
			}
			for i, p := range svc.Spec.Ports {
				conn := conns[i+1]
				r.Logf("%s → port %s (%d): open %t %s", src.name, p.Name, p.Port, conn.Open, conn.Output)
				switch {
				case src.admitted && grpcPort(p) && !conn.Open:
					r.Fatalf("%s cannot reach gRPC port %s, which the proxies call, so a refusal would prove nothing: %s", src.name, p.Name, conn.Output)
				case !src.admitted && conn.Open:
					r.Errorf("%s reached port %s (%d) of %s", src.name, p.Name, p.Port, env.Cfg.Authz.Service)
				}
			}
		}
	})
}

// grpcPort reports whether a Service port carries gRPC: by its appProtocol, or by the name prefix where none is set.
func grpcPort(p corev1.ServicePort) bool {
	if p.AppProtocol != nil {
		return *p.AppProtocol == "kubernetes.io/h2c" || *p.AppProtocol == "grpc"
	}
	return p.Name == "grpc" || strings.HasPrefix(p.Name, "grpc-")
}

// podPort resolves the container port behind a Service port on pod, a named target port included.
func podPort(p corev1.ServicePort, pod corev1.Pod) string {
	switch {
	case p.TargetPort.Type == intstr.Int && p.TargetPort.IntVal != 0:
		return strconv.Itoa(int(p.TargetPort.IntVal))
	case p.TargetPort.Type == intstr.String:
		for _, c := range pod.Spec.Containers {
			for _, cp := range c.Ports {
				if cp.Name == p.TargetPort.StrVal {
					return strconv.Itoa(int(cp.ContainerPort))
				}
			}
		}
	}
	return strconv.Itoa(int(p.Port))
}

// T-41: what the authentication costs. The same backend is called through its JWT route and through a route without
// authentication, with one request mix (GET and a 1 KiB POST), alternating so drift hits both alike. The numbers are
// relative to this host and say nothing about production rates; only failed requests fail the test. With two gateways
// side by side each is measured through its own address.
func TestT41AuthenticationLatency(t *testing.T) {
	env := sandbox.Get(t)
	env.Run(t, "T-41", func(r *sandbox.Recorder) {
		const warmup, samples = 200, 2000
		type gateway struct {
			name   string
			client *http.Client
		}
		gateways := []gateway{{"default", env.Client()}}
		if env.Cfg.HasCapability(sandbox.CapabilityCoexistence) {
			dial := func(addr string) *http.Client {
				return sandbox.NewHTTPClient(sandbox.DialPath{Kind: sandbox.PathAddr, Addr: addr}, env.Roots, true)
			}
			gateways = []gateway{{"primary", dial(env.Cfg.Coexistence.PrimaryAddr)}, {"secondary", dial(env.Cfg.Coexistence.SecondaryAddr)}}
		}
		token := env.ValidToken(r)
		routes := []struct {
			name, path string
			header     http.Header
		}{
			{"jwt", sandbox.EchoPath + "/t41", sandbox.Bearer(token)},
			{"no-auth", sandbox.ScopedEchoPath, nil},
		}
		body := `{"t41":"` + strings.Repeat("x", 1000) + `"}`
		measure := func(g gateway, route int, i int) (time.Duration, error) {
			req := sandbox.Request{Host: env.Cfg.Hosts.Services, Path: routes[route].path, Header: routes[route].header, Client: g.client}
			if i%2 == 1 {
				req.Method, req.Body = http.MethodPost, strings.NewReader(body)
				req.Header = routes[route].header.Clone()
				if req.Header == nil {
					req.Header = http.Header{}
				}
				req.Header.Set("Content-Type", "application/json")
			}
			start := time.Now()
			resp, err := env.Do(r.Context(), req)
			elapsed := time.Since(start)
			switch {
			case err != nil:
				return 0, err
			case resp.Status != http.StatusOK:
				return 0, fmt.Errorf("status %d %s", resp.Status, sandbox.Snippet(resp.Body))
			}
			return elapsed, nil
		}
		results := map[string]sandbox.Latencies{}
		for _, g := range gateways {
			for i := range warmup {
				for route := range routes {
					if _, err := measure(g, route, i); err != nil {
						r.Fatalf("%s gateway, %s route, warm-up request %d: %v", g.name, routes[route].name, i+1, err)
					}
				}
			}
			for i := range samples {
				for route := range routes {
					d, err := measure(g, route, i)
					if err != nil {
						r.Errorf("%s gateway, %s route, request %d: %v", g.name, routes[route].name, i+1, err)
						continue
					}
					key := g.name + "/" + routes[route].name
					results[key] = append(results[key], d)
				}
			}
		}
		r.Logf("host: %s/%s, %d CPUs for the test binary; %d warm-up and %d measured pairs per gateway, GET and 1 KiB POST alternating",
			runtime.GOOS, runtime.GOARCH, runtime.NumCPU(), warmup, samples)
		for _, g := range gateways {
			jwt, open := results[g.name+"/jwt"], results[g.name+"/no-auth"]
			r.Logf("%-9s jwt     %s", g.name, jwt.Summary())
			r.Logf("%-9s no-auth %s", g.name, open.Summary())
			r.Logf("%-9s cost of authentication: p50 %+.2f ms, p99 %+.2f ms", g.name,
				float64(jwt.Percentile(50)-open.Percentile(50))/float64(time.Millisecond),
				float64(jwt.Percentile(99)-open.Percentile(99))/float64(time.Millisecond))
		}
	})
}
