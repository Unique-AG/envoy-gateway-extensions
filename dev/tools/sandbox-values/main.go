// Command sandbox-values prints the sandbox values object as JSON: the names the sandbox stages share (the Gateway, the
// CA Secret, the mock endpoints the gateway configuration calls, the identity provider's issuer and the origins browsers
// call from, the listeners the platform issues certificates for). Tilt passes it to every local chart
// (--set-json sandbox=...) and make static/render passes the same, so there is one derivation. The names come from the
// settings, the endpoints from the roles of the mock-services and ticket-redis charts and of the selected identity provider module, and
// the listeners from the gateway module's chart values.
// The test host labels, the domain, the two announced addresses and the ticket store's topology come from the
// environment (SANDBOX_HOST_*, SANDBOX_DOMAIN, LB_IP, LB_IP_ALT, TICKET_REDIS), where make exports every setting; the port browsers dial is derived once by make
// and passed as -browser-port.
// Usage: go run ./sandbox-values -gateway-ref <namespace/name> -ca-secret <namespace/name> -roles <values file>
// [-roles <values file>] -idp <values file> -listeners <values file> -browser-port <port> [-issuer]
// -issuer prints only the identity provider's issuer, for the e2e environment.
package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/netip"
	"os"
	"regexp"
	"strings"

	"sigs.k8s.io/yaml"
)

// Endpoint keys of the sandbox object, set by the endpoint field of a mock-services role.
const (
	endpointIdP             = "idp"
	endpointAPIKeyValidator = "apiKeyValidator"
	endpointTicketRedis     = "ticketRedis"
)

type gateway struct {
	Name      string `json:"name"`
	Namespace string `json:"namespace"`
}

type caSecret struct {
	Namespace  string `json:"namespace"`
	SecretName string `json:"secretName"`
}

// Host roles of the test hosts, each set by SANDBOX_HOST_<ROLE>.
const (
	hostServices = "services"
	hostWeb      = "web"
	hostIdP      = "idp"
	hostDocs     = "docs"
	hostGrafana  = "grafana"
)

// hostRoles lists the roles in the order of the sandbox object.
var hostRoles = []string{hostServices, hostWeb, hostIdP, hostDocs, hostGrafana}

// hosts are the labels the test hosts have under the sandbox domain.
type hosts struct {
	Services string `json:"services"`
	Web      string `json:"web"`
	IdP      string `json:"idp"`
	Docs     string `json:"docs"`
	Grafana  string `json:"grafana"`
}

// dnsLabel matches one lowercase DNS label.
var dnsLabel = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?$`)

// readHosts reads SANDBOX_HOST_<ROLE> through getenv; each must be one DNS label and no two may be equal.
func readHosts(getenv func(string) string) (hosts, map[string]string, error) {
	byRole := map[string]string{}
	seen := map[string]string{}
	for _, role := range hostRoles {
		key := "SANDBOX_HOST_" + strings.ToUpper(role)
		label := strings.TrimSpace(getenv(key))
		if !dnsLabel.MatchString(label) || len(label) > 63 {
			return hosts{}, nil, fmt.Errorf("%s %q must be one DNS label (lowercase letters, digits and hyphens)", key, label)
		}
		if other, dup := seen[label]; dup {
			return hosts{}, nil, fmt.Errorf("%s and %s are both %q: every test host needs its own label", key, other, label)
		}
		seen[label] = key
		byRole[role] = label
	}
	return hosts{
		Services: byRole[hostServices], Web: byRole[hostWeb], IdP: byRole[hostIdP], Docs: byRole[hostDocs], Grafana: byRole[hostGrafana],
	}, byRole, nil
}

// endpoint is a mock service as the gateway configuration names it; ProjectID and Issuer belong to the identity
// provider only, Topology, ClusterName and Nodes to the ticket store only (Nodes: the seed nodes of a cluster).
type endpoint struct {
	Name        string   `json:"name"`
	Namespace   string   `json:"namespace"`
	Port        int      `json:"port"`
	ProjectID   string   `json:"projectID,omitempty"`
	Issuer      string   `json:"issuer,omitempty"`
	Topology    string   `json:"topology,omitempty"`
	ClusterName string   `json:"clusterName,omitempty"`
	Nodes       []string `json:"nodes,omitempty"`
}

// The ticket store's topologies, set by TICKET_REDIS.
const (
	topologySingle      = "single"
	topologyReplication = "replication"
	topologyCluster     = "cluster"
)

// ticketStore adds the topology of TICKET_REDIS to the ticket store's endpoint and, for a cluster, the in-cluster names
// of its nodes as the StatefulSet's pods behind its headless Service announce them.
func ticketStore(e endpoint, r roleEntry, getenv func(string) string) (endpoint, error) {
	e.Topology = strings.TrimSpace(getenv("TICKET_REDIS"))
	switch e.Topology {
	case topologySingle, topologyReplication:
	case topologyCluster:
		if r.ClusterName == "" || r.ClusterSize < 1 {
			return endpoint{}, fmt.Errorf("roles %s: endpoint %s needs clusterName and clusterSize for TICKET_REDIS=cluster", r.Name, endpointTicketRedis)
		}
		for i := range r.ClusterSize {
			e.Nodes = append(e.Nodes, fmt.Sprintf("%s-%d.%s-headless.%s.svc.cluster.local:%d", r.ClusterName, i, r.ClusterName, e.Namespace, e.Port))
		}
	default:
		return endpoint{}, fmt.Errorf("TICKET_REDIS %q is none of %s, %s, %s", e.Topology, topologySingle, topologyReplication, topologyCluster)
	}
	e.ClusterName = r.ClusterName
	return e, nil
}

// listener is one Gateway listener: a host relative to the domain (empty is the domain itself) and its Secret.
type listener struct {
	Host       string `json:"host"`
	SecretName string `json:"secretName"`
}

type values struct {
	Gateway         gateway    `json:"gateway"`
	CA              caSecret   `json:"ca"`
	Hosts           hosts      `json:"hosts"`
	IdP             endpoint   `json:"idp"`
	APIKeyValidator endpoint   `json:"apiKeyValidator"`
	TicketRedis     endpoint   `json:"ticketRedis"`
	BrowserOrigins  []string   `json:"browserOrigins"`
	Listeners       []listener `json:"listeners"`
	// The LoadBalancer addresses the CNI announces: the gateway's, then the second gateway's of a combined module.
	LoadBalancerIPs []string `json:"loadBalancerIPs"`
}

// namespacedName splits namespace/name; what names the setting is for the error.
func namespacedName(setting, ref string) (namespace, name string, err error) {
	namespace, name, ok := strings.Cut(ref, "/")
	if !ok || namespace == "" || name == "" || strings.Contains(name, "/") {
		return "", "", fmt.Errorf("%s %q must be <namespace>/<name>", setting, ref)
	}
	return namespace, name, nil
}

// roleEntry is the part of a roles entry of the mock-services chart this program reads; the ticket store's entry also
// names its cluster.
type roleEntry struct {
	Name        string `json:"name"`
	Namespace   string `json:"namespace"`
	Port        int    `json:"port"`
	Endpoint    string `json:"endpoint"`
	ProjectID   string `json:"projectID"`
	ClusterName string `json:"clusterName"`
	ClusterSize int    `json:"clusterSize"`
}

// endpoints returns the roles of every values file that carry an endpoint field, by that key; each of the three keys
// must appear once across the files. The ticket store's entry gets the topology of getenv's TICKET_REDIS.
func endpoints(getenv func(string) string, rolesYAML ...[]byte) (map[string]endpoint, error) {
	var roles []roleEntry
	for _, file := range rolesYAML {
		var doc struct {
			Roles []roleEntry `json:"roles"`
		}
		if err := yaml.Unmarshal(file, &doc); err != nil {
			return nil, fmt.Errorf("parse roles: %w", err)
		}
		roles = append(roles, doc.Roles...)
	}
	found := map[string]endpoint{}
	for _, r := range roles {
		if r.Endpoint == "" {
			continue
		}
		switch r.Endpoint {
		case endpointIdP, endpointAPIKeyValidator, endpointTicketRedis:
		default:
			return nil, fmt.Errorf("roles %s: endpoint %q is none of %s, %s, %s", r.Name, r.Endpoint, endpointIdP, endpointAPIKeyValidator, endpointTicketRedis)
		}
		if _, dup := found[r.Endpoint]; dup {
			return nil, fmt.Errorf("roles: endpoint %s is set by more than one entry", r.Endpoint)
		}
		if r.Name == "" || r.Namespace == "" || r.Port < 1 || r.Port > 65535 {
			return nil, fmt.Errorf("roles %s: endpoint %s needs name, namespace and a port from 1 to 65535", r.Name, r.Endpoint)
		}
		if r.Endpoint == endpointIdP && r.ProjectID == "" {
			return nil, fmt.Errorf("roles %s: endpoint %s needs projectID", r.Name, r.Endpoint)
		}
		e := endpoint{Name: r.Name, Namespace: r.Namespace, Port: r.Port}
		switch r.Endpoint {
		case endpointIdP:
			e.ProjectID = r.ProjectID
		case endpointTicketRedis:
			var err error
			if e, err = ticketStore(e, r, getenv); err != nil {
				return nil, err
			}
		}
		found[r.Endpoint] = e
	}
	for _, key := range []string{endpointIdP, endpointAPIKeyValidator, endpointTicketRedis} {
		if _, ok := found[key]; !ok {
			return nil, fmt.Errorf("roles: no entry has endpoint %s", key)
		}
	}
	return found, nil
}

// listeners returns gateway.listeners of the gateway module's chart values with their hosts resolved; an entry has a
// host (empty is the domain itself) or a hostFrom naming one of the host roles, and neither a host nor a Secret name
// may repeat.
func listeners(chartYAML []byte, byRole map[string]string) ([]listener, error) {
	var doc struct {
		Gateway struct {
			Listeners []struct {
				Host       *string `json:"host"`
				HostFrom   string  `json:"hostFrom"`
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
		if (l.Host == nil) == (l.HostFrom == "") || l.SecretName == "" {
			return nil, fmt.Errorf("gateway.listeners[%d] needs secretName and either host (empty for the domain itself) or hostFrom", i)
		}
		host := ""
		if l.HostFrom != "" {
			label, ok := byRole[l.HostFrom]
			if !ok {
				return nil, fmt.Errorf("gateway.listeners[%d]: hostFrom %q is none of %s", i, l.HostFrom, strings.Join(hostRoles, ", "))
			}
			host = label
		} else {
			host = *l.Host
		}
		if hosts[host] || secrets[l.SecretName] {
			return nil, fmt.Errorf("gateway.listeners[%d]: host %q or secretName %q repeats", i, host, l.SecretName)
		}
		hosts[host], secrets[l.SecretName] = true, true
		out = append(out, listener{Host: host, SecretName: l.SecretName})
	}
	return out, nil
}

// loadBalancerIPs reads LB_IP and LB_IP_ALT through getenv; each must be an address and the two must differ.
func loadBalancerIPs(getenv func(string) string) ([]string, error) {
	var out []string
	for _, key := range []string{"LB_IP", "LB_IP_ALT"} {
		value := strings.TrimSpace(getenv(key))
		addr, err := netip.ParseAddr(value)
		if err != nil {
			return nil, fmt.Errorf("%s %q is not an IP address: %w", key, value, err)
		}
		out = append(out, addr.String())
	}
	if out[0] == out[1] {
		return nil, fmt.Errorf("LB_IP and LB_IP_ALT are both %s: the second gateway needs its own address", out[0])
	}
	return out, nil
}

// idpFile is what the selected identity provider module's values file says besides its roles: whether browsers sign in
// at it. Then the issuer and the web origin carry the browser port, and the web origin is one of the browser origins.
type idpFile struct {
	BrowserSignIn bool `json:"browserSignIn"`
}

// defaultHTTPSPort is the port an https URL leaves out.
const defaultHTTPSPort = 443

// origin is https://<label>.<domain>, with the port when it is not the default HTTPS port.
func origin(label, domain string, port int) string {
	if port == defaultHTTPSPort {
		return fmt.Sprintf("https://%s.%s", label, domain)
	}
	return fmt.Sprintf("https://%s.%s:%d", label, domain, port)
}

// files are the contents of the values files build derives the object from.
type files struct {
	roles     [][]byte // values files of the mock-services chart: roles entries carry endpoint fields
	idp       []byte   // values file of the selected identity provider module: roles and browserSignIn
	listeners []byte   // chart values file of the gateway module
}

// build derives the sandbox object from the settings (the two references, the host labels and the domain) and the
// contents of the values files; browserPort is the port browsers dial.
func build(gatewayRef, caRef string, getenv func(string) string, in files, browserPort int) (values, error) {
	var v values
	var err error
	if v.Gateway.Namespace, v.Gateway.Name, err = namespacedName("GATEWAY_REF", gatewayRef); err != nil {
		return values{}, err
	}
	if v.CA.Namespace, v.CA.SecretName, err = namespacedName("SANDBOX_CA_SECRET", caRef); err != nil {
		return values{}, err
	}
	domain := strings.TrimSpace(getenv("SANDBOX_DOMAIN"))
	if domain == "" {
		return values{}, errors.New("SANDBOX_DOMAIN must not be empty: every sandbox host is a name under it")
	}
	if browserPort < 1 || browserPort > 65535 {
		return values{}, fmt.Errorf("browser port %d must be from 1 to 65535", browserPort)
	}
	var byRole map[string]string
	if v.Hosts, byRole, err = readHosts(getenv); err != nil {
		return values{}, err
	}
	var idp idpFile
	if err = yaml.Unmarshal(in.idp, &idp); err != nil {
		return values{}, fmt.Errorf("parse idp: %w", err)
	}
	eps, err := endpoints(getenv, append([][]byte{in.idp}, in.roles...)...)
	if err != nil {
		return values{}, err
	}
	v.IdP, v.APIKeyValidator, v.TicketRedis = eps[endpointIdP], eps[endpointAPIKeyValidator], eps[endpointTicketRedis]
	// A module without browser sign-in keeps the issuer the host name alone gives, whatever port the gateway listens on.
	issuerPort, origins := defaultHTTPSPort, []string{}
	if idp.BrowserSignIn {
		issuerPort = browserPort
		origins = append(origins, origin(v.Hosts.Web, domain, browserPort))
	}
	v.IdP.Issuer = origin(v.Hosts.IdP, domain, issuerPort)
	v.BrowserOrigins = origins
	if v.Listeners, err = listeners(in.listeners, byRole); err != nil {
		return values{}, err
	}
	if v.LoadBalancerIPs, err = loadBalancerIPs(getenv); err != nil {
		return values{}, err
	}
	return v, nil
}

func readFile(what, path string) ([]byte, error) {
	//nolint:gosec // G304: the paths are the command-line arguments make gives this repository program.
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", what, err)
	}
	return b, nil
}

func run(gatewayRef, caRef string, getenv func(string) string, rolesPaths []string, idpPath, listenersPath string, browserPort int, issuerOnly bool) (string, error) {
	var in files
	var err error
	for _, p := range rolesPaths {
		var b []byte
		if b, err = readFile("roles", p); err != nil {
			return "", err
		}
		in.roles = append(in.roles, b)
	}
	if in.idp, err = readFile("idp", idpPath); err != nil {
		return "", err
	}
	if in.listeners, err = readFile("listeners", listenersPath); err != nil {
		return "", err
	}
	v, err := build(gatewayRef, caRef, getenv, in, browserPort)
	if err != nil {
		return "", err
	}
	if issuerOnly {
		return v.IdP.Issuer, nil
	}
	out, err := json.Marshal(v)
	if err != nil {
		return "", fmt.Errorf("encode sandbox values: %w", err)
	}
	return string(out), nil
}

// stringList is a flag that may repeat.
type stringList []string

func (l *stringList) String() string     { return strings.Join(*l, ",") }
func (l *stringList) Set(v string) error { *l = append(*l, v); return nil }

func main() {
	gatewayRef := flag.String("gateway-ref", "", "the sandbox Gateway as namespace/name (GATEWAY_REF)")
	caRef := flag.String("ca-secret", "", "the Secret of the sandbox CA as namespace/name (SANDBOX_CA_SECRET)")
	var rolesPaths stringList
	flag.Var(&rolesPaths, "roles", "values file of the mock-services chart (repeatable)")
	idpPath := flag.String("idp", "", "values file of the selected identity provider module")
	listenersPath := flag.String("listeners", "", "chart values file of the gateway module")
	browserPort := flag.Int("browser-port", 0, "the port browsers dial the sandbox on")
	issuerOnly := flag.Bool("issuer", false, "print only the identity provider's issuer")
	flag.Parse()
	out, err := run(*gatewayRef, *caRef, os.Getenv, rolesPaths, *idpPath, *listenersPath, *browserPort, *issuerOnly)
	if err != nil {
		fmt.Fprintln(os.Stderr, "sandbox-values:", err)
		os.Exit(1)
	}
	fmt.Println(out)
}
