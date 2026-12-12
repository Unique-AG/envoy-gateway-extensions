// Package config reads the service configuration: one YAML file with every setting, secrets from the environment.
package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"

	"sigs.k8s.io/yaml"
)

// Environment variables that carry the secrets; the file never holds one.
//
//nolint:gosec // G101: names of environment variables, not credentials.
const (
	EnvRedisPassword      = "EXT_AUTHZ_REDIS_PASSWORD"
	EnvAppRepositoryToken = "EXT_AUTHZ_APP_REPOSITORY_TOKEN"
	EnvTicketRecordSecret = "EXT_AUTHZ_TICKET_RECORD_SECRET"
)

// Ticket lifetime bounds, the same as the Kong plugin accepts, so both gateways can share one setting.
const (
	minTicketTTL = 5 * time.Second
	maxTicketTTL = 60 * time.Second
)

// minTicketRecordSecret is the shortest HMAC key of the ticket records: the key is all that keeps anyone with write
// access to the ticket store from writing an identity of their choice.
const minTicketRecordSecret = 32

// maxDependencyTimeout keeps every dependency call well inside the 10 s within which a request must be refused.
const maxDependencyTimeout = 5 * time.Second

// Reference documents every key of the file and every environment variable; --help prints it.
const Reference = `Configuration file (YAML, lowerCamelCase keys, unknown keys are an error):

	jwt.issuer                 required; the only accepted iss claim
	jwt.jwksUrl                required; https URL of the identity provider's key set (http only with jwt.allowPlaintext)
	jwt.allowPlaintext         allow an http key-set URL, for a trusted network only (default false)
	jwt.jwksHostHeader         host sent as Forwarded: host=<value> with the key-set request (default none)
	jwt.audience               required aud claim (default none: not checked, a warning at start)
	jwt.allowedSkew            clock skew allowed for exp and nbf (default 0s)
	jwt.refetchGrace           minimum age of the cached key set before an unknown key ID fetches it again (default 10s)
	jwt.projectId              project whose roles claim becomes x-user-roles (default none: no roles header)
	apiKey.appRepositoryUrl    https base URL of the app repository (default none: API-key mode refuses every request)
	apiKey.allowPlaintext      allow an http app repository URL, for a trusted network only (default false)
	apiKey.timeout             timeout of the app-repository call and of an API-key Check (default timeouts.dependency)
	ticket.redisAddr           host:port of the ticket store (default none: WebSocket tickets off)
	ticket.redisDb             database number of the ticket store (default 0)
	ticket.redisCaFile         PEM file of the CAs that sign the ticket store's TLS certificate (default the system roots)
	ticket.allowPlaintext      talk to the ticket store without TLS, for a trusted network only (default false: TLS)
	ticket.ttl                 ticket lifetime, whole seconds from 5s to 60s (default 20s)
	ticket.allowedOrigins      Origin values a ticket may be redeemed from (default none: any Origin)
	ticket.mintPathSuffix      path suffix of the POST that mints a ticket (required with tickets)
	ticket.redeemPaths         exact paths of WebSocket upgrades that redeem a ticket
	ticket.redeemPathSuffixes  path suffixes of WebSocket upgrades that redeem a ticket
	ticket.keyPrefix           prefix of the ticket store keys (default ws_ticket:)
	timeouts.dependency        timeout of each key-set and ticket-store call and of a JWT-mode Check, at most 5s (default 2s)
	log.level                  debug, info, warn or error (default info)

Durations are Go durations such as 2s or 500ms. Tickets need at least one redeem path or suffix.

Environment:

	EXT_AUTHZ_REDIS_PASSWORD        password of the ticket store (optional)
	EXT_AUTHZ_APP_REPOSITORY_TOKEN  sent as Authorization: Bearer to the app repository (optional)
	EXT_AUTHZ_TICKET_RECORD_SECRET  HMAC key of the ticket records, at least 32 bytes (required with tickets)
`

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

// Config is the whole service configuration.
type Config struct {
	JWT      JWT      `json:"jwt"`
	APIKey   APIKey   `json:"apiKey"`
	Ticket   Ticket   `json:"ticket"`
	Timeouts Timeouts `json:"timeouts"`
	Log      Log      `json:"log"`
	Secrets  Secrets  `json:"-"`
}

// JWT configures the token checks of the JWT mode.
type JWT struct {
	Issuer         string   `json:"issuer"`
	JWKSURL        string   `json:"jwksUrl"`
	JWKSHostHeader string   `json:"jwksHostHeader"`
	Audience       string   `json:"audience"`
	AllowedSkew    Duration `json:"allowedSkew"`
	RefetchGrace   Duration `json:"refetchGrace"`
	ProjectID      string   `json:"projectId"`
	AllowPlaintext bool     `json:"allowPlaintext"`
}

// APIKey configures the API-key mode.
type APIKey struct {
	AppRepositoryURL string   `json:"appRepositoryUrl"`
	Timeout          Duration `json:"timeout"`
	AllowPlaintext   bool     `json:"allowPlaintext"`
}

// Ticket configures WebSocket tickets, part of the JWT mode.
type Ticket struct {
	RedisAddr          string   `json:"redisAddr"`
	RedisDB            int      `json:"redisDb"`
	TTL                Duration `json:"ttl"`
	AllowedOrigins     []string `json:"allowedOrigins"`
	MintPathSuffix     string   `json:"mintPathSuffix"`
	RedeemPaths        []string `json:"redeemPaths"`
	RedeemPathSuffixes []string `json:"redeemPathSuffixes"`
	KeyPrefix          string   `json:"keyPrefix"`
	RedisCAFile        string   `json:"redisCaFile"`
	AllowPlaintext     bool     `json:"allowPlaintext"`
}

// Timeouts bounds the calls to dependencies.
type Timeouts struct {
	Dependency Duration `json:"dependency"`
}

// Log configures the structured log.
type Log struct {
	Level string `json:"level"`
}

// Secrets come from the environment only.
type Secrets struct {
	RedisPassword      string
	AppRepositoryToken string
	TicketRecordSecret string
}

// TicketsEnabled reports whether tickets are minted and redeemed.
func (c Config) TicketsEnabled() bool { return c.Ticket.RedisAddr != "" }

// LogLevel returns the configured level; Load has checked it.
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

// Parse is Load for the file's content.
func Parse(data []byte, getenv func(string) string) (Config, error) {
	var c Config
	if err := yaml.UnmarshalStrict(data, &c); err != nil {
		return Config{}, fmt.Errorf("parse the configuration: %w", hintKeyStyle(err))
	}
	c.Secrets = Secrets{
		RedisPassword:      getenv(EnvRedisPassword),
		AppRepositoryToken: getenv(EnvAppRepositoryToken),
		TicketRecordSecret: getenv(EnvTicketRecordSecret),
	}
	c.applyDefaults()
	if err := c.validate(); err != nil {
		return Config{}, fmt.Errorf("check the configuration: %w", err)
	}
	return c, nil
}

func (c *Config) applyDefaults() {
	if c.JWT.RefetchGrace == 0 {
		c.JWT.RefetchGrace = Duration(10 * time.Second)
	}
	if c.Timeouts.Dependency == 0 {
		c.Timeouts.Dependency = Duration(2 * time.Second)
	}
	if c.APIKey.Timeout == 0 {
		c.APIKey.Timeout = c.Timeouts.Dependency
	}
	if c.Ticket.TTL == 0 {
		c.Ticket.TTL = Duration(20 * time.Second)
	}
	if c.Ticket.KeyPrefix == "" {
		c.Ticket.KeyPrefix = "ws_ticket:"
	}
	if c.Log.Level == "" {
		c.Log.Level = "info"
	}
}

func (c *Config) validate() error {
	var errs []error
	if c.JWT.Issuer == "" {
		errs = append(errs, errors.New("jwt.issuer is required"))
	}
	errs = append(errs,
		checkURL("jwt", "jwksUrl", c.JWT.JWKSURL, true, c.JWT.AllowPlaintext),
		checkURL("apiKey", "appRepositoryUrl", c.APIKey.AppRepositoryURL, false, c.APIKey.AllowPlaintext))
	for name, d := range map[string]Duration{"timeouts.dependency": c.Timeouts.Dependency, "apiKey.timeout": c.APIKey.Timeout} {
		if d.D() > maxDependencyTimeout {
			errs = append(errs, fmt.Errorf("%s is %s, at most %s", name, d.D(), maxDependencyTimeout))
		}
	}
	var level slog.Level
	if err := level.UnmarshalText([]byte(c.Log.Level)); err != nil {
		errs = append(errs, fmt.Errorf("log.level %q: want debug, info, warn or error", c.Log.Level))
	}
	if c.TicketsEnabled() {
		errs = append(errs, c.validateTicket())
	}
	return errors.Join(errs...)
}

func (c *Config) validateTicket() error {
	var errs []error
	t := c.Ticket
	if ttl := t.TTL.D(); ttl < minTicketTTL || ttl > maxTicketTTL || ttl%time.Second != 0 {
		errs = append(errs, fmt.Errorf("ticket.ttl is %s, want whole seconds from %s to %s", ttl, minTicketTTL, maxTicketTTL))
	}
	if t.RedisDB < 0 {
		errs = append(errs, fmt.Errorf("ticket.redisDb is %d, want 0 or more", t.RedisDB))
	}
	if !strings.HasPrefix(t.MintPathSuffix, "/") {
		errs = append(errs, errors.New("ticket.mintPathSuffix is required with tickets and starts with /"))
	}
	if len(t.RedeemPaths)+len(t.RedeemPathSuffixes) == 0 {
		errs = append(errs, errors.New("tickets need ticket.redeemPaths or ticket.redeemPathSuffixes"))
	}
	for _, p := range append(append([]string{}, t.RedeemPaths...), t.RedeemPathSuffixes...) {
		if !strings.HasPrefix(p, "/") {
			errs = append(errs, fmt.Errorf("redeem path %q does not start with /", p))
		}
	}
	if t.AllowPlaintext && t.RedisCAFile != "" {
		errs = append(errs, errors.New("ticket.redisCaFile needs TLS, which ticket.allowPlaintext turns off"))
	}
	switch n := len(c.Secrets.TicketRecordSecret); {
	case n == 0:
		errs = append(errs, fmt.Errorf("%s is required with tickets", EnvTicketRecordSecret))
	case n < minTicketRecordSecret:
		errs = append(errs, fmt.Errorf("%s has %d bytes, at least %d needed", EnvTicketRecordSecret, n, minTicketRecordSecret))
	}
	return errors.Join(errs...)
}

// kebabKey finds an unknown key written in kebab case, the style of the keys before they became lowerCamelCase.
var kebabKey = regexp.MustCompile(`unknown field "([a-z0-9]+(?:-[a-z0-9]+)+)"`)

// hintKeyStyle names the lowerCamelCase key when err is about an unknown kebab-case one.
func hintKeyStyle(err error) error {
	m := kebabKey.FindStringSubmatch(err.Error())
	if m == nil {
		return err
	}
	parts := strings.Split(m[1], "-")
	for i := 1; i < len(parts); i++ {
		parts[i] = strings.ToUpper(parts[i][:1]) + parts[i][1:]
	}
	return fmt.Errorf("%w: keys are lowerCamelCase, write %s instead of %s", err, strings.Join(parts, ""), m[1])
}

// checkURL requires the absolute https URL section.key, or an http one when allowPlaintext is set; an empty one is an
// error only when required.
func checkURL(section, key, raw string, required, allowPlaintext bool) error {
	name := section + "." + key
	if raw == "" {
		if required {
			return fmt.Errorf("%s is required", name)
		}
		return nil
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return fmt.Errorf("%s %q: want an http or https URL", name, raw)
	}
	if u.Scheme == "http" && !allowPlaintext {
		return fmt.Errorf("%s %q: want an https URL; %s.allowPlaintext allows http on a trusted network", name, raw, section)
	}
	return nil
}
