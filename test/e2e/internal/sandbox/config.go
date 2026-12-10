// Package sandbox holds what every black-box test shares: the environment contract, the dial path to the gateway, the
// CA, the readiness wait, the known-findings recorder and the wire contract of the dummy backend.
package sandbox

import (
	"errors"
	"fmt"
	"net"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Ingress modes as named by E2E_INGRESS_MODE.
const (
	ModeNodePort  = "nodeport"
	ModeCiliumL2  = "cilium-l2"
	defaultPort   = 443
	defaultReady  = 90 * time.Second
	capabilitySep = ","
)

// AllowedKnownFindings are the only tests with a documented insecure outcome (their Findingf checks); any other
// failure is a gateway or sandbox bug, never a known gap.
var AllowedKnownFindings = []string{"T-05", "T-10", "T-15", "T-17", "T-22", "T-24", "T-28"}

// ErrNoDomain is the single fail-fast message when the suite has no target.
var ErrNoDomain = errors.New("GATEWAY_DOMAIN is not set: export the gateway's base domain " +
	"(make test/e2e sets it from SANDBOX_DOMAIN of dev/sandbox/config/settings.env)")

// Hosts are the virtual hosts the suite talks to.
type Hosts struct {
	Services string // gateway.<domain>: backend-service routes
	Web      string // next.<domain>: web-app routes
	IdP      string // id.<domain>: identity provider route
	Docs     string // docs.<domain>: redirect route
	Apex     string // <domain>
}

// Config is everything the suite reads from the environment.
type Config struct {
	Domain        string
	Port          int
	Hosts         Hosts
	Addr          string // GATEWAY_ADDR: dialled for every host when set
	FallbackAddr  string // GATEWAY_FALLBACK_ADDR: dialled when the services host does not resolve
	IngressMode   string
	CASecret      string // namespace/name
	CAFile        string
	MetricsURL    string
	KnownFindings map[string]bool
	Capabilities  map[string]bool
	KubeContext   string
	Workload      string // namespace/name of the gateway Deployment
	PodSelector   string // label selector of the gateway pods
	ReadyTimeout  time.Duration
	IdP           IdPConfig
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
			Services: or(getenv("GATEWAY_HOST_SERVICES"), "gateway."+domain),
			Web:      or(getenv("GATEWAY_HOST_WEB"), "next."+domain),
			IdP:      or(getenv("GATEWAY_HOST_IDP"), "id."+domain),
			Docs:     or(getenv("GATEWAY_HOST_DOCS"), "docs."+domain),
			Apex:     domain,
		},
		Addr:         strings.TrimSpace(getenv("GATEWAY_ADDR")),
		FallbackAddr: strings.TrimSpace(getenv("GATEWAY_FALLBACK_ADDR")),
		IngressMode:  or(getenv("E2E_INGRESS_MODE"), ModeNodePort),
		CASecret:     strings.TrimSpace(getenv("GATEWAY_CA_SECRET")),
		CAFile:       strings.TrimSpace(getenv("GATEWAY_CA_FILE")),
		MetricsURL:   strings.TrimSpace(getenv("GATEWAY_METRICS_URL")),
		KubeContext:  strings.TrimSpace(getenv("E2E_KUBE_CONTEXT")),
		Workload:     strings.TrimSpace(getenv("GATEWAY_WORKLOAD")),
		PodSelector:  strings.TrimSpace(getenv("GATEWAY_POD_SELECTOR")),
		ReadyTimeout: defaultReady,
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
	if cfg.IngressMode != ModeNodePort && cfg.IngressMode != ModeCiliumL2 {
		errs = append(errs, fmt.Errorf("E2E_INGRESS_MODE=%q: want %s or %s", cfg.IngressMode, ModeNodePort, ModeCiliumL2))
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
	if cfg.Workload != "" {
		if _, _, err := SplitNamespaced(cfg.Workload); err != nil {
			errs = append(errs, fmt.Errorf("GATEWAY_WORKLOAD: %w", err))
		}
	}
	if d := strings.TrimSpace(getenv("E2E_READY_TIMEOUT")); d != "" {
		timeout, err := parseSeconds(d)
		if err != nil {
			errs = append(errs, fmt.Errorf("E2E_READY_TIMEOUT=%q: %w", d, err))
		}
		cfg.ReadyTimeout = timeout
	}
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
