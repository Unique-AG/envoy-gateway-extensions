// Package config reads the service configuration: one YAML file with every setting, secrets from the environment. The
// struct tags of the types below declare every key once; the JSON schema the file is checked against, the defaults,
// --help and the chart's values schema are derived from them (schema.go).
package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
	"unicode"

	"sigs.k8s.io/yaml"
)

// Environment variables that carry the secrets; the file never holds one.
const (
	EnvRedisPassword        = "ENVOY_GATEWAY_EXT_AUTHZ_REDIS_PASSWORD"
	EnvAPIKeyValidatorToken = "ENVOY_GATEWAY_EXT_AUTHZ_API_KEY_VALIDATOR_TOKEN"
	EnvTicketRecordSecret   = "ENVOY_GATEWAY_EXT_AUTHZ_TICKET_RECORD_SECRET"
)

// EnvVar documents one environment variable.
type EnvVar struct {
	Name, Doc string
}

// Environment lists every environment variable the service reads, for --help.
func Environment() []EnvVar {
	return []EnvVar{
		{EnvRedisPassword, "password of the ticket store (optional)"},
		{EnvAPIKeyValidatorToken, "bearer token sent to the API key validator (optional)"},
		{EnvTicketRecordSecret, fmt.Sprintf("HMAC key of the ticket records, equal to that of every other ticket issuer on the same store; "+
			"required with tickets, at least %d bytes", minTicketRecordSecret)},
	}
}

// Ticket lifetime bounds, part of the ticket contract, so every ticket issuer on the same store can share one setting.
const (
	minTicketTTL = 5 * time.Second
	maxTicketTTL = 60 * time.Second
)

// minTicketRecordSecret is the shortest HMAC key of the ticket records: the key is all that keeps anyone with write
// access to the ticket store from writing an identity of their choice.
const minTicketRecordSecret = 32

// maxDependencyTimeout keeps every dependency call well inside the 10 s within which a request must be refused.
const maxDependencyTimeout = 5 * time.Second

// Duration is a time.Duration written as a Go duration string.
type Duration time.Duration

// UnmarshalJSON reads a duration string such as "2s"; negative durations are refused.
func (d *Duration) UnmarshalJSON(b []byte) error {
	var s string
	if err := json.Unmarshal(b, &s); err != nil {
		return fmt.Errorf("a duration must be a string such as \"2s\": %w", err)
	}
	v, err := time.ParseDuration(s)
	if err != nil {
		return fmt.Errorf("parse duration %q: %w", s, err)
	}
	if v < 0 {
		return fmt.Errorf("duration %q is negative", s)
	}
	*d = Duration(v)
	return nil
}

// D returns the value as a time.Duration.
func (d Duration) D() time.Duration { return time.Duration(d) }

// The tags of the fields below declare the file's keys (schema.go reads them):
//
//	json      the key
//	doc       what it does, for --help, the README and the schema's descriptions
//	default   the value a missing or zero key takes, entries separated by spaces for a list; "=section.key" takes
//	          that key's value
//	required  "true": the key must be set and not empty; "present": it must be set, empty is a choice
//	enum      the allowed values, separated by spaces; of each entry for a list
//	minimum   the smallest allowed number
//	minItems  the fewest entries of a list
//	uniqueItems "true": no entry of a list twice
//	format    url (http or https), hostPort (host:port or empty) or path (starts with /); of each entry for a list
//	keyFormat of each key of a map: namespace (a Kubernetes namespace name)

// Config is the whole service configuration.
type Config struct {
	JWT      JWT      `json:"jwt" doc:"the token checks of the JWT mode"`
	APIKey   APIKey   `json:"apiKey" doc:"the API-key mode"`
	Ticket   Ticket   `json:"ticket" doc:"WebSocket tickets, part of the JWT mode"`
	Routes   Routes   `json:"routes" doc:"the auth modes the routes choose with their annotation"`
	Timeouts Timeouts `json:"timeouts" doc:"the calls to dependencies"`
	Log      Log      `json:"log" doc:"the structured log"`
	Secrets  Secrets  `json:"-"`
}

// JWT configures the token checks of the JWT mode.
//
//nolint:lll // One declaration per key.
type JWT struct {
	Issuer         string   `json:"issuer" required:"true" doc:"the only accepted iss claim"`
	JWKSURL        string   `json:"jwksUrl" required:"true" format:"url" doc:"https URL of the identity provider's key set (http only with jwt.allowPlaintext)"`
	AllowPlaintext bool     `json:"allowPlaintext" default:"false" doc:"allow an http key-set URL, for a trusted network only"`
	JWKSHostHeader string   `json:"jwksHostHeader" doc:"host sent in the Forwarded header (host=...) of the key-set request"`
	Audience       string   `json:"audience" doc:"required aud claim; unset, any token of the issuer passes and a warning is logged at start"`
	Algorithms     []string `json:"algorithms" default:"RS256" enum:"ES256 ES384 ES512 RS256 RS384 RS512" minItems:"1" doc:"accepted signature algorithms (alg) of the tokens; add one only when the identity provider signs with it"`
	AllowedSkew    Duration `json:"allowedSkew" default:"0s" doc:"clock skew allowed for exp and nbf"`
	RefetchGrace   Duration `json:"refetchGrace" default:"10s" doc:"minimum age of the cached key set before an unknown key ID fetches it again"`
	ProjectID      string   `json:"projectId" doc:"replaces {projectId} in jwt.claims.roles; unset, a roles claim with the placeholder gives no roles header"`
	Claims         Claims   `json:"claims" doc:"the token claims of the identity; the headers they fill are fixed"`
}

// projectIDPlaceholder in jwt.claims.roles stands for jwt.projectId.
const projectIDPlaceholder = "{projectId}"

// Claims names the token claims of the identity; the defaults are Zitadel's.
//
//nolint:lll // One declaration per key.
type Claims struct {
	UserID        string `json:"userId" default:"sub" doc:"claim of x-user-id, a string every token must carry"`
	CompanyID     string `json:"companyId" default:"urn:zitadel:iam:user:resourceowner:id" doc:"claim of x-company-id"`
	CompanyName   string `json:"companyName" default:"urn:zitadel:iam:user:resourceowner:name" doc:"claim of x-company-name"`
	CompanyDomain string `json:"companyDomain" default:"urn:zitadel:iam:user:resourceowner:primary_domain" doc:"claim of x-company-domain"`
	Roles         string `json:"roles" default:"urn:zitadel:iam:org:project:{projectId}:roles" doc:"claim of x-user-roles, an object keyed by role or an array of roles, sorted and without repeats in the header; {projectId} stands for jwt.projectId"`
}

// APIKey configures the API-key mode.
//
//nolint:lll // One declaration per key.
type APIKey struct {
	ValidatorURL   string   `json:"validatorUrl" required:"true" format:"url" doc:"https base URL of the API key validator (http only with apiKey.allowPlaintext)"`
	AllowPlaintext bool     `json:"allowPlaintext" default:"false" doc:"allow an http API key validator URL, for a trusted network only"`
	Timeout        Duration `json:"timeout" default:"=timeouts.dependency" doc:"timeout of the API key validator call and of an API-key Check, at most 5s"`
	StripQueryKey  bool     `json:"stripQueryKey" default:"true" doc:"remove the apiKey query parameter from an allowed request before it goes to the backend; false forwards it, as Kong does, so the backend sees the key in its URL"`
}

// Ticket configures WebSocket tickets, part of the JWT mode.
//
//nolint:lll // One declaration per key.
type Ticket struct {
	RedisAddr          string   `json:"redisAddr" required:"present" format:"hostPort" doc:"host:port of a single Redis endpoint, such as the primary-following Service of a replication; empty, with no ticket.redisClusterNodes, turns WebSocket tickets off"`
	RedisClusterNodes  []string `json:"redisClusterNodes" format:"hostPort" uniqueItems:"true" doc:"host:port seed nodes of a Redis Cluster, used instead of ticket.redisAddr, which stays empty; a cluster has database 0 only"`
	RedisUsername      string   `json:"redisUsername" doc:"ACL user of the ticket store; unset, the default user"`
	RedisDB            int      `json:"redisDb" default:"0" minimum:"0" doc:"database number of the ticket store; 0 with ticket.redisClusterNodes"`
	RedisCAFile        string   `json:"redisCaFile" doc:"PEM file of the CAs that sign the ticket store's TLS certificate; unset, the system roots"`
	AllowPlaintext     bool     `json:"allowPlaintext" default:"false" doc:"talk to the ticket store without TLS, for a trusted network only"`
	TTL                Duration `json:"ttl" default:"20s" doc:"ticket lifetime, whole seconds from 5s to 60s"`
	AllowedOrigins     []string `json:"allowedOrigins" doc:"Origin values a ticket may be redeemed from; unset, any Origin"`
	MintPathSuffix     string   `json:"mintPathSuffix" format:"path" doc:"path suffix of the POST that mints a ticket (required with tickets)"`
	RedeemPaths        []string `json:"redeemPaths" format:"path" doc:"exact paths of WebSocket upgrades that redeem a ticket"`
	RedeemPathSuffixes []string `json:"redeemPathSuffixes" format:"path" doc:"path suffixes of WebSocket upgrades that redeem a ticket; tickets need a path or a suffix"`
	KeyPrefix          string   `json:"keyPrefix" default:"ws_ticket:" doc:"prefix of the ticket store keys, equal to that of every other ticket issuer on the same store"`
}

// Routes configures which auth modes the routes of each namespace may choose.
//
//nolint:lll // One declaration per key.
type Routes struct {
	AllowedModes map[string][]string `json:"allowedModes" keyFormat:"namespace" enum:"api-key public blocked" uniqueItems:"true" doc:"route namespace to the modes besides jwt its routes may choose with the annotation gateway.envoyproxy.io/unique-auth; jwt is always allowed, and a route that chooses a mode its namespace is not granted is refused"`
}

// Timeouts bounds the calls to dependencies.
//
//nolint:lll // One declaration per key.
type Timeouts struct {
	Dependency Duration `json:"dependency" default:"2s" doc:"timeout of each key-set and ticket-store call and of a JWT-mode Check, at most 5s"`
}

// Log configures the structured log.
type Log struct {
	Level string `json:"level" default:"info" enum:"debug info warn error" doc:"the lowest level logged"`
}

// The rules of a section that join its keys, which the tags cannot state; the schema carries them as if/then.
func (JWT) schemaRules() []map[string]any { return []map[string]any{httpsUnlessPlaintext("jwksUrl")} }

// A claim name is never empty: unset, it takes the default.
func (Claims) schemaRules() []map[string]any {
	props := map[string]any{}
	for _, k := range []string{"userId", "companyId", "companyName", "companyDomain", "roles"} {
		props[k] = map[string]any{"minLength": 1}
	}
	return []map[string]any{{"properties": props}}
}

func (APIKey) schemaRules() []map[string]any {
	return []map[string]any{httpsUnlessPlaintext("validatorUrl")}
}

// With a ticket store, tickets need the mint suffix and a redeem path or suffix. A cluster replaces the single address
// and has database 0 only.
func (Ticket) schemaRules() []map[string]any {
	nonEmpty := func(key string) map[string]any {
		return map[string]any{"required": []string{key}, "properties": map[string]any{key: map[string]any{"minItems": 1}}}
	}
	single := map[string]any{"properties": map[string]any{"redisAddr": map[string]any{"minLength": 1}}, "required": []string{"redisAddr"}}
	cluster := nonEmpty("redisClusterNodes")
	return []map[string]any{{
		"if": map[string]any{"anyOf": []any{single, cluster}},
		"then": map[string]any{
			"required": []string{"mintPathSuffix"},
			"anyOf":    []any{nonEmpty("redeemPaths"), nonEmpty("redeemPathSuffixes")},
		},
	}, {
		"if":   cluster,
		"then": map[string]any{"properties": map[string]any{"redisAddr": map[string]any{"const": ""}, "redisDb": map[string]any{"const": 0}}},
	}}
}

// httpsUnlessPlaintext requires an https URL in key unless allowPlaintext of the same section is true.
func httpsUnlessPlaintext(key string) map[string]any {
	plaintext := map[string]any{"properties": map[string]any{"allowPlaintext": map[string]any{"const": true}}, "required": []string{"allowPlaintext"}}
	return map[string]any{
		"if":   map[string]any{"not": plaintext},
		"then": map[string]any{"properties": map[string]any{key: map[string]any{"pattern": "^https://"}}},
	}
}

// Secrets come from the environment only.
type Secrets struct {
	RedisPassword        string
	APIKeyValidatorToken string
	TicketRecordSecret   string
}

// TicketsEnabled reports whether tickets are minted and redeemed.
func (c Config) TicketsEnabled() bool {
	return c.Ticket.RedisAddr != "" || len(c.Ticket.RedisClusterNodes) > 0
}

// LogLevel returns the configured level; the schema has checked it.
func (c Config) LogLevel() slog.Level {
	var level slog.Level
	_ = level.UnmarshalText([]byte(c.Log.Level))
	return level
}

// Load reads the file at path, applies the defaults, adds the secrets of getenv and checks the result.
func Load(path string, getenv func(string) string) (Config, error) {
	data, err := os.ReadFile(path) //nolint:gosec // G304: the path is the operator's --config flag.
	if err != nil {
		return Config{}, fmt.Errorf("read the configuration: %w", err)
	}
	return Parse(data, getenv)
}

// Parse is Load for the file's content: the file must match the schema of the declarations, then the checks the
// schema cannot state run on the decoded values.
func Parse(data []byte, getenv func(string) string) (Config, error) {
	if err := validateDocument(data); err != nil {
		return Config{}, fmt.Errorf("check the configuration: %w", err)
	}
	var c Config
	if err := yaml.UnmarshalStrict(data, &c); err != nil {
		return Config{}, fmt.Errorf("parse the configuration: %w", err)
	}
	c.Secrets = Secrets{
		RedisPassword:        getenv(EnvRedisPassword),
		APIKeyValidatorToken: getenv(EnvAPIKeyValidatorToken),
		TicketRecordSecret:   getenv(EnvTicketRecordSecret),
	}
	set, err := keysSet(data)
	if err != nil {
		return Config{}, fmt.Errorf("apply the defaults: %w", err)
	}
	if err := applyDefaults(&c, set); err != nil {
		return Config{}, fmt.Errorf("apply the defaults: %w", err)
	}
	if err := c.validate(); err != nil {
		return Config{}, fmt.Errorf("check the configuration: %w", err)
	}
	return c, nil
}

// validate checks what the schema cannot: the parsed URLs, the durations' bounds and the secrets.
func (c *Config) validate() error {
	errs := []error{checkURL("jwt.jwksUrl", c.JWT.JWKSURL), checkURL("apiKey.validatorUrl", c.APIKey.ValidatorURL)}
	for name, d := range map[string]Duration{"timeouts.dependency": c.Timeouts.Dependency, "apiKey.timeout": c.APIKey.Timeout} {
		if d.D() > maxDependencyTimeout {
			errs = append(errs, fmt.Errorf("%s is %s, at most %s", name, d.D(), maxDependencyTimeout))
		}
	}
	if c.TicketsEnabled() {
		errs = append(errs, c.validateTicket())
	}
	errs = append(errs, c.JWT.Claims.validate())
	return errors.Join(errs...)
}

// validate checks the claim names: no blanks or control characters, and the placeholder only once in the roles claim.
func (c Claims) validate() error {
	var errs []error
	for key, name := range map[string]string{
		"userId": c.UserID, "companyId": c.CompanyID, "companyName": c.CompanyName, "companyDomain": c.CompanyDomain, "roles": c.Roles,
	} {
		key = "jwt.claims." + key
		rest := name
		if key == "jwt.claims.roles" {
			rest = strings.Replace(name, projectIDPlaceholder, "", 1)
		}
		switch {
		case name == "":
			errs = append(errs, fmt.Errorf("%s is empty", key))
		case strings.ContainsFunc(name, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }):
			errs = append(errs, fmt.Errorf("%s %q holds a blank or a control character", key, name))
		case strings.ContainsAny(rest, "{}") && key == "jwt.claims.roles":
			errs = append(errs, fmt.Errorf("%s %q: the only placeholder is %s, at most once", key, name, projectIDPlaceholder))
		case strings.ContainsAny(rest, "{}"):
			errs = append(errs, fmt.Errorf("%s %q: placeholders are only replaced in jwt.claims.roles", key, name))
		}
	}
	return errors.Join(errs...)
}

func (c *Config) validateTicket() error {
	var errs []error
	t := c.Ticket
	if ttl := t.TTL.D(); ttl < minTicketTTL || ttl > maxTicketTTL || ttl%time.Second != 0 {
		errs = append(errs, fmt.Errorf("ticket.ttl is %s, want whole seconds from %s to %s", ttl, minTicketTTL, maxTicketTTL))
	}
	if t.AllowPlaintext && t.RedisCAFile != "" {
		errs = append(errs, errors.New("ticket.redisCaFile needs TLS, which ticket.allowPlaintext turns off"))
	}
	for i, node := range t.RedisClusterNodes {
		if err := checkHostPort(node); err != nil {
			errs = append(errs, fmt.Errorf("ticket.redisClusterNodes.%d %q: %w", i, node, err))
		}
	}
	switch n := len(c.Secrets.TicketRecordSecret); {
	case n == 0:
		errs = append(errs, fmt.Errorf("%s is required with tickets", EnvTicketRecordSecret))
	case n < minTicketRecordSecret:
		errs = append(errs, fmt.Errorf("%s has %d bytes, at least %d needed", EnvTicketRecordSecret, n, minTicketRecordSecret))
	}
	return errors.Join(errs...)
}

// checkHostPort requires a host and a port from 1 to 65535; the schema has checked the shape.
func checkHostPort(addr string) error {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("want host:port: %w", err)
	}
	if n, err := strconv.Atoi(port); err != nil || n < 1 || n > 65535 || host == "" {
		return errors.New("want a host and a port from 1 to 65535")
	}
	return nil
}

// checkURL requires an absolute URL with a host in the key name; the schema has checked its scheme.
func checkURL(name, raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return fmt.Errorf("%s %q: want an http or https URL with a host", name, raw)
	}
	return nil
}
