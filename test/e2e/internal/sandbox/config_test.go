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
	if cfg.Hosts.Services != "api.127.0.0.1.nip.io" || cfg.Hosts.Web != "web.example.test" ||
		cfg.Hosts.IdP != "id.127.0.0.1.nip.io" || cfg.Hosts.Docs != "manual.example.test" {
		t.Errorf("hosts: %+v", cfg.Hosts)
	}
	if cfg.ReadyTimeout != 30*time.Second {
		t.Errorf("timeout %s", cfg.ReadyTimeout)
	}
	if !cfg.KnownFindings["T-05"] || !cfg.KnownFindings["T-24"] || cfg.KnownFindings["T-10"] {
		t.Errorf("known findings: %v", cfg.KnownFindings)
	}
	if !cfg.HasCapability("cilium-network-policy") {
		t.Errorf("capabilities: %v", cfg.Capabilities)
	}
	if got := cfg.URL(cfg.Hosts.Services, "/x"); got != "https://api.127.0.0.1.nip.io:8443/x" {
		t.Errorf("URL: %s", got)
	}
	if got := cfg.WSURL(cfg.Hosts.Services, "/x"); got != "wss://api.127.0.0.1.nip.io:8443/x" {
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
		"E2E_KNOWN_FINDINGS": "T-01,T-05",
		"GATEWAY_CA_SECRET":  "sandbox-ca",
	}))
	if err == nil {
		t.Fatal("want an error")
	}
	for _, want := range []string{"GATEWAY_PORT", "T-01", "GATEWAY_CA_SECRET"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error does not mention %s: %v", want, err)
		}
	}
}

func TestLoadConfigRefusesTheCASecretOutsideKind(t *testing.T) {
	t.Parallel()
	for _, kubeContext := range []string{"", "managed-cluster"} {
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
	if _, err := ParseKnownFindings("T-05 T-10 T-15 T-17 T-22 T-24 T-28 T-43 T-45"); err != nil {
		t.Fatal(err)
	}
	_, err := ParseKnownFindings("T-36")
	if err == nil || !strings.Contains(err.Error(), "only T-05, T-10, T-15, T-17, T-22, T-24, T-28, T-43, T-45 may be listed") {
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
		"secret outside kind":      {map[string]string{"GATEWAY_IDP_CLIENTS_SECRET": "idp/clients", "E2E_KUBE_CONTEXT": "managed-cluster"}, "use GATEWAY_IDP_CLIENTS_FILE outside the kind sandbox"},
		"secret without a context": {map[string]string{"GATEWAY_IDP_CLIENTS_SECRET": "idp/clients", "E2E_KUBE_CONTEXT": ""}, "use GATEWAY_IDP_CLIENTS_FILE outside the kind sandbox"},
	} {
		if _, err := LoadConfig(with(c.values)); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: want an error with %q, got %v", name, c.want, err)
		}
	}
}

func TestLoadConfigSecurityMetrics(t *testing.T) {
	t.Parallel()
	base := map[string]string{"GATEWAY_DOMAIN": "example.test"}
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
	if err != nil || cfg.Security.OnPods() || !cfg.Security.Pattern.MatchString("unique_jwt_auth_security_warnings_total") {
		t.Fatalf("defaults: %+v, %v", cfg.Security, err)
	}
	cfg, err = LoadConfig(with(map[string]string{
		"GATEWAY_SECURITY_METRIC_PATTERN": "^ext_authz_denials_total$", "GATEWAY_SECURITY_METRIC_PODS": "system/app.kubernetes.io/name=envoy-gateway-ext-authz,app.kubernetes.io/instance=x",
		"GATEWAY_SECURITY_METRIC_PORT": "9090",
	}))
	if err != nil {
		t.Fatal(err)
	}
	sec := cfg.Security
	if !sec.OnPods() || sec.Namespace != "system" || sec.Selector != "app.kubernetes.io/name=envoy-gateway-ext-authz,app.kubernetes.io/instance=x" ||
		sec.Port != 9090 || sec.Path != "/metrics" || sec.Pattern.MatchString("ext_authz_denials_total_x") {
		t.Errorf("overrides: %+v", sec)
	}
	for name, c := range map[string]struct {
		values map[string]string
		want   string
	}{
		"pattern does not compile": {map[string]string{"GATEWAY_SECURITY_METRIC_PATTERN": "("}, "GATEWAY_SECURITY_METRIC_PATTERN"},
		"pods not namespaced":      {map[string]string{"GATEWAY_SECURITY_METRIC_PODS": "app=x", "GATEWAY_SECURITY_METRIC_PORT": "9090"}, "namespace/label-selector"},
		"pods without a port":      {map[string]string{"GATEWAY_SECURITY_METRIC_PODS": "system/app=x"}, "GATEWAY_SECURITY_METRIC_PORT"},
		"path without a slash":     {map[string]string{"GATEWAY_SECURITY_METRIC_PODS": "system/app=x", "GATEWAY_SECURITY_METRIC_PORT": "9090", "GATEWAY_SECURITY_METRIC_PATH": "metrics"}, "GATEWAY_SECURITY_METRIC_PATH"},
	} {
		if _, err := LoadConfig(with(c.values)); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: want an error with %q, got %v", name, c.want, err)
		}
	}
}

func TestLoadConfigTicketStore(t *testing.T) {
	t.Parallel()
	cfg, err := LoadConfig(env(map[string]string{"GATEWAY_DOMAIN": "example.test"}))
	if err != nil || cfg.TicketStore != (TicketStore{}) {
		t.Fatalf("unset: %+v, %v", cfg.TicketStore, err)
	}
	cfg, err = LoadConfig(env(map[string]string{
		"GATEWAY_DOMAIN": "example.test", "GATEWAY_TICKET_REDIS_TOPOLOGY": "cluster", "GATEWAY_TICKET_REDIS_PODS": "app.kubernetes.io/part-of=x",
	}))
	if err != nil || cfg.TicketStore != (TicketStore{Topology: TicketStoreCluster, Pods: "app.kubernetes.io/part-of=x"}) {
		t.Fatalf("set: %+v, %v", cfg.TicketStore, err)
	}
	for name, c := range map[string]struct {
		values map[string]string
		want   string
	}{
		"unknown topology":  {map[string]string{"GATEWAY_TICKET_REDIS_TOPOLOGY": "sentinel", "GATEWAY_TICKET_REDIS_PODS": "app=x"}, "is none of single, replication, cluster"},
		"topology, no pods": {map[string]string{"GATEWAY_TICKET_REDIS_TOPOLOGY": "replication"}, "needs GATEWAY_TICKET_REDIS_PODS"},
	} {
		c.values["GATEWAY_DOMAIN"] = "example.test"
		if _, err := LoadConfig(env(c.values)); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: want an error with %q, got %v", name, c.want, err)
		}
	}
}

func TestLoadConfigSoakDuration(t *testing.T) {
	t.Parallel()
	cfg, err := LoadConfig(env(map[string]string{"GATEWAY_DOMAIN": "example.test"}))
	if err != nil || cfg.SoakDuration != 0 {
		t.Fatalf("unset: %s, %v", cfg.SoakDuration, err)
	}
	for value, want := range map[string]time.Duration{"20m": 20 * time.Minute, "90": 90 * time.Second} {
		cfg, err := LoadConfig(env(map[string]string{"GATEWAY_DOMAIN": "example.test", "E2E_SOAK_DURATION": value}))
		if err != nil || cfg.SoakDuration != want {
			t.Errorf("%s: %s, %v", value, cfg.SoakDuration, err)
		}
	}
	if _, err := LoadConfig(env(map[string]string{"GATEWAY_DOMAIN": "example.test", "E2E_SOAK_DURATION": "long"})); err == nil || !strings.Contains(err.Error(), "E2E_SOAK_DURATION") {
		t.Errorf("want an error naming E2E_SOAK_DURATION, got %v", err)
	}
}

func TestLoadConfigRouteModes(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		env     map[string]string
		want    RouteModes
		wantErr string
	}{
		{name: "unset", env: map[string]string{}},
		{
			name: "annotation and parent",
			env:  map[string]string{"GATEWAY_ROUTE_MODE_ANNOTATION": " example.com/auth ", "GATEWAY_ROUTE_PARENT": "system/gateway"},
			want: RouteModes{Annotation: "example.com/auth", Parent: "system/gateway"},
		},
		{name: "parent without namespace", env: map[string]string{"GATEWAY_ROUTE_PARENT": "gateway"}, wantErr: "GATEWAY_ROUTE_PARENT"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			values := map[string]string{"GATEWAY_DOMAIN": "example.test"}
			for k, v := range c.env {
				values[k] = v
			}
			cfg, err := LoadConfig(env(values))
			if c.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), c.wantErr) {
					t.Fatalf("err %v, want %q", err, c.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if cfg.RouteModes != c.want {
				t.Fatalf("got %+v, want %+v", cfg.RouteModes, c.want)
			}
		})
	}
}

func TestLoadConfigAuthz(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		env     map[string]string
		want    AuthzConfig
		wantErr string
	}{
		{name: "unset", env: map[string]string{}},
		{name: "service", env: map[string]string{"GATEWAY_AUTHZ_SERVICE": " system/authz "}, want: AuthzConfig{Service: "system/authz"}},
		{name: "service without namespace", env: map[string]string{"GATEWAY_AUTHZ_SERVICE": "authz"}, wantErr: "GATEWAY_AUTHZ_SERVICE"},
		{
			name: "service and workload",
			env:  map[string]string{"GATEWAY_AUTHZ_SERVICE": "system/authz", "GATEWAY_AUTHZ_WORKLOAD": "system/authz-deployment"},
			want: AuthzConfig{Service: "system/authz", Workload: "system/authz-deployment"},
		},
		{name: "workload with a path", env: map[string]string{"GATEWAY_AUTHZ_WORKLOAD": "system/authz/x"}, wantErr: "GATEWAY_AUTHZ_WORKLOAD"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			values := map[string]string{"GATEWAY_DOMAIN": "example.test"}
			for k, v := range c.env {
				values[k] = v
			}
			cfg, err := LoadConfig(env(values))
			if c.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), c.wantErr) {
					t.Fatalf("err %v, want %q", err, c.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if cfg.Authz != c.want {
				t.Fatalf("got %+v, want %+v", cfg.Authz, c.want)
			}
		})
	}
}

func TestLoadConfigAPIKeyQueryStripped(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name, value, want, wantErr string
	}{
		{name: "unset"},
		{name: "true", value: " true ", want: "true"},
		{name: "false", value: "false", want: "false"},
		{name: "another word", value: "on", wantErr: "GATEWAY_API_KEY_QUERY_STRIPPED"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			cfg, err := LoadConfig(env(map[string]string{"GATEWAY_DOMAIN": "example.test", "GATEWAY_API_KEY_QUERY_STRIPPED": c.value}))
			if c.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), c.wantErr) {
					t.Fatalf("err %v, want %q", err, c.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if cfg.APIKeyQueryStripped != c.want {
				t.Fatalf("got %q, want %q", cfg.APIKeyQueryStripped, c.want)
			}
		})
	}
}

func TestLoadConfigSwitches(t *testing.T) {
	t.Parallel()
	switches := map[string]func(Config) bool{
		"GATEWAY_STRICT_IDENTITY": func(c Config) bool { return c.StrictIdentity },
		"GATEWAY_GRPC_ROUTES":     func(c Config) bool { return c.GRPCRoutes },
	}
	cases := []struct {
		name, value string
		want, err   bool
	}{
		{name: "unset"},
		{name: "true", value: "true", want: true},
		{name: "false", value: "false"},
		{name: "another word", value: "yes", err: true},
	}
	for variable, get := range switches {
		for _, c := range cases {
			t.Run(variable+" "+c.name, func(t *testing.T) {
				t.Parallel()
				cfg, err := LoadConfig(env(map[string]string{"GATEWAY_DOMAIN": "example.test", variable: c.value}))
				if c.err {
					if err == nil || !strings.Contains(err.Error(), variable) {
						t.Fatalf("err %v, want one naming %s", err, variable)
					}
					return
				}
				if err != nil {
					t.Fatal(err)
				}
				if get(cfg) != c.want {
					t.Fatalf("got %t, want %t", get(cfg), c.want)
				}
			})
		}
	}
}
