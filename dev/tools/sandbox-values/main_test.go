package main

import (
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// Flow-style entries keep the YAML free of indentation that the tab rule of editorconfig would reject in a raw string.
const rolesYAML = "roles:\n" +
	"- {name: api-key-validator, namespace: apps, port: 8088, endpoint: apiKeyValidator}\n" +
	"- {name: redis-replication-master, namespace: cache, port: 6379, endpoint: ticketRedis}\n" +
	"- {name: other, namespace: apps, port: 1}\n"

// idpYAML is an identity provider module's values file; browser sign-in is off, as for the mock.
const idpYAML = "browserSignIn: false\n" +
	"roles:\n" +
	"- {name: zitadel, namespace: system, port: 8080, endpoint: idp, projectID: \"000000000000000001\"}\n"

const chartYAML = "gateway:\n" +
	"  listeners:\n" +
	"  - {name: https-web, hostFrom: web, secretName: web-gateway-tls}\n" +
	"  - {name: https-root, host: \"\", secretName: root-gateway-tls}\n"

// testEnv is the host settings of settings.env, except for the overrides.
func testEnv(overrides map[string]string) func(string) string {
	env := map[string]string{
		"SANDBOX_DOMAIN": "example.test", "SANDBOX_HOST_SERVICES": "api", "SANDBOX_HOST_WEB": "app", "SANDBOX_HOST_IDP": "id", "SANDBOX_HOST_DOCS": "docs",
		"SANDBOX_HOST_GRAFANA": "grafana", "LB_IP": "172.30.255.200", "LB_IP_ALT": "172.30.255.201", "TICKET_REDIS": "single",
	}
	for k, v := range overrides {
		env[k] = v
	}
	return func(key string) string { return env[key] }
}

func testFiles() files {
	return files{roles: [][]byte{[]byte(rolesYAML)}, idp: []byte(idpYAML), listeners: []byte(chartYAML)}
}

func TestBuild(t *testing.T) {
	t.Parallel()
	v, err := build("system/main-gateway", "cert-manager/sandbox-ca", testEnv(map[string]string{"SANDBOX_HOST_WEB": "web1"}), testFiles(), 8443)
	if err != nil {
		t.Fatal(err)
	}
	out, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"gateway":{"name":"main-gateway","namespace":"system"},` +
		`"ca":{"namespace":"cert-manager","secretName":"sandbox-ca"},` +
		`"hosts":{"services":"api","web":"web1","idp":"id","docs":"docs","grafana":"grafana"},` +
		`"idp":{"name":"zitadel","namespace":"system","port":8080,"projectID":"000000000000000001","issuer":"https://id.example.test"},` +
		`"apiKeyValidator":{"name":"api-key-validator","namespace":"apps","port":8088},` +
		`"ticketRedis":{"name":"redis-replication-master","namespace":"cache","port":6379,"topology":"single"},` +
		`"browserOrigins":[],` +
		`"listeners":[{"host":"web1","secretName":"web-gateway-tls"},{"host":"","secretName":"root-gateway-tls"}],` +
		`"loadBalancerIPs":["172.30.255.200","172.30.255.201"]}`
	if string(out) != want {
		t.Fatalf("build:\n got %s\nwant %s", out, want)
	}
}

// A cluster's nodes are the pod names its StatefulSet announces behind the headless Service; the other topologies name
// the primary-following Service only.
func TestBuildTicketStore(t *testing.T) {
	t.Parallel()
	in := testFiles()
	in.roles = [][]byte{[]byte(strings.Replace(rolesYAML, "endpoint: ticketRedis}", "endpoint: ticketRedis, clusterName: redis-cluster, clusterSize: 3}", 1))}
	for _, topology := range []string{"single", "replication", "cluster"} {
		t.Run(topology, func(t *testing.T) {
			t.Parallel()
			v, err := build("system/g", "cert-manager/ca", testEnv(map[string]string{"TICKET_REDIS": topology}), in, 443)
			if err != nil {
				t.Fatal(err)
			}
			r := v.TicketRedis
			var want []string
			if topology == "cluster" {
				for i := range 3 {
					want = append(want, "redis-cluster-"+strconv.Itoa(i)+".redis-cluster-headless.cache.svc.cluster.local:6379")
				}
			}
			if r.Topology != topology || r.Name != "redis-replication-master" || r.ClusterName != "redis-cluster" || !slices.Equal(r.Nodes, want) {
				t.Errorf("ticketRedis %+v, want topology %s and nodes %v", r, topology, want)
			}
		})
	}
}

func TestBuildBrowserSignIn(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name       string
		port       int
		wantIssuer string
		wantOrigin []string
	}{
		{name: "port in the issuer and origin", port: 8443, wantIssuer: "https://id.example.test:8443", wantOrigin: []string{"https://app.example.test:8443"}},
		{name: "default port stays out", port: 443, wantIssuer: "https://id.example.test", wantOrigin: []string{"https://app.example.test"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			in := testFiles()
			in.idp = []byte("browserSignIn: true\n" + strings.TrimPrefix(idpYAML, "browserSignIn: false\n"))
			v, err := build("system/g", "cert-manager/ca", testEnv(nil), in, tt.port)
			if err != nil {
				t.Fatal(err)
			}
			if v.IdP.Issuer != tt.wantIssuer || strings.Join(v.BrowserOrigins, ",") != strings.Join(tt.wantOrigin, ",") {
				t.Fatalf("issuer %q, origins %v; want %q, %v", v.IdP.Issuer, v.BrowserOrigins, tt.wantIssuer, tt.wantOrigin)
			}
		})
	}
}

// Without browser sign-in the issuer is the host name alone, whatever port the gateway listens on.
func TestBuildNoBrowserSignInIgnoresPort(t *testing.T) {
	t.Parallel()
	v, err := build("system/g", "cert-manager/ca", testEnv(nil), testFiles(), 8443)
	if err != nil {
		t.Fatal(err)
	}
	if v.IdP.Issuer != "https://id.example.test" || len(v.BrowserOrigins) != 0 {
		t.Fatalf("issuer %q, origins %v", v.IdP.Issuer, v.BrowserOrigins)
	}
}

func TestBuildErrors(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		gateway string
		ca      string
		env     map[string]string
		roles   string
		idp     string
		chart   string
		port    int
		want    string
	}{
		{name: "gateway without namespace", gateway: "sandbox-gateway", want: "GATEWAY_REF"},
		{name: "gateway with empty name", gateway: "system/", want: "GATEWAY_REF"},
		{name: "ca with a third part", ca: "cert-manager/a/b", want: "SANDBOX_CA_SECRET"},
		{name: "unknown endpoint", roles: "roles: [{name: x, namespace: a, port: 1, endpoint: nope}]", want: `endpoint "nope"`},
		{
			name:  "duplicate endpoint",
			roles: "roles: [{name: x, namespace: a, port: 1, endpoint: apiKeyValidator}, {name: y, namespace: a, port: 1, endpoint: apiKeyValidator}]",
			want:  "more than one entry",
		},
		{name: "endpoint in two files", roles: "roles: [{name: x, namespace: a, port: 1, endpoint: idp, projectID: p}]", want: "more than one entry"},
		{name: "missing endpoint", roles: "roles: [{name: x, namespace: a, port: 1, endpoint: apiKeyValidator}]", want: "no entry has endpoint ticketRedis"},
		{name: "no idp endpoint", idp: "browserSignIn: false", want: "no entry has endpoint idp"},
		{name: "endpoint without port", roles: "roles: [{name: x, namespace: a, endpoint: apiKeyValidator}]", want: "port from 1 to 65535"},
		{name: "idp without project", idp: "roles: [{name: x, namespace: a, port: 1, endpoint: idp}]", want: "needs projectID"},
		{name: "idp not a mapping", idp: "- a", want: "parse idp"},
		{name: "no listeners", chart: "gateway: {}", want: "gateway.listeners is empty"},
		{name: "listener without host", chart: "gateway: {listeners: [{secretName: a}]}", want: "either host"},
		{name: "listener with both", chart: "gateway: {listeners: [{host: a, hostFrom: web, secretName: a}]}", want: "either host"},
		{name: "listener with unknown role", chart: "gateway: {listeners: [{hostFrom: nope, secretName: a}]}", want: `hostFrom "nope"`},
		{name: "host not a label", env: map[string]string{"SANDBOX_HOST_IDP": "a.b"}, want: "SANDBOX_HOST_IDP"},
		{name: "host unset", env: map[string]string{"SANDBOX_HOST_DOCS": ""}, want: "SANDBOX_HOST_DOCS"},
		{name: "hosts equal", env: map[string]string{"SANDBOX_HOST_WEB": "api"}, want: "own label"},
		{name: "grafana host unset", env: map[string]string{"SANDBOX_HOST_GRAFANA": ""}, want: "SANDBOX_HOST_GRAFANA"},
		{name: "domain unset", env: map[string]string{"SANDBOX_DOMAIN": ""}, want: "SANDBOX_DOMAIN"},
		{name: "unknown ticket store topology", env: map[string]string{"TICKET_REDIS": "sentinel"}, want: `TICKET_REDIS "sentinel" is none of single, replication, cluster`},
		{name: "cluster without its name", env: map[string]string{"TICKET_REDIS": "cluster"}, want: "needs clusterName and clusterSize"},
		{name: "port unset", port: -1, want: "browser port"},
		{name: "address unset", env: map[string]string{"LB_IP_ALT": ""}, want: "LB_IP_ALT"},
		{name: "address no IP", env: map[string]string{"LB_IP": "172.30.255"}, want: "LB_IP"},
		{name: "addresses equal", env: map[string]string{"LB_IP_ALT": "172.30.255.200"}, want: "its own address"},
		{
			name:  "repeated secret",
			chart: "gateway: {listeners: [{host: a, secretName: s}, {host: b, secretName: s}]}",
			want:  "repeats",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			or := func(v, d string) string {
				if v == "" {
					return d
				}
				return v
			}
			port := tt.port
			if port == 0 {
				port = 8443
			}
			in := files{roles: [][]byte{[]byte(or(tt.roles, rolesYAML))}, idp: []byte(or(tt.idp, idpYAML)), listeners: []byte(or(tt.chart, chartYAML))}
			_, err := build(or(tt.gateway, "system/g"), or(tt.ca, "cert-manager/ca"), testEnv(tt.env), in, port)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("build = %v, want an error containing %q", err, tt.want)
			}
		})
	}
}

// The sandbox's own files must derive a valid object: a role without its endpoint field or a listener without a
// Secret fails here, before any cluster exists.
func TestRepositoryFiles(t *testing.T) {
	t.Parallel()
	out, err := run("system/main-gateway", "cert-manager/sandbox-ca", testEnv(nil),
		[]string{"../../sandbox/workloads/mock-services/values.yaml", "../../sandbox/workloads/ticket-redis/values.yaml"}, "../../sandbox/idps/mock/values.yaml",
		"../../sandbox/gateways/kong/chart/values.yaml", 8443, false)
	if err != nil {
		t.Fatal(err)
	}
	var v values
	if err := json.Unmarshal([]byte(out), &v); err != nil {
		t.Fatal(err)
	}
	if v.Hosts.IdP == "" || v.IdP.ProjectID == "" || v.IdP.Issuer == "" || len(v.Listeners) == 0 {
		t.Fatalf("incomplete object: %s", out)
	}
}

// An identity provider with browser sign-in has the browser port in its issuer; -issuer prints that alone.
func TestRepositoryFilesBrowserSignIn(t *testing.T) {
	t.Parallel()
	out, err := run("system/main-gateway", "cert-manager/sandbox-ca", testEnv(nil),
		[]string{"../../sandbox/workloads/mock-services/values.yaml", "../../sandbox/workloads/ticket-redis/values.yaml"}, "../../sandbox/idps/zitadel/values.yaml",
		"../../sandbox/gateways/kong/chart/values.yaml", 8443, true)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(out, "https://") || !strings.HasSuffix(out, ":8443") {
		t.Fatalf("issuer %q, want an https URL with the browser port", out)
	}
}

func TestRunMissingFile(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		roles               []string
		idp, listeners, err string
	}{
		{[]string{"nope.yaml"}, "nope.yaml", "nope.yaml", "read roles"},
		{nil, "nope.yaml", "nope.yaml", "read idp"},
		{nil, "../../sandbox/idps/mock/values.yaml", "nope.yaml", "read listeners"},
	} {
		if _, err := run("system/g", "cert-manager/ca", testEnv(nil), tt.roles, tt.idp, tt.listeners, 8443, false); err == nil || !strings.Contains(err.Error(), tt.err) {
			t.Fatalf("run = %v, want a %s error", err, tt.err)
		}
	}
}
