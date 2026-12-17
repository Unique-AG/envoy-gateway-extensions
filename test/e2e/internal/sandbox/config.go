// Package sandbox holds what every black-box test shares: the environment contract, the dial path to the gateway, the
// CA, the readiness wait, the known-findings recorder and the wire contract of the dummy backend.
package sandbox

import (
	"errors"
	"fmt"
	"net"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	defaultPort   = 443
	defaultReady  = 90 * time.Second
	capabilitySep = ","
)

// AllowedKnownFindings are the only tests with a documented insecure outcome (their Findingf checks); any other
// failure is a gateway or sandbox bug, never a known gap.
var AllowedKnownFindings = []string{"T-05", "T-10", "T-15", "T-17", "T-22", "T-24", "T-28", "T-43", "T-45"}

// ErrNoDomain is the single fail-fast message when the suite has no target.
var ErrNoDomain = errors.New("GATEWAY_DOMAIN is not set: export the gateway's base domain " +
	"(make test/e2e sets it from SANDBOX_DOMAIN of dev/sandbox/config/settings.env)")

// Hosts are the virtual hosts the suite talks to.
type Hosts struct {
	Services string // api.<domain>: backend-service routes
	Web      string // app.<domain>: web-app routes
	IdP      string // id.<domain>: identity provider route
	Docs     string // docs.<domain>: redirect route
	MCP      string // short.<domain>: the stand-in for an MCP host, a host of its own next to the services host
	Apex     string // <domain>
}

// Config is everything the suite reads from the environment.
type Config struct {
	Domain        string
	Port          int
	Hosts         Hosts
	Addr          string // GATEWAY_ADDR: dialled for every host when set
	FallbackAddr  string // GATEWAY_FALLBACK_ADDR: dialled when the services host does not resolve
	CASecret      string // namespace/name
	CAFile        string
	MetricsURL    string
	Security      SecurityMetrics
	KnownFindings map[string]bool
	Capabilities  map[string]bool
	KubeContext   string
	Workload      string // namespace/name of the gateway Deployment
	PodSelector   string // label selector of the gateway pods
	ReadyTimeout  time.Duration
	SoakDuration  time.Duration // E2E_SOAK_DURATION: how long the soak run holds its long cases, zero: the run is off
	IdP           IdPConfig
	Authz         AuthzConfig
	Coexistence   Coexistence
	TicketStore   TicketStore
	RouteModes    RouteModes
	// APIKeyQueryStripped is GATEWAY_API_KEY_QUERY_STRIPPED, true or false: whether the gateway removes the apiKey query
	// parameter before the request reaches the backend; empty when unset (a gateway that cannot remove it), and then
	// T-53 skips.
	APIKeyQueryStripped string
	// StrictIdentity is GATEWAY_STRICT_IDENTITY=true: the gateway refuses an identity with a part missing, empty or
	// repeated, where the gateway it replaces passed or failed it; false or unset skips T-54 and T-55.
	StrictIdentity bool
	// GRPCRoutes is GATEWAY_GRPC_ROUTES=true: the gateway decides a GRPCRoute like an HTTPRoute; false or unset skips T-57.
	GRPCRoutes bool
}

// RouteModes says how a route chooses its auth mode with an annotation of its own, for the tests that create routes.
type RouteModes struct {
	Annotation string // GATEWAY_ROUTE_MODE_ANNOTATION: the annotation key; empty: the gateway reads no such annotation
	Parent     string // GATEWAY_ROUTE_PARENT: namespace/name of the Gateway the created routes attach to
}

// Topologies of the ticket store that GATEWAY_TICKET_REDIS_TOPOLOGY names.
const (
	TicketStoreSingle      = "single"
	TicketStoreReplication = "replication"
	TicketStoreCluster     = "cluster"
)

// TicketStore names the Redis that holds the gateway's WebSocket tickets, for the tests that look inside it.
type TicketStore struct {
	Topology string // GATEWAY_TICKET_REDIS_TOPOLOGY: single, replication or cluster; empty: those tests skip
	Pods     string // GATEWAY_TICKET_REDIS_PODS: label selector of the store's pods, in every namespace
}

// defaultSecurityPattern is the name of the security counter when a module names none: the one Kong's plugins export.
const defaultSecurityPattern = "security"

// defaultSecurityPath is where a pod that serves the security counter itself exposes it.
const defaultSecurityPath = "/metrics"

// SecurityMetrics says where T-25 reads the counter of refused requests. By default it is a series of the gateway's own
// endpoint (GATEWAY_METRICS_URL); a gateway whose refusals are counted by another workload names its pods.
type SecurityMetrics struct {
	Pattern   *regexp.Regexp // GATEWAY_SECURITY_METRIC_PATTERN: matches the counter's metric name
	Namespace string         // GATEWAY_SECURITY_METRIC_PODS: namespace of the pods that serve the counter, empty: the gateway endpoint
	Selector  string         // label selector of those pods
	Port      int            // GATEWAY_SECURITY_METRIC_PORT
	Path      string         // GATEWAY_SECURITY_METRIC_PATH
}

// OnPods reports whether the counter is read from pods of its own instead of the gateway endpoint.
func (m SecurityMetrics) OnPods() bool { return m.Namespace != "" }

// Coexistence is what the suite needs of two gateways that serve the same routes side by side.
type Coexistence struct {
	PrimaryAddr   string   // GATEWAY_PRIMARY_ADDR: dialled to reach the primary gateway alone
	SecondaryAddr string   // GATEWAY_SECONDARY_ADDR: dialled to reach the secondary gateway alone
	ShiftCommand  []string // GATEWAY_SHIFT_COMMAND, split on spaces: moves new connections, given <primary>/<secondary>
}

// AuthzConfig names the external authorization service the gateway calls, for the tests that probe and restart it.
type AuthzConfig struct {
	Service  string // GATEWAY_AUTHZ_SERVICE: namespace/name of its Service
	Workload string // GATEWAY_AUTHZ_WORKLOAD: namespace/name of its Deployment
}

// IdPConfig is what the suite needs of the identity provider beyond its host.
type IdPConfig struct {
	Issuer        string // GATEWAY_IDP_ISSUER: the iss of its tokens, https://<IdP host> by default
	Service       string // GATEWAY_IDP_SERVICE: namespace/name of its Service, for the tests that stop and watch it
	HealthPath    string // GATEWAY_IDP_HEALTH_PATH: answers 200 on that Service's port
	ClientsSecret string // GATEWAY_IDP_CLIENTS_SECRET: namespace/name of the machine users' client credentials (kind only)
	ClientsFile   string // GATEWAY_IDP_CLIENTS_FILE: the same JSON as a file, for any other cluster
}

// LoadConfig reads the environment through getenv (os.Getenv in tests).
func LoadConfig(getenv func(string) string) (Config, error) {
	domain := strings.TrimSpace(getenv("GATEWAY_DOMAIN"))
	if domain == "" {
		return Config{}, ErrNoDomain
	}
	cfg := Config{
		Domain: domain,
		Port:   defaultPort,
		Hosts: Hosts{
			Services: or(getenv("GATEWAY_HOST_SERVICES"), "api."+domain),
			Web:      or(getenv("GATEWAY_HOST_WEB"), "app."+domain),
			IdP:      or(getenv("GATEWAY_HOST_IDP"), "id."+domain),
			Docs:     or(getenv("GATEWAY_HOST_DOCS"), "docs."+domain),
			MCP:      or(getenv("GATEWAY_HOST_MCP"), "short."+domain),
			Apex:     domain,
		},
		Addr:                strings.TrimSpace(getenv("GATEWAY_ADDR")),
		FallbackAddr:        strings.TrimSpace(getenv("GATEWAY_FALLBACK_ADDR")),
		CASecret:            strings.TrimSpace(getenv("GATEWAY_CA_SECRET")),
		CAFile:              strings.TrimSpace(getenv("GATEWAY_CA_FILE")),
		MetricsURL:          strings.TrimSpace(getenv("GATEWAY_METRICS_URL")),
		KubeContext:         strings.TrimSpace(getenv("E2E_KUBE_CONTEXT")),
		Workload:            strings.TrimSpace(getenv("GATEWAY_WORKLOAD")),
		PodSelector:         strings.TrimSpace(getenv("GATEWAY_POD_SELECTOR")),
		ReadyTimeout:        defaultReady,
		APIKeyQueryStripped: strings.TrimSpace(getenv("GATEWAY_API_KEY_QUERY_STRIPPED")),
	}
	cfg.IdP = IdPConfig{
		Issuer:        or(getenv("GATEWAY_IDP_ISSUER"), "https://"+cfg.Hosts.IdP),
		Service:       strings.TrimSpace(getenv("GATEWAY_IDP_SERVICE")),
		HealthPath:    strings.TrimSpace(getenv("GATEWAY_IDP_HEALTH_PATH")),
		ClientsSecret: strings.TrimSpace(getenv("GATEWAY_IDP_CLIENTS_SECRET")),
		ClientsFile:   strings.TrimSpace(getenv("GATEWAY_IDP_CLIENTS_FILE")),
	}
	var errs []error
	if p := strings.TrimSpace(getenv("GATEWAY_PORT")); p != "" {
		port, err := strconv.Atoi(p)
		if err != nil || port < 1 || port > 65535 {
			errs = append(errs, fmt.Errorf("GATEWAY_PORT=%q is not a TCP port", p))
		}
		cfg.Port = port
	}
	for name, addr := range map[string]string{"GATEWAY_ADDR": cfg.Addr, "GATEWAY_FALLBACK_ADDR": cfg.FallbackAddr} {
		if addr == "" {
			continue
		}
		if _, _, err := net.SplitHostPort(addr); err != nil {
			errs = append(errs, fmt.Errorf("%s=%q is not host:port: %w", name, addr, err))
		}
	}
	if cfg.CASecret != "" {
		if _, _, err := SplitNamespaced(cfg.CASecret); err != nil {
			errs = append(errs, fmt.Errorf("GATEWAY_CA_SECRET: %w", err))
		}
		// The API returns a Secret whole (no per-key read), so a real CA's private key would be read too.
		if !strings.HasPrefix(cfg.KubeContext, "kind-") {
			errs = append(errs, fmt.Errorf("GATEWAY_CA_SECRET needs a kind E2E_KUBE_CONTEXT, got %q: "+
				"reading a Secret returns every key, so use GATEWAY_CA_FILE outside the kind sandbox", cfg.KubeContext))
		}
	}
	errs = append(errs, cfg.IdP.validate(cfg.KubeContext)...)
	security, securityErrs := loadSecurityMetrics(getenv)
	cfg.Security = security
	errs = append(errs, securityErrs...)
	cfg.Coexistence = Coexistence{
		PrimaryAddr:   strings.TrimSpace(getenv("GATEWAY_PRIMARY_ADDR")),
		SecondaryAddr: strings.TrimSpace(getenv("GATEWAY_SECONDARY_ADDR")),
		ShiftCommand:  strings.Fields(getenv("GATEWAY_SHIFT_COMMAND")),
	}
	for name, addr := range map[string]string{"GATEWAY_PRIMARY_ADDR": cfg.Coexistence.PrimaryAddr, "GATEWAY_SECONDARY_ADDR": cfg.Coexistence.SecondaryAddr} {
		if addr == "" {
			continue
		}
		if _, _, err := net.SplitHostPort(addr); err != nil {
			errs = append(errs, fmt.Errorf("%s=%q is not host:port: %w", name, addr, err))
		}
	}
	cfg.Authz = AuthzConfig{
		Service:  strings.TrimSpace(getenv("GATEWAY_AUTHZ_SERVICE")),
		Workload: strings.TrimSpace(getenv("GATEWAY_AUTHZ_WORKLOAD")),
	}
	cfg.RouteModes = loadRouteModes(getenv)
	errs = append(errs, validateQueryStripped(cfg.APIKeyQueryStripped)...)
	errs = append(errs, loadSwitches(getenv, &cfg)...)
	for name, value := range map[string]string{
		"GATEWAY_WORKLOAD": cfg.Workload, "GATEWAY_AUTHZ_SERVICE": cfg.Authz.Service, "GATEWAY_AUTHZ_WORKLOAD": cfg.Authz.Workload,
		"GATEWAY_ROUTE_PARENT": cfg.RouteModes.Parent,
	} {
		if value == "" {
			continue
		}
		if _, _, err := SplitNamespaced(value); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", name, err))
		}
	}
	if d := strings.TrimSpace(getenv("E2E_READY_TIMEOUT")); d != "" {
		timeout, err := parseSeconds(d)
		if err != nil {
			errs = append(errs, fmt.Errorf("E2E_READY_TIMEOUT=%q: %w", d, err))
		}
		cfg.ReadyTimeout = timeout
	}
	soak, err := soakDuration(getenv)
	if err != nil {
		errs = append(errs, err)
	}
	cfg.SoakDuration = soak
	cfg.TicketStore = TicketStore{
		Topology: strings.TrimSpace(getenv("GATEWAY_TICKET_REDIS_TOPOLOGY")),
		Pods:     strings.TrimSpace(getenv("GATEWAY_TICKET_REDIS_PODS")),
	}
	errs = append(errs, cfg.TicketStore.validate()...)
	known, err := ParseKnownFindings(getenv("E2E_KNOWN_FINDINGS"))
	if err != nil {
		errs = append(errs, err)
	}
	cfg.KnownFindings = known
	cfg.Capabilities = parseList(getenv("E2E_CAPABILITIES"))
	if len(errs) > 0 {
		return Config{}, errors.Join(errs...)
	}
	return cfg, nil
}

// soakDuration reads E2E_SOAK_DURATION; unset, the soak is off and the duration zero.
func soakDuration(getenv func(string) string) (time.Duration, error) {
	d := strings.TrimSpace(getenv("E2E_SOAK_DURATION"))
	if d == "" {
		return 0, nil
	}
	soak, err := parseSeconds(d)
	if err != nil {
		return soak, fmt.Errorf("E2E_SOAK_DURATION=%q: %w", d, err)
	}
	return soak, nil
}

// boolEnv reads name as true or false; unset is false.
// loadSwitches reads the true-or-false variables of the optional tests into cfg.
func loadSwitches(getenv func(string) string, cfg *Config) []error {
	var errs []error
	for name, field := range map[string]*bool{"GATEWAY_STRICT_IDENTITY": &cfg.StrictIdentity, "GATEWAY_GRPC_ROUTES": &cfg.GRPCRoutes} {
		v, err := boolEnv(getenv, name)
		if err != nil {
			errs = append(errs, err)
		}
		*field = v
	}
	return errs
}

func boolEnv(getenv func(string) string, name string) (bool, error) {
	switch v := strings.TrimSpace(getenv(name)); v {
	case "", "false":
		return false, nil
	case "true":
		return true, nil
	default:
		return false, fmt.Errorf("%s=%q is neither true nor false", name, v)
	}
}

func validateQueryStripped(v string) []error {
	if v == "" || v == "true" || v == "false" {
		return nil
	}
	return []error{fmt.Errorf("GATEWAY_API_KEY_QUERY_STRIPPED=%q is neither true nor false", v)}
}

func loadRouteModes(getenv func(string) string) RouteModes {
	return RouteModes{
		Annotation: strings.TrimSpace(getenv("GATEWAY_ROUTE_MODE_ANNOTATION")),
		Parent:     strings.TrimSpace(getenv("GATEWAY_ROUTE_PARENT")),
	}
}

// ParseKnownFindings reads E2E_KNOWN_FINDINGS and rejects IDs outside AllowedKnownFindings.
func ParseKnownFindings(value string) (map[string]bool, error) {
	ids := parseList(value)
	var bad []string
	for id := range ids {
		if !slices.Contains(AllowedKnownFindings, id) {
			bad = append(bad, id)
		}
	}
	if len(bad) > 0 {
		slices.Sort(bad)
		return nil, fmt.Errorf("E2E_KNOWN_FINDINGS lists %s: only %s may be listed",
			strings.Join(bad, ", "), strings.Join(AllowedKnownFindings, ", "))
	}
	return ids, nil
}

// loadSecurityMetrics reads the optional keys that say where the counter of refused requests is. Without any it is the
// series of the gateway endpoint whose name contains "security".
func loadSecurityMetrics(getenv func(string) string) (SecurityMetrics, []error) {
	var errs []error
	pattern, err := regexp.Compile(or(getenv("GATEWAY_SECURITY_METRIC_PATTERN"), defaultSecurityPattern))
	if err != nil {
		errs = append(errs, fmt.Errorf("GATEWAY_SECURITY_METRIC_PATTERN: %w", err))
	}
	out := SecurityMetrics{Pattern: pattern, Path: or(getenv("GATEWAY_SECURITY_METRIC_PATH"), defaultSecurityPath)}
	pods := strings.TrimSpace(getenv("GATEWAY_SECURITY_METRIC_PODS"))
	if pods == "" {
		return out, errs
	}
	ns, selector, ok := strings.Cut(pods, "/")
	if !ok || ns == "" || selector == "" {
		return out, append(errs, fmt.Errorf("GATEWAY_SECURITY_METRIC_PODS=%q is not namespace/label-selector", pods))
	}
	out.Namespace, out.Selector = ns, selector
	port, err := strconv.Atoi(strings.TrimSpace(getenv("GATEWAY_SECURITY_METRIC_PORT")))
	if err != nil || port < 1 || port > 65535 {
		errs = append(errs, fmt.Errorf("GATEWAY_SECURITY_METRIC_PODS needs GATEWAY_SECURITY_METRIC_PORT, a TCP port, got %q", getenv("GATEWAY_SECURITY_METRIC_PORT")))
	}
	out.Port = port
	if !strings.HasPrefix(out.Path, "/") {
		errs = append(errs, fmt.Errorf("GATEWAY_SECURITY_METRIC_PATH=%q does not start with /", out.Path))
	}
	return out, errs
}

func (s TicketStore) validate() []error {
	switch s.Topology {
	case "":
		return nil
	case TicketStoreSingle, TicketStoreReplication, TicketStoreCluster:
	default:
		return []error{fmt.Errorf("GATEWAY_TICKET_REDIS_TOPOLOGY=%q is none of %s, %s, %s",
			s.Topology, TicketStoreSingle, TicketStoreReplication, TicketStoreCluster)}
	}
	if s.Pods == "" {
		return []error{errors.New("GATEWAY_TICKET_REDIS_TOPOLOGY needs GATEWAY_TICKET_REDIS_PODS, the label selector of the store's pods")}
	}
	return nil
}

func (c IdPConfig) validate(kubeContext string) []error {
	var errs []error
	if c.Service != "" {
		if _, _, err := SplitNamespaced(c.Service); err != nil {
			errs = append(errs, fmt.Errorf("GATEWAY_IDP_SERVICE: %w", err))
		}
		if !strings.HasPrefix(c.HealthPath, "/") {
			errs = append(errs, fmt.Errorf("GATEWAY_IDP_HEALTH_PATH=%q: GATEWAY_IDP_SERVICE needs a health path starting with /", c.HealthPath))
		}
	}
	if c.ClientsSecret != "" {
		if _, _, err := SplitNamespaced(c.ClientsSecret); err != nil {
			errs = append(errs, fmt.Errorf("GATEWAY_IDP_CLIENTS_SECRET: %w", err))
		}
		// As for the CA: a Secret is read whole, so outside the sandbox it could hold real credentials.
		if !strings.HasPrefix(kubeContext, "kind-") {
			errs = append(errs, fmt.Errorf("GATEWAY_IDP_CLIENTS_SECRET needs a kind E2E_KUBE_CONTEXT, got %q: "+
				"use GATEWAY_IDP_CLIENTS_FILE outside the kind sandbox", kubeContext))
		}
	}
	return errs
}

// HasCapability reports whether E2E_CAPABILITIES names the capability.
func (c Config) HasCapability(name string) bool { return c.Capabilities[name] }

// URL builds https://<host>[:port]<path> for the configured gateway port.
func (c Config) URL(host, path string) string {
	if c.Port == defaultPort {
		return "https://" + host + path
	}
	return "https://" + net.JoinHostPort(host, strconv.Itoa(c.Port)) + path
}

// WSURL is URL with the wss scheme.
func (c Config) WSURL(host, path string) string {
	return "wss" + strings.TrimPrefix(c.URL(host, path), "https")
}

// SplitNamespaced splits namespace/name.
func SplitNamespaced(value string) (string, string, error) {
	ns, name, ok := strings.Cut(value, "/")
	if !ok || ns == "" || name == "" || strings.Contains(name, "/") {
		return "", "", fmt.Errorf("%q is not namespace/name", value)
	}
	return ns, name, nil
}

func parseSeconds(value string) (time.Duration, error) {
	if d, err := time.ParseDuration(value); err == nil && d > 0 {
		return d, nil
	}
	n, err := strconv.Atoi(value)
	if err != nil || n <= 0 {
		return 0, errors.New("want a positive number of seconds or a Go duration such as 90s")
	}
	return time.Duration(n) * time.Second, nil
}

func parseList(value string) map[string]bool {
	out := map[string]bool{}
	for _, f := range strings.FieldsFunc(value, func(r rune) bool { return r == ',' || r == ' ' || r == '\n' || r == '\t' }) {
		out[strings.TrimSpace(f)] = true
	}
	return out
}

func or(value, fallback string) string {
	if v := strings.TrimSpace(value); v != "" {
		return v
	}
	return fallback
}
