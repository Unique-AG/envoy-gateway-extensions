// Command sandbox-values prints the sandbox values object as JSON: the names the sandbox stages share (the Gateway, the
// CA Secret, the mock endpoints the gateway configuration calls, the listeners the platform issues certificates for).
// Tilt passes it to every local chart (--set-json sandbox=...) and make static/render passes the same, so there is one
// derivation. The names come from the settings, the endpoints from the roles of the mock-services chart and the
// listeners from the gateway module's chart values.
// Usage: go run ./sandbox-values -gateway-ref <namespace/name> -ca-secret <namespace/name> -roles <values file>
// -listeners <values file>
package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"

	"sigs.k8s.io/yaml"
)

// Endpoint keys of the sandbox object, set by the endpoint field of a mock-services role.
const (
	endpointIdP         = "idp"
	endpointAppRepo     = "apprepo"
	endpointTicketRedis = "ticketRedis"
)

type gateway struct {
	Name      string `json:"name"`
	Namespace string `json:"namespace"`
}

type caSecret struct {
	Namespace  string `json:"namespace"`
	SecretName string `json:"secretName"`
}

// endpoint is a mock service as the gateway configuration names it; Route (the host under the sandbox domain) and
// ProjectID belong to the identity provider only.
type endpoint struct {
	Name      string `json:"name"`
	Namespace string `json:"namespace"`
	Port      int    `json:"port"`
	Route     string `json:"route,omitempty"`
	ProjectID string `json:"projectID,omitempty"`
}

// listener is one Gateway listener: a host relative to the domain (empty is the domain itself) and its Secret.
type listener struct {
	Host       string `json:"host"`
	SecretName string `json:"secretName"`
}

type values struct {
	Gateway     gateway    `json:"gateway"`
	CA          caSecret   `json:"ca"`
	IdP         endpoint   `json:"idp"`
	AppRepo     endpoint   `json:"apprepo"`
	TicketRedis endpoint   `json:"ticketRedis"`
	Listeners   []listener `json:"listeners"`
}

// namespacedName splits namespace/name; what names the setting is for the error.
func namespacedName(setting, ref string) (namespace, name string, err error) {
	namespace, name, ok := strings.Cut(ref, "/")
	if !ok || namespace == "" || name == "" || strings.Contains(name, "/") {
		return "", "", fmt.Errorf("%s %q must be <namespace>/<name>", setting, ref)
	}
	return namespace, name, nil
}

// roleEntry is the part of a roles entry of the mock-services chart this program reads.
type roleEntry struct {
	Name      string `json:"name"`
	Namespace string `json:"namespace"`
	Port      int    `json:"port"`
	Route     string `json:"route"`
	Endpoint  string `json:"endpoint"`
	ProjectID string `json:"projectID"`
}

// endpoints returns the roles that carry an endpoint field, by that key; each of the three keys must appear once.
func endpoints(rolesYAML []byte) (map[string]endpoint, error) {
	var doc struct {
		Roles []roleEntry `json:"roles"`
	}
	if err := yaml.Unmarshal(rolesYAML, &doc); err != nil {
		return nil, fmt.Errorf("parse roles: %w", err)
	}
	found := map[string]endpoint{}
	for _, r := range doc.Roles {
		if r.Endpoint == "" {
			continue
		}
		switch r.Endpoint {
		case endpointIdP, endpointAppRepo, endpointTicketRedis:
		default:
			return nil, fmt.Errorf("roles %s: endpoint %q is none of %s, %s, %s", r.Name, r.Endpoint, endpointIdP, endpointAppRepo, endpointTicketRedis)
		}
		if _, dup := found[r.Endpoint]; dup {
			return nil, fmt.Errorf("roles: endpoint %s is set by more than one entry", r.Endpoint)
		}
		if r.Name == "" || r.Namespace == "" || r.Port < 1 || r.Port > 65535 {
			return nil, fmt.Errorf("roles %s: endpoint %s needs name, namespace and a port from 1 to 65535", r.Name, r.Endpoint)
		}
		if r.Endpoint == endpointIdP && (r.Route == "" || r.ProjectID == "") {
			return nil, fmt.Errorf("roles %s: endpoint %s needs route and projectID", r.Name, r.Endpoint)
		}
		e := endpoint{Name: r.Name, Namespace: r.Namespace, Port: r.Port}
		if r.Endpoint == endpointIdP {
			e.Route, e.ProjectID = r.Route, r.ProjectID
		}
		found[r.Endpoint] = e
	}
	for _, key := range []string{endpointIdP, endpointAppRepo, endpointTicketRedis} {
		if _, ok := found[key]; !ok {
			return nil, fmt.Errorf("roles: no entry has endpoint %s", key)
		}
	}
	return found, nil
}

// listeners returns gateway.listeners of the gateway module's chart values; a host must be present (an empty one is
// the domain itself) and neither a host nor a Secret name may repeat.
func listeners(chartYAML []byte) ([]listener, error) {
	var doc struct {
		Gateway struct {
			Listeners []struct {
				Host       *string `json:"host"`
				SecretName string  `json:"secretName"`
			} `json:"listeners"`
		} `json:"gateway"`
	}
	if err := yaml.Unmarshal(chartYAML, &doc); err != nil {
		return nil, fmt.Errorf("parse listeners: %w", err)
	}
	if len(doc.Gateway.Listeners) == 0 {
		return nil, errors.New("gateway.listeners is empty")
	}
	hosts, secrets := map[string]bool{}, map[string]bool{}
	var out []listener
	for i, l := range doc.Gateway.Listeners {
		if l.Host == nil || l.SecretName == "" {
			return nil, fmt.Errorf("gateway.listeners[%d] needs host (empty for the domain itself) and secretName", i)
		}
		if hosts[*l.Host] || secrets[l.SecretName] {
			return nil, fmt.Errorf("gateway.listeners[%d]: host %q or secretName %q repeats", i, *l.Host, l.SecretName)
		}
		hosts[*l.Host], secrets[l.SecretName] = true, true
		out = append(out, listener{Host: *l.Host, SecretName: l.SecretName})
	}
	return out, nil
}

// build derives the sandbox object from the two settings and the contents of the two values files.
func build(gatewayRef, caRef string, rolesYAML, chartYAML []byte) (values, error) {
	var v values
	var err error
	if v.Gateway.Namespace, v.Gateway.Name, err = namespacedName("GATEWAY_REF", gatewayRef); err != nil {
		return values{}, err
	}
	if v.CA.Namespace, v.CA.SecretName, err = namespacedName("SANDBOX_CA_SECRET", caRef); err != nil {
		return values{}, err
	}
	eps, err := endpoints(rolesYAML)
	if err != nil {
		return values{}, err
	}
	v.IdP, v.AppRepo, v.TicketRedis = eps[endpointIdP], eps[endpointAppRepo], eps[endpointTicketRedis]
	if v.Listeners, err = listeners(chartYAML); err != nil {
		return values{}, err
	}
	return v, nil
}

func run(gatewayRef, caRef, rolesPath, listenersPath string) (string, error) {
	//nolint:gosec // G304: the paths are the command-line arguments make gives this repository program.
	roles, err := os.ReadFile(rolesPath)
	if err != nil {
		return "", fmt.Errorf("read roles: %w", err)
	}
	//nolint:gosec // G304: the paths are the command-line arguments make gives this repository program.
	chart, err := os.ReadFile(listenersPath)
	if err != nil {
		return "", fmt.Errorf("read listeners: %w", err)
	}
	v, err := build(gatewayRef, caRef, roles, chart)
	if err != nil {
		return "", err
	}
	out, err := json.Marshal(v)
	if err != nil {
		return "", fmt.Errorf("encode sandbox values: %w", err)
	}
	return string(out), nil
}

func main() {
	gatewayRef := flag.String("gateway-ref", "", "the sandbox Gateway as namespace/name (GATEWAY_REF)")
	caRef := flag.String("ca-secret", "", "the Secret of the sandbox CA as namespace/name (SANDBOX_CA_SECRET)")
	rolesPath := flag.String("roles", "", "values file of the mock-services chart")
	listenersPath := flag.String("listeners", "", "chart values file of the gateway module")
	flag.Parse()
	out, err := run(*gatewayRef, *caRef, *rolesPath, *listenersPath)
	if err != nil {
		fmt.Fprintln(os.Stderr, "sandbox-values:", err)
		os.Exit(1)
	}
	fmt.Println(out)
}
