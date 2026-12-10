package sandbox

import (
	"errors"
	"strings"
	"testing"
	"time"
)

func env(values map[string]string) func(string) string {
	return func(k string) string { return values[k] }
}

func TestLoadConfigFailsFastWithoutDomain(t *testing.T) {
	t.Parallel()
	_, err := LoadConfig(env(map[string]string{"GATEWAY_PORT": "8443"}))
	if !errors.Is(err, ErrNoDomain) {
		t.Fatalf("want ErrNoDomain, got %v", err)
	}
	if !strings.Contains(err.Error(), "GATEWAY_DOMAIN is not set") {
		t.Fatalf("message does not name GATEWAY_DOMAIN: %v", err)
	}
}

func TestLoadConfigDefaultsAndOverrides(t *testing.T) {
	t.Parallel()
	cfg, err := LoadConfig(env(map[string]string{
		"GATEWAY_DOMAIN":        "127.0.0.1.nip.io",
		"GATEWAY_PORT":          "8443",
		"GATEWAY_HOST_WEB":      "web.example.test",
		"GATEWAY_HOST_DOCS":     "manual.example.test",
		"GATEWAY_FALLBACK_ADDR": "127.0.0.1:8443",
		"E2E_KNOWN_FINDINGS":    "T-05, T-24",
		"E2E_CAPABILITIES":      "cilium-network-policy",
		"E2E_READY_TIMEOUT":     "30",
		"GATEWAY_CA_SECRET":     "cert-manager/sandbox-ca",
		"E2E_KUBE_CONTEXT":      "kind-gateway-sandbox",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Hosts.Services != "gateway.127.0.0.1.nip.io" || cfg.Hosts.Web != "web.example.test" ||
		cfg.Hosts.IdP != "id.127.0.0.1.nip.io" || cfg.Hosts.Docs != "manual.example.test" {
		t.Errorf("hosts: %+v", cfg.Hosts)
	}
	if cfg.IngressMode != ModeNodePort || cfg.ReadyTimeout != 30*time.Second {
		t.Errorf("mode %q timeout %s", cfg.IngressMode, cfg.ReadyTimeout)
	}
	if !cfg.KnownFindings["T-05"] || !cfg.KnownFindings["T-24"] || cfg.KnownFindings["T-10"] {
		t.Errorf("known findings: %v", cfg.KnownFindings)
	}
	if !cfg.HasCapability("cilium-network-policy") {
		t.Errorf("capabilities: %v", cfg.Capabilities)
	}
	if got := cfg.URL(cfg.Hosts.Services, "/x"); got != "https://gateway.127.0.0.1.nip.io:8443/x" {
		t.Errorf("URL: %s", got)
	}
	if got := cfg.WSURL(cfg.Hosts.Services, "/x"); got != "wss://gateway.127.0.0.1.nip.io:8443/x" {
		t.Errorf("WSURL: %s", got)
	}
	cfg.Port = 443
	if got := cfg.URL("a.test", "/"); got != "https://a.test/" {
		t.Errorf("URL on 443: %s", got)
	}
}

func TestLoadConfigRejectsBadValues(t *testing.T) {
	t.Parallel()
	_, err := LoadConfig(env(map[string]string{
		"GATEWAY_DOMAIN":     "example.test",
		"GATEWAY_PORT":       "http",
		"E2E_INGRESS_MODE":   "loadbalancer",
		"E2E_KNOWN_FINDINGS": "T-01,T-05",
		"GATEWAY_CA_SECRET":  "sandbox-ca",
	}))
	if err == nil {
		t.Fatal("want an error")
	}
	for _, want := range []string{"GATEWAY_PORT", "E2E_INGRESS_MODE", "T-01", "GATEWAY_CA_SECRET"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error does not mention %s: %v", want, err)
		}
	}
}

func TestLoadConfigRefusesTheCASecretOutsideKind(t *testing.T) {
	t.Parallel()
	for _, kubeContext := range []string{"", "aks-qa"} {
		_, err := LoadConfig(env(map[string]string{
			"GATEWAY_DOMAIN": "example.test", "GATEWAY_CA_SECRET": "cert-manager/ca", "E2E_KUBE_CONTEXT": kubeContext,
		}))
		if err == nil || !strings.Contains(err.Error(), "use GATEWAY_CA_FILE outside the kind sandbox") {
			t.Errorf("context %q: got %v", kubeContext, err)
		}
	}
}

func TestParseKnownFindingsAllowsOnlyTestsWithADocumentedFinding(t *testing.T) {
	t.Parallel()
	if _, err := ParseKnownFindings("T-05 T-10 T-15 T-17 T-22 T-24 T-28"); err != nil {
		t.Fatal(err)
	}
	_, err := ParseKnownFindings("T-36")
	if err == nil || !strings.Contains(err.Error(), "only T-05, T-10, T-15, T-17, T-22, T-24, T-28 may be listed") {
		t.Fatalf("got %v", err)
	}
}

func TestLoadConfigIdP(t *testing.T) {
	t.Parallel()
	base := map[string]string{"GATEWAY_DOMAIN": "example.test", "E2E_KUBE_CONTEXT": "kind-gateway-sandbox"}
	with := func(extra map[string]string) func(string) string {
		values := map[string]string{}
		for k, v := range base {
			values[k] = v
		}
		for k, v := range extra {
			values[k] = v
		}
		return env(values)
	}
	cfg, err := LoadConfig(with(nil))
	if err != nil || cfg.IdP != (IdPConfig{Issuer: "https://id.example.test"}) {
		t.Fatalf("defaults: %+v, %v", cfg.IdP, err)
	}
	set := map[string]string{
		"GATEWAY_IDP_ISSUER": "https://id.example.test:8443", "GATEWAY_IDP_SERVICE": "idp/zitadel",
		"GATEWAY_IDP_HEALTH_PATH": "/debug/healthz", "GATEWAY_IDP_CLIENTS_SECRET": "idp/clients",
		"GATEWAY_IDP_CLIENTS_FILE": "/tmp/clients.json",
	}
	cfg, err = LoadConfig(with(set))
	want := IdPConfig{
		Issuer: "https://id.example.test:8443", Service: "idp/zitadel", HealthPath: "/debug/healthz",
		ClientsSecret: "idp/clients", ClientsFile: "/tmp/clients.json",
	}
	if err != nil || cfg.IdP != want {
		t.Fatalf("overrides: %+v, %v", cfg.IdP, err)
	}
	for name, c := range map[string]struct {
		values map[string]string
		want   string
	}{
		"service not namespaced":   {map[string]string{"GATEWAY_IDP_SERVICE": "zitadel", "GATEWAY_IDP_HEALTH_PATH": "/healthz"}, "GATEWAY_IDP_SERVICE"},
		"service without health":   {map[string]string{"GATEWAY_IDP_SERVICE": "idp/zitadel"}, "GATEWAY_IDP_HEALTH_PATH"},
		"secret not namespaced":    {map[string]string{"GATEWAY_IDP_CLIENTS_SECRET": "clients"}, "GATEWAY_IDP_CLIENTS_SECRET"},
		"secret outside kind":      {map[string]string{"GATEWAY_IDP_CLIENTS_SECRET": "idp/clients", "E2E_KUBE_CONTEXT": "aks-qa"}, "use GATEWAY_IDP_CLIENTS_FILE outside the kind sandbox"},
		"secret without a context": {map[string]string{"GATEWAY_IDP_CLIENTS_SECRET": "idp/clients", "E2E_KUBE_CONTEXT": ""}, "use GATEWAY_IDP_CLIENTS_FILE outside the kind sandbox"},
	} {
		if _, err := LoadConfig(with(c.values)); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: want an error with %q, got %v", name, c.want, err)
		}
	}
}
