package main

import (
	"encoding/json"
	"strings"
	"testing"
)

// Flow-style entries keep the YAML free of indentation that the tab rule of editorconfig would reject in a raw string.
const rolesYAML = "roles:\n" +
	"- {name: zitadel, namespace: system, port: 8080, endpoint: idp, projectID: \"000000000000000001\"}\n" +
	"- {name: node-app-repository, namespace: apps, port: 8088, endpoint: apprepo}\n" +
	"- {name: redis-replication-master, namespace: cache, port: 6379, endpoint: ticketRedis}\n" +
	"- {name: other, namespace: apps, port: 1}\n"

const chartYAML = "gateway:\n" +
	"  listeners:\n" +
	"  - {name: https-web, hostFrom: web, secretName: web-gateway-tls}\n" +
	"  - {name: https-root, host: \"\", secretName: root-gateway-tls}\n"

// testEnv is the host settings of settings.env, except for the overrides.
func testEnv(overrides map[string]string) func(string) string {
	env := map[string]string{"SANDBOX_HOST_SERVICES": "gateway", "SANDBOX_HOST_WEB": "next", "SANDBOX_HOST_IDP": "id", "SANDBOX_HOST_DOCS": "docs"}
	for k, v := range overrides {
		env[k] = v
	}
	return func(key string) string { return env[key] }
}

func TestBuild(t *testing.T) {
	t.Parallel()
	v, err := build("system/main-gateway", "cert-manager/sandbox-ca", testEnv(map[string]string{"SANDBOX_HOST_WEB": "web1"}), []byte(rolesYAML), []byte(chartYAML))
	if err != nil {
		t.Fatal(err)
	}
	out, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"gateway":{"name":"main-gateway","namespace":"system"},` +
		`"ca":{"namespace":"cert-manager","secretName":"sandbox-ca"},` +
		`"hosts":{"services":"gateway","web":"web1","idp":"id","docs":"docs"},` +
		`"idp":{"name":"zitadel","namespace":"system","port":8080,"projectID":"000000000000000001"},` +
		`"apprepo":{"name":"node-app-repository","namespace":"apps","port":8088},` +
		`"ticketRedis":{"name":"redis-replication-master","namespace":"cache","port":6379},` +
		`"listeners":[{"host":"web1","secretName":"web-gateway-tls"},{"host":"","secretName":"root-gateway-tls"}]}`
	if string(out) != want {
		t.Fatalf("build:\n got %s\nwant %s", out, want)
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
		chart   string
		want    string
	}{
		{name: "gateway without namespace", gateway: "sandbox-gateway", want: "GATEWAY_REF"},
		{name: "gateway with empty name", gateway: "system/", want: "GATEWAY_REF"},
		{name: "ca with a third part", ca: "cert-manager/a/b", want: "SANDBOX_CA_SECRET"},
		{name: "unknown endpoint", roles: "roles: [{name: x, namespace: a, port: 1, endpoint: nope}]", want: `endpoint "nope"`},
		{
			name:  "duplicate endpoint",
			roles: "roles: [{name: x, namespace: a, port: 1, endpoint: apprepo}, {name: y, namespace: a, port: 1, endpoint: apprepo}]",
			want:  "more than one entry",
		},
		{name: "missing endpoint", roles: "roles: [{name: x, namespace: a, port: 1, endpoint: apprepo}]", want: "no entry has endpoint idp"},
		{name: "endpoint without port", roles: "roles: [{name: x, namespace: a, endpoint: apprepo}]", want: "port from 1 to 65535"},
		{name: "idp without project", roles: "roles: [{name: x, namespace: a, port: 1, endpoint: idp}]", want: "needs projectID"},
		{name: "no listeners", chart: "gateway: {}", want: "gateway.listeners is empty"},
		{name: "listener without host", chart: "gateway: {listeners: [{secretName: a}]}", want: "either host"},
		{name: "listener with both", chart: "gateway: {listeners: [{host: a, hostFrom: web, secretName: a}]}", want: "either host"},
		{name: "listener with unknown role", chart: "gateway: {listeners: [{hostFrom: nope, secretName: a}]}", want: `hostFrom "nope"`},
		{name: "host not a label", env: map[string]string{"SANDBOX_HOST_IDP": "a.b"}, want: "SANDBOX_HOST_IDP"},
		{name: "host unset", env: map[string]string{"SANDBOX_HOST_DOCS": ""}, want: "SANDBOX_HOST_DOCS"},
		{name: "hosts equal", env: map[string]string{"SANDBOX_HOST_WEB": "gateway"}, want: "own label"},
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
			_, err := build(or(tt.gateway, "system/g"), or(tt.ca, "cert-manager/ca"), testEnv(tt.env), []byte(or(tt.roles, rolesYAML)), []byte(or(tt.chart, chartYAML)))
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
		"../../sandbox/workloads/mock-services/values.yaml", "../../sandbox/gateways/kong/chart/values.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var v values
	if err := json.Unmarshal([]byte(out), &v); err != nil {
		t.Fatal(err)
	}
	if v.Hosts.IdP == "" || v.IdP.ProjectID == "" || len(v.Listeners) == 0 {
		t.Fatalf("incomplete object: %s", out)
	}
}

func TestRunMissingFile(t *testing.T) {
	t.Parallel()
	if _, err := run("system/g", "cert-manager/ca", testEnv(nil), "nope.yaml", "nope.yaml"); err == nil || !strings.Contains(err.Error(), "read roles") {
		t.Fatalf("run = %v, want a read roles error", err)
	}
}
