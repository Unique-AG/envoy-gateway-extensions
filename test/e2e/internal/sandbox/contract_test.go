package sandbox

import (
	"os"
	"slices"
	"strings"
	"testing"

	"sigs.k8s.io/yaml"
)

// The suite names the mock identity provider and the Gateway namespace as constants (it runs without the repository's
// files against other clusters); this test keeps them equal to the files the sandbox deploys from.
const (
	settingsFile = "../../../../dev/sandbox/config/settings.env"
)

// The roles of the mock services come from the workloads' values and from the default identity provider module.
var mockRolesFiles = []string{
	"../../../../dev/sandbox/workloads/mock-services/values.yaml",
	"../../../../dev/sandbox/idps/mock/values.yaml",
}

func TestContractMatchesMockServices(t *testing.T) {
	t.Parallel()
	type role struct {
		Name     string `json:"name"`
		Port     int    `json:"port"`
		Endpoint string `json:"endpoint"`
	}
	roles := make([]role, 0, len(mockRolesFiles))
	for _, file := range mockRolesFiles {
		//nolint:gosec // G304: the paths are the constants above.
		data, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		var values struct {
			Roles []role `json:"roles"`
		}
		if err := yaml.Unmarshal(data, &values); err != nil {
			t.Fatal(err)
		}
		roles = append(roles, values.Roles...)
	}
	found := map[string]bool{}
	for _, role := range roles {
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
		"SANDBOX_HOST_EXTRA=": cfg.Hosts.Extra,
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

const (
	zitadelValuesFile = "../../../../dev/sandbox/idps/zitadel/values.yaml"
	mockIdPValuesFile = "../../../../dev/sandbox/idps/mock/values.yaml"
	mockIdPE2EEnvFile = "../../../../dev/sandbox/idps/mock/e2e.env"
	readmeFile        = "../../README.md"
)

func readValues(t *testing.T, file string, into any) {
	t.Helper()
	//nolint:gosec // G304: the paths are the constants above.
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if err := yaml.Unmarshal(data, into); err != nil {
		t.Fatalf("%s: %v", file, err)
	}
}

// The Zitadel module provisions the suite's machine users, the contract's organization and the project of the roles claim.
func TestContractMatchesTheZitadelIdentities(t *testing.T) {
	t.Parallel()
	var values struct {
		Roles []struct {
			ProjectID string `json:"projectID"`
		} `json:"roles"`
		Identities struct {
			Organization struct{ ID, Name, Domain string } `json:"organization"`
			MachineUsers []struct {
				ID    string   `json:"id"`
				Roles []string `json:"roles"`
			} `json:"machineUsers"`
		} `json:"identities"`
	}
	readValues(t, zitadelValuesFile, &values)
	org := values.Identities.Organization
	if org.ID != CompanyID || org.Name != CompanyName || org.Domain != CompanyDomain {
		t.Errorf("the Zitadel organization is %+v, the contract says %s, %s, %s", org, CompanyID, CompanyName, CompanyDomain)
	}
	provisioned := map[string][]string{}
	for _, u := range values.Identities.MachineUsers {
		provisioned[u.ID] = slices.Sorted(slices.Values(u.Roles))
	}
	for _, u := range MachineUsers {
		roles, ok := provisioned[u.ID]
		if !ok || !slices.Equal(roles, u.Roles) || !slices.IsSorted(u.Roles) {
			t.Errorf("machine user %s with roles %v: the Zitadel module provisions %v (found %t); MachineUsers keeps roles sorted", u.ID, u.Roles, roles, ok)
		}
		delete(provisioned, u.ID)
	}
	for id := range provisioned {
		t.Errorf("the Zitadel module provisions %s, which MachineUsers lacks", id)
	}
	for _, file := range []string{zitadelValuesFile, mockIdPValuesFile} {
		var v struct {
			Roles []struct {
				ProjectID string `json:"projectID"`
			} `json:"roles"`
		}
		readValues(t, file, &v)
		if len(v.Roles) != 1 || v.Roles[0].ProjectID != ProjectID {
			t.Errorf("%s: want one role with projectID %s, got %+v", file, ProjectID, v.Roles)
		}
	}
}

// The mock IdP module's e2e.env names the Service the mock-services values deploy it as.
func TestContractMockIdPServiceMatchesItsModule(t *testing.T) {
	t.Parallel()
	var values struct {
		Roles []struct{ Name, Namespace string } `json:"roles"`
	}
	readValues(t, mockIdPValuesFile, &values)
	data, err := os.ReadFile(mockIdPE2EEnvFile)
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadConfig(func(key string) string {
		if key == "GATEWAY_DOMAIN" {
			return "example.test"
		}
		for _, line := range strings.Split(string(data), "\n") {
			if v, ok := strings.CutPrefix(line, key+"="); ok {
				return v
			}
		}
		return ""
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(values.Roles) != 1 || cfg.IdP.Service != values.Roles[0].Namespace+"/"+IdPService || cfg.IdP.HealthPath != MockHealthPath {
		t.Errorf("mock e2e.env names %s %s, the module deploys %+v with health path %s", cfg.IdP.Service, cfg.IdP.HealthPath, values.Roles, MockHealthPath)
	}
	if !cfg.HasCapability(CapabilityMockIdP) {
		t.Errorf("mock e2e.env lacks the capability %s", CapabilityMockIdP)
	}
}

// The README's table of the tests that need the mock IdP lists exactly MockIdPOnly, in its order.
func TestReadmeListsTheMockIdPCases(t *testing.T) {
	t.Parallel()
	data, err := os.ReadFile(readmeFile)
	if err != nil {
		t.Fatal(err)
	}
	_, section, ok := strings.Cut(string(data), "\n## Tests that need the mock IdP\n")
	if !ok {
		t.Fatal("the README has no section \"Tests that need the mock IdP\"")
	}
	section, _, _ = strings.Cut(section, "\n## ")
	var got []MockIdPCase
	for _, line := range strings.Split(section, "\n") {
		cells := strings.Split(strings.Trim(line, "| "), " | ")
		if !strings.HasPrefix(line, "| ") || len(cells) != 2 || cells[0] == "Case" || strings.HasPrefix(cells[0], "---") {
			continue
		}
		got = append(got, MockIdPCase{Case: cells[0], Reason: cells[1]})
	}
	if !slices.Equal(got, MockIdPOnly) {
		t.Errorf("README table:\n%v\nMockIdPOnly:\n%v", got, MockIdPOnly)
	}
}
