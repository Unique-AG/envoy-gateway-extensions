// Package gatewaywide tests behaviour every route shares: probes, client IP,
// metrics and the network policy contract (T-23 to T-26).
package gatewaywide

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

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

// T-25: the route's status-code, latency and bandwidth series and a security counter rise after known requests.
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
		rises := make([]float64, len(families))
		securityRise := 0.0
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
			securityRise = max(securityRise, m.Rise(before[i], func(series string) bool {
				name, _ := sandbox.ParseSeries(series)
				return strings.Contains(name, "security")
			}))
		}
		r.Logf("largest rise seen by one replica: route series %v (status-code, latency, bandwidth), security series %v (of %d each)",
			rises, securityRise, requests)
		for f, family := range families {
			if rises[f] < 1 {
				r.Errorf("no %s series labelled %s rose after %d requests", family.name, sandbox.EchoApp, requests)
			}
		}
		if securityRise < 1 {
			r.Errorf("no security counter rose after %d malformed tokens", requests)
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
