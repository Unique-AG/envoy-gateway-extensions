package main

import (
	"fmt"
	"net"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/Unique-AG/envoy-gateway-extensions/test/mock-services/internal/backend"
	"github.com/Unique-AG/envoy-gateway-extensions/test/mock-services/internal/guide"
	"github.com/Unique-AG/envoy-gateway-extensions/test/mock-services/internal/idp"
	"github.com/Unique-AG/envoy-gateway-extensions/test/mock-services/internal/webclient"
)

// env returns the value of an environment variable, empty when unset; os.Getenv outside the tests.
type env func(name string) string

// listenPort reads MOCK_PORT, def when unset.
func listenPort(getenv env, def string) (string, error) {
	port := or(getenv("MOCK_PORT"), def)
	if n, err := strconv.Atoi(port); err != nil || n < 1 || n > 65535 {
		return "", fmt.Errorf("MOCK_PORT must be a port number from 1 to 65535, got %q", port)
	}
	return port, nil
}

// backendConfig reads the backend settings; each has a default that fits any deployment.
func backendConfig(getenv env) (backend.Config, error) {
	instance := getenv("MOCK_INSTANCE")
	if instance == "" {
		instance, _ = os.Hostname()
	}
	limit, err := strconv.ParseInt(or(getenv("MOCK_UPLOAD_LIMIT"), "536870912"), 10, 64)
	if err != nil || limit < 0 {
		return backend.Config{}, fmt.Errorf("MOCK_UPLOAD_LIMIT must be a byte count, got %q", getenv("MOCK_UPLOAD_LIMIT"))
	}
	prefixes, err := routePrefixes(getenv("MOCK_ROUTE_PREFIXES"))
	if err != nil {
		return backend.Config{}, err
	}
	idle, err := time.ParseDuration(or(getenv("MOCK_IDLE_TIMEOUT"), "0s"))
	if err != nil || idle < 0 {
		return backend.Config{}, fmt.Errorf("MOCK_IDLE_TIMEOUT must be a duration such as 75s, got %q", getenv("MOCK_IDLE_TIMEOUT"))
	}
	return backend.Config{Instance: instance, UploadLimit: limit, RoutePrefixes: prefixes, IdleTimeout: idle}, nil
}

// routePrefixes parses a comma-separated list of path prefixes such as /public,/scoped.
func routePrefixes(list string) ([]string, error) {
	if list == "" {
		return nil, nil
	}
	prefixes := strings.Split(list, ",")
	for i, prefix := range prefixes {
		prefix = strings.TrimSpace(prefix)
		if len(prefix) < 2 || !strings.HasPrefix(prefix, "/") || strings.HasSuffix(prefix, "/") {
			return nil, fmt.Errorf("MOCK_ROUTE_PREFIXES must list paths like /public, comma-separated, got %q", list)
		}
		prefixes[i] = prefix
	}
	return prefixes, nil
}

// idpConfig reads the identity provider settings. The issuer and the project are those the gateway is configured with,
// so neither has a default.
func idpConfig(getenv env) (idp.Config, error) {
	issuer, err := required(getenv, "MOCK_IDP_ISSUER")
	if err != nil {
		return idp.Config{}, err
	}
	u, err := url.Parse(issuer)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" || u.User != nil ||
		u.RawQuery != "" || u.Fragment != "" || strings.HasSuffix(u.Path, "/") {
		return idp.Config{}, fmt.Errorf("MOCK_IDP_ISSUER must be an http(s) URL with a host and no query, fragment "+
			"or trailing slash, got %q", issuer)
	}
	unknown, err := unknownIssuer(u)
	if err != nil {
		return idp.Config{}, err
	}
	projectID, err := required(getenv, "MOCK_IDP_PROJECT_ID")
	if err != nil {
		return idp.Config{}, err
	}
	return idp.Config{Issuer: issuer, UnknownIssuer: unknown, ProjectID: projectID}, nil
}

// unknownIssuer is the issuer on a sibling host (its first label replaced), which no gateway trusts.
func unknownIssuer(issuer *url.URL) (string, error) {
	host := "unknown-issuer"
	if _, parent, ok := strings.Cut(issuer.Hostname(), "."); ok {
		host += "." + parent
	}
	if host == issuer.Hostname() {
		return "", fmt.Errorf("MOCK_IDP_ISSUER must not be on the host %s, which the unknown-issuer token uses", host)
	}
	if port := issuer.Port(); port != "" {
		host = net.JoinHostPort(host, port)
	}
	sibling := *issuer
	sibling.Host = host
	return sibling.String(), nil
}

// webclientConfig reads the sign-in page settings; the page's origin and the identity provider's published settings
// belong to the deployment, so the directory and the services origin have no default.
func webclientConfig(getenv env) (webclient.Config, error) {
	dir, err := required(getenv, "MOCK_WEB_CONFIG_DIR")
	if err != nil {
		return webclient.Config{}, err
	}
	origin, err := required(getenv, "MOCK_WEB_SERVICES_ORIGIN")
	if err != nil {
		return webclient.Config{}, err
	}
	return webclient.Config{Path: or(getenv("MOCK_WEB_PATH"), webclient.DefaultPath), ConfigDir: dir, ServicesOrigin: origin}, nil
}

// guideConfig reads the guide page's settings: one JSON document, because every link of the page depends on the
// deployment's hosts and port.
func guideConfig(getenv env) (guide.Config, error) {
	raw, err := required(getenv, "MOCK_GUIDE_CONFIG")
	if err != nil {
		return guide.Config{}, err
	}
	return guide.Parse(raw)
}

func required(getenv env, name string) (string, error) {
	value := getenv(name)
	if value == "" {
		return "", fmt.Errorf("%s is required for role %s", name, getenv("MOCK_ROLE"))
	}
	return value, nil
}

func or(value, def string) string {
	if value == "" {
		return def
	}
	return value
}
