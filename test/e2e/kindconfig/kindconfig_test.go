// Package kindconfig checks the kind config that dev/sandbox/platform/kind renders for each worker count.
package kindconfig

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"

	"sigs.k8s.io/yaml"
)

const (
	chartDir       = "../../../dev/sandbox/platform/kind"
	pinnedHelm     = "../../../.tools/bin/helm"
	ciliumNetworks = "../../../dev/sandbox/cni/cilium/kind-networking.yaml"

	labelCNI     = "sandbox.unique.test/cni"
	labelPool    = "sandbox.unique.test/pool"
	labelIngress = "sandbox.unique.test/ingress"
)

type portMapping struct {
	ContainerPort int    `json:"containerPort"`
	HostPort      int    `json:"hostPort"`
	ListenAddress string `json:"listenAddress"`
	Protocol      string `json:"protocol"`
}

type node struct {
	Role              string            `json:"role"`
	Labels            map[string]string `json:"labels"`
	ExtraPortMappings []portMapping     `json:"extraPortMappings"`
}

type kindConfig struct {
	Kind       string         `json:"kind"`
	APIVersion string         `json:"apiVersion"`
	Name       string         `json:"name"`
	Networking map[string]any `json:"networking"`
	Nodes      []node         `json:"nodes"`
}

// helmTemplate renders the chart with the given extra helm arguments and returns the raw output.
func helmTemplate(t *testing.T, args ...string) (string, error) {
	t.Helper()
	// The pinned Helm only, never one from PATH: make test/unit installs it first.
	if _, err := os.Stat(pinnedHelm); err != nil {
		t.Fatalf("the pinned helm is missing (%v); run make tools/install", err)
	}
	full := append([]string{"template", "sandbox-kind", chartDir}, args...)
	out, err := exec.Command(pinnedHelm, full...).CombinedOutput()
	return string(out), err
}

func render(t *testing.T, args ...string) kindConfig {
	t.Helper()
	out, err := helmTemplate(t, args...)
	if err != nil {
		t.Fatalf("helm template %v failed: %v\n%s", args, err, out)
	}
	var cfg kindConfig
	if err := yaml.Unmarshal([]byte(out), &cfg); err != nil {
		t.Fatalf("rendered config is not one YAML document: %v\n%s", err, out)
	}
	return cfg
}

func TestWorkerCounts(t *testing.T) {
	t.Parallel()
	for _, workers := range []int{1, 2, 3, 4} {
		t.Run(fmt.Sprintf("%d workers", workers), func(t *testing.T) {
			t.Parallel()
			cfg := render(t,
				"--set", fmt.Sprintf("workers=%d", workers),
				"--set", "clusterName=gateway-sandbox",
				"--set", "cni=cilium",
				"-f", ciliumNetworks,
			)

			if cfg.Kind != "Cluster" || cfg.APIVersion != "kind.x-k8s.io/v1alpha4" {
				t.Errorf("unexpected kind/apiVersion: %s %s", cfg.Kind, cfg.APIVersion)
			}
			if cfg.Name != "gateway-sandbox" {
				t.Errorf("cluster name = %q, want gateway-sandbox", cfg.Name)
			}
			if len(cfg.Nodes) != workers+1 {
				t.Fatalf("got %d nodes, want %d (1 control-plane + %d workers)", len(cfg.Nodes), workers+1, workers)
			}
			if cfg.Nodes[0].Role != "control-plane" {
				t.Errorf("node 0 role = %q, want control-plane", cfg.Nodes[0].Role)
			}

			for i, n := range cfg.Nodes {
				if n.Labels[labelCNI] != "cilium" {
					t.Errorf("node %d: label %s = %q, want cilium", i, labelCNI, n.Labels[labelCNI])
				}
				if i == 0 {
					if _, ok := n.Labels[labelPool]; ok {
						t.Errorf("control-plane must not carry %s", labelPool)
					}
					if len(n.ExtraPortMappings) != 0 {
						t.Errorf("control-plane must not map host ports, got %v", n.ExtraPortMappings)
					}
					continue
				}
				if n.Role != "worker" {
					t.Errorf("node %d role = %q, want worker", i, n.Role)
				}
				wantPool := "apps"
				if i%2 == 1 {
					wantPool = "gateway"
				}
				if n.Labels[labelPool] != wantPool {
					t.Errorf("worker %d: pool = %q, want %q", i, n.Labels[labelPool], wantPool)
				}
				if i == 1 {
					checkWorkerOne(t, n)
					continue
				}
				if _, ok := n.Labels[labelIngress]; ok {
					t.Errorf("worker %d must not carry %s", i, labelIngress)
				}
				if len(n.ExtraPortMappings) != 0 {
					t.Errorf("worker %d must not map host ports, got %v", i, n.ExtraPortMappings)
				}
			}

			if got := cfg.Networking["disableDefaultCNI"]; got != true {
				t.Errorf("networking.disableDefaultCNI = %v, want true", got)
			}
			if got := cfg.Networking["kubeProxyMode"]; got != "none" {
				t.Errorf("networking.kubeProxyMode = %v, want none", got)
			}
		})
	}
}

func checkWorkerOne(t *testing.T, n node) {
	t.Helper()
	if n.Labels[labelIngress] != "true" {
		t.Errorf("worker 1: %s = %q, want true", labelIngress, n.Labels[labelIngress])
	}
	want := map[int]int{30443: 8443, 30100: 18100}
	if len(n.ExtraPortMappings) != len(want) {
		t.Fatalf("worker 1 has %d port mappings, want %d: %v", len(n.ExtraPortMappings), len(want), n.ExtraPortMappings)
	}
	for _, m := range n.ExtraPortMappings {
		host, ok := want[m.ContainerPort]
		if !ok || m.HostPort != host {
			t.Errorf("worker 1: unexpected mapping %d -> %d", m.ContainerPort, m.HostPort)
		}
		if m.Protocol != "TCP" || m.ListenAddress != "127.0.0.1" {
			t.Errorf("worker 1: mapping %d must be TCP on 127.0.0.1, got %s on %s", m.ContainerPort, m.Protocol, m.ListenAddress)
		}
	}
}

func TestHostPortsFollowValues(t *testing.T) {
	t.Parallel()
	cfg := render(t, "--set", "hostPort=9443", "--set", "metricsHostPort=19100")
	got := map[int]int{}
	for _, m := range cfg.Nodes[1].ExtraPortMappings {
		got[m.ContainerPort] = m.HostPort
	}
	if got[30443] != 9443 || got[30100] != 19100 {
		t.Errorf("mappings = %v, want 30443 -> 9443 and 30100 -> 19100", got)
	}
}

func TestNoNetworkingBlockWithoutCNIFile(t *testing.T) {
	t.Parallel()
	cfg := render(t, "--set", "workers=1")
	if len(cfg.Networking) != 0 {
		t.Errorf("networking = %v, want none without a CNI networking file", cfg.Networking)
	}
}

func TestWorkerCountOutOfRangeFails(t *testing.T) {
	t.Parallel()
	for _, workers := range []int{0, 5} {
		t.Run(fmt.Sprintf("%d workers", workers), func(t *testing.T) {
			t.Parallel()
			out, err := helmTemplate(t, "--set", fmt.Sprintf("workers=%d", workers))
			if err == nil {
				t.Fatalf("helm template accepted %d workers:\n%s", workers, out)
			}
			if !strings.Contains(out, "workers must be between 1 and 4") {
				t.Errorf("error does not explain the range:\n%s", out)
			}
		})
	}
}
