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
			Endpoint string `json:"endpoint"`
		} `json:"roles"`
	}
	if err := yaml.Unmarshal(data, &values); err != nil {
		t.Fatal(err)
	}
	found := map[string]bool{}
	for _, role := range values.Roles {
		switch role.Endpoint {
		case "idp":
			found[role.Endpoint] = true
			if role.Name != IdPService || role.Port != IdPPort {
				t.Errorf("identity provider is %s:%d in the mock-services values, the contract says %s:%d",
					role.Name, role.Port, IdPService, IdPPort)
			}
		case "apprepo":
			found[role.Endpoint] = true
			if role.Name != AppRepoService {
				t.Errorf("app repository is %s in the mock-services values, the contract says %s", role.Name, AppRepoService)
			}
		}
	}
	for _, endpoint := range []string{"idp", "apprepo"} {
		if !found[endpoint] {
			t.Errorf("no roles entry has endpoint %s", endpoint)
		}
	}
}

// The defaults of the suite's hosts are the labels of settings.env, which make exports as GATEWAY_HOST_*.
func TestContractDefaultHostsMatchSettings(t *testing.T) {
	t.Parallel()
	data, err := os.ReadFile(settingsFile)
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadConfig(env(map[string]string{"GATEWAY_DOMAIN": "example.test"}))
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"SANDBOX_HOST_SERVICES=": cfg.Hosts.Services, "SANDBOX_HOST_WEB=": cfg.Hosts.Web,
		"SANDBOX_HOST_IDP=": cfg.Hosts.IdP, "SANDBOX_HOST_DOCS=": cfg.Hosts.Docs,
	}
	for _, line := range strings.Split(string(data), "\n") {
		for prefix, host := range want {
			if label, ok := strings.CutPrefix(line, prefix); ok {
				if host != label+".example.test" {
					t.Errorf("%s%s in settings.env, the suite's default host is %s", prefix, label, host)
				}
				delete(want, prefix)
			}
		}
	}
	for prefix := range want {
		t.Errorf("settings.env has no %s", strings.TrimSuffix(prefix, "="))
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
