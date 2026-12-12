package config

import (
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

const minimal = "jwt:\n" +
	"  issuer: https://idp.sandbox.test\n" +
	"  jwks-url: https://idp.sandbox.test/oauth/v2/keys\n"

const full = "jwt:\n" +
	"  issuer: https://idp.sandbox.test\n" +
	"  jwks-url: http://zitadel.idp:8080/oauth/v2/keys\n" +
	"  jwks-host-header: idp.sandbox.test\n" +
	"  audience: \"000000000000000001\"\n" +
	"  allowed-skew: 30s\n" +
	"  refetch-grace: 15s\n" +
	"  project-id: \"000000000000000001\"\n" +
	"  allow-plaintext: true\n" +
	"api-key:\n" +
	"  app-repository-url: http://node-app-repository.apps:8088\n" +
	"  timeout: 1500ms\n" +
	"  allow-plaintext: true\n" +
	"ticket:\n" +
	"  redis-addr: redis.cache:6379\n" +
	"  redis-db: 7\n" +
	"  ttl: 30s\n" +
	"  allowed-origins: [https://app.sandbox.test]\n" +
	"  mint-path-suffix: /auth/ticket\n" +
	"  redeem-paths: [/browser-bridge/ws, /speech/ws/]\n" +
	"  redeem-path-suffixes: [/graphql]\n" +
	"  key-prefix: \"tickets:\"\n" +
	"  allow-plaintext: true\n" +
	"timeouts:\n" +
	"  dependency: 1s\n" +
	"log:\n" +
	"  level: debug\n"

func env(values map[string]string) func(string) string {
	return func(k string) string { return values[k] }
}

// recordSecret is the shortest record secret the service accepts.
var recordSecret = strings.Repeat("r", minTicketRecordSecret)

var ticketSecret = map[string]string{EnvTicketRecordSecret: recordSecret, EnvRedisPassword: "pw", EnvAppRepositoryToken: "tok"}

func TestParseDefaults(t *testing.T) {
	t.Parallel()
	c, err := Parse([]byte(minimal), env(nil))
	if err != nil {
		t.Fatal(err)
	}
	if c.JWT.RefetchGrace.D() != 10*time.Second || c.Timeouts.Dependency.D() != 2*time.Second || c.APIKey.Timeout.D() != 2*time.Second {
		t.Errorf("timeouts %+v %+v %+v", c.JWT, c.Timeouts, c.APIKey)
	}
	if c.Ticket.TTL.D() != 20*time.Second || c.Ticket.KeyPrefix != "ws_ticket:" || c.TicketsEnabled() {
		t.Errorf("ticket defaults %+v", c.Ticket)
	}
	if c.LogLevel() != slog.LevelInfo {
		t.Errorf("log level %v", c.LogLevel())
	}
}

func TestParseFull(t *testing.T) {
	t.Parallel()
	c, err := Parse([]byte(full), env(ticketSecret))
	if err != nil {
		t.Fatal(err)
	}
	if !c.TicketsEnabled() || c.Ticket.RedisDB != 7 || c.Ticket.TTL.D() != 30*time.Second || c.Ticket.KeyPrefix != "tickets:" {
		t.Errorf("ticket %+v", c.Ticket)
	}
	if !slices.Equal(c.Ticket.RedeemPaths, []string{"/browser-bridge/ws", "/speech/ws/"}) || c.Ticket.MintPathSuffix != "/auth/ticket" {
		t.Errorf("ticket paths %+v", c.Ticket)
	}
	if c.APIKey.Timeout.D() != 1500*time.Millisecond || c.JWT.AllowedSkew.D() != 30*time.Second || c.JWT.ProjectID != "000000000000000001" {
		t.Errorf("settings %+v %+v", c.APIKey, c.JWT)
	}
	if !c.JWT.AllowPlaintext || !c.APIKey.AllowPlaintext || !c.Ticket.AllowPlaintext {
		t.Errorf("allow-plaintext not read: %t %t %t", c.JWT.AllowPlaintext, c.APIKey.AllowPlaintext, c.Ticket.AllowPlaintext)
	}
	if c.Secrets != (Secrets{RedisPassword: "pw", AppRepositoryToken: "tok", TicketRecordSecret: recordSecret}) {
		t.Errorf("secrets not read from the environment")
	}
	if c.LogLevel() != slog.LevelDebug {
		t.Errorf("log level %v", c.LogLevel())
	}
}

func TestParseErrors(t *testing.T) {
	t.Parallel()
	tickets := minimal + "ticket:\n  redis-addr: redis:6379\n  mint-path-suffix: /auth/ticket\n  redeem-path-suffixes: [/graphql]\n"
	cases := []struct {
		name, doc, want string
		env             map[string]string
	}{
		{"unknown key", minimal + "extra: 1\n", "unknown field", nil},
		{"not YAML", "jwt: [", "parse", nil},
		{"no issuer", "jwt:\n  jwks-url: http://k\n", "jwt.issuer is required", nil},
		{"no key set", "jwt:\n  issuer: i\n", "jwt.jwks-url is required", nil},
		{"key set not http", "jwt:\n  issuer: i\n  jwks-url: file:///keys\n", "want an http or https URL", nil},
		{"app repository without host", minimal + "api-key:\n  app-repository-url: http://\n", "want an http or https URL", nil},
		{"plaintext key set", "jwt:\n  issuer: i\n  jwks-url: http://idp/keys\n", "jwt.allow-plaintext", nil},
		{"plaintext app repository", minimal + "api-key:\n  app-repository-url: http://repo\n", "api-key.allow-plaintext", nil},
		{"CA file without TLS", tickets + "  redis-ca-file: /ca.pem\n  allow-plaintext: true\n", "ticket.redis-ca-file", ticketSecret},
		{"duration not a string", minimal + "timeouts:\n  dependency: 2\n", "a duration must be a string", nil},
		{"duration malformed", minimal + "timeouts:\n  dependency: soon\n", "parse duration", nil},
		{"duration negative", minimal + "timeouts:\n  dependency: -1s\n", "negative", nil},
		{"dependency timeout too long", minimal + "timeouts:\n  dependency: 9s\n", "at most 5s", nil},
		{"log level", minimal + "log:\n  level: loud\n", "log.level", nil},
		{"tickets without secret", tickets, EnvTicketRecordSecret, nil},
		{"ticket secret too short", tickets, "at least 32", map[string]string{EnvTicketRecordSecret: recordSecret[:31]}},
		{"ticket TTL too long", tickets + "  ttl: 2m\n", "ticket.ttl", ticketSecret},
		{"ticket TTL not whole seconds", tickets + "  ttl: 5500ms\n", "ticket.ttl", ticketSecret},
		{"negative database", tickets + "  redis-db: -1\n", "ticket.redis-db", ticketSecret},
		{"no mint suffix", minimal + "ticket:\n  redis-addr: r:1\n  redeem-paths: [/ws]\n", "mint-path-suffix", ticketSecret},
		{"no redeem path", minimal + "ticket:\n  redis-addr: r:1\n  mint-path-suffix: /m\n", "redeem-paths", ticketSecret},
		{"redeem path without slash", tickets + "  redeem-paths: [ws]\n", "does not start with /", ticketSecret},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			_, err := Parse([]byte(c.doc), env(c.env))
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("error %v, want one containing %q", err, c.want)
			}
		})
	}
}

func TestLoad(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(minimal), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(path, env(nil)); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(filepath.Join(t.TempDir(), "missing.yaml"), env(nil)); err == nil {
		t.Fatal("want an error for a missing file")
	}
}

func TestReferenceNamesEveryKey(t *testing.T) {
	t.Parallel()
	for _, key := range []string{
		"jwt.issuer", "jwt.jwks-url", "jwt.jwks-host-header", "jwt.audience", "jwt.allowed-skew", "jwt.refetch-grace",
		"jwt.project-id", "jwt.allow-plaintext", "api-key.app-repository-url", "api-key.timeout", "api-key.allow-plaintext",
		"ticket.redis-addr", "ticket.redis-db", "ticket.redis-ca-file", "ticket.allow-plaintext",
		"ticket.ttl", "ticket.allowed-origins", "ticket.mint-path-suffix", "ticket.redeem-paths",
		"ticket.redeem-path-suffixes", "ticket.key-prefix", "timeouts.dependency", "log.level",
		EnvRedisPassword, EnvAppRepositoryToken, EnvTicketRecordSecret,
	} {
		if !strings.Contains(Reference, key) {
			t.Errorf("Reference lacks %s", key)
		}
	}
}
