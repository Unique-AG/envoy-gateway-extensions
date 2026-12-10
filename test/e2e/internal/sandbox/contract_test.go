package sandbox

import (
	"os"
	"strings"
	"testing"

	"sigs.k8s.io/yaml"
)

// The suite names the mock identity provider and the Gateway namespace as constants (it runs without the repository's
// files against other clusters); this test keeps them equal to the files the sandbox deploys from.
const (
	mockRolesFile = "../../../../dev/sandbox/workloads/mock-services/values.yaml"
	settingsFile  = "../../../../dev/sandbox/config/settings.env"
)

func TestContractMatchesMockServices(t *testing.T) {
	t.Parallel()
	data, err := os.ReadFile(mockRolesFile)
	if err != nil {
		t.Fatal(err)
	}
	var values struct {
		Roles []struct {
			Name     string `json:"name"`
			Port     int    `json:"port"`
			Route    string `json:"route"`
			Endpoint string `json:"endpoint"`
		} `json:"roles"`
	}
	if err := yaml.Unmarshal(data, &values); err != nil {
		t.Fatal(err)
	}
	var found bool
	for _, role := range values.Roles {
		if role.Endpoint != "idp" {
			continue
		}
		found = true
		if role.Name != IdPService || role.Port != IdPPort {
			t.Errorf("identity provider is %s:%d in the mock-services values, the contract says %s:%d",
				role.Name, role.Port, IdPService, IdPPort)
		}
		cfg, err := LoadConfig(env(map[string]string{"GATEWAY_DOMAIN": "example.test"}))
		if err != nil {
			t.Fatal(err)
		}
		if want := role.Route + ".example.test"; cfg.Hosts.IdP != want {
			t.Errorf("default identity provider host is %s, the mock-services route says %s", cfg.Hosts.IdP, want)
		}
	}
	if !found {
		t.Fatal("no roles entry has endpoint idp")
	}
}

func TestContractGatewayNamespaceMatchesSettings(t *testing.T) {
	t.Parallel()
	data, err := os.ReadFile(settingsFile)
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(string(data), "\n") {
		ref, ok := strings.CutPrefix(line, "GATEWAY_REF=")
		if !ok {
			continue
		}
		if namespace, _, _ := strings.Cut(ref, "/"); namespace != GatewayNamespace {
			t.Fatalf("GATEWAY_REF %s is in namespace %s, the contract says %s", ref, namespace, GatewayNamespace)
		}
		return
	}
	t.Fatal("settings.env has no GATEWAY_REF")
}
