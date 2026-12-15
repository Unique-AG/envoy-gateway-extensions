package config

import (
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Unique-AG/envoy-gateway-extensions/services/envoy-gateway-ext-authz/internal/authz/authmode"
	"github.com/Unique-AG/envoy-gateway-extensions/services/envoy-gateway-ext-authz/internal/authz/jwt"
)

// jwtOnly is the JWT section alone; minimal adds the other keys the file must hold.
const jwtOnly = "jwt:\n" +
	"  issuer: https://idp.example.test\n" +
	"  jwksUrl: https://idp.example.test/oauth/v2/keys\n"

const minimal = jwtOnly +
	"apiKey:\n" +
	"  validatorUrl: https://api-key-validator.apps.svc\n" +
	"ticket:\n" +
	"  redisAddr: \"\"\n"

const full = "jwt:\n" +
	"  issuer: https://idp.example.test\n" +
	"  jwksUrl: http://zitadel.idp:8080/oauth/v2/keys\n" +
	"  jwksHostHeader: idp.example.test\n" +
	"  audience: \"000000000000000001\"\n" +
	"  algorithms: [RS256, ES256]\n" +
	"  allowedSkew: 30s\n" +
	"  refetchGrace: 15s\n" +
	"  projectId: \"000000000000000001\"\n" +
	"  allowPlaintext: true\n" +
	"apiKey:\n" +
	"  validatorUrl: http://api-key-validator.apps:8088\n" +
	"  timeout: 1500ms\n" +
	"  allowPlaintext: true\n" +
	"ticket:\n" +
	"  redisAddr: redis.cache:6379\n" +
	"  redisDb: 7\n" +
	"  ttl: 30s\n" +
	"  allowedOrigins: [https://app.example.test]\n" +
	"  mintPathSuffix: /auth/ticket\n" +
	"  redeemPaths: [/browser-bridge/ws, /speech/ws/]\n" +
	"  redeemPathSuffixes: [/graphql]\n" +
	"  keyPrefix: \"tickets:\"\n" +
	"  allowPlaintext: true\n" +
	"routes:\n" +
	"  allowedModes:\n" +
	"    apps: [api-key, public, blocked]\n" +
	"    idp: [public]\n" +
	"timeouts:\n" +
	"  dependency: 1s\n" +
	"log:\n" +
	"  level: debug\n"

func env(values map[string]string) func(string) string {
	return func(k string) string { return values[k] }
}

// recordSecret is the shortest record secret the service accepts.
var recordSecret = strings.Repeat("r", minTicketRecordSecret)

var ticketSecret = map[string]string{EnvTicketRecordSecret: recordSecret, EnvRedisPassword: "pw", EnvAPIKeyValidatorToken: "tok"}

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
	if !slices.Equal(c.JWT.Algorithms, []string{"RS256"}) {
		t.Errorf("jwt.algorithms default %q, want RS256", c.JWT.Algorithms)
	}
	if !c.APIKey.StripQueryKey {
		t.Error("apiKey.stripQueryKey default is false, want true")
	}
}

func TestParseStripQueryKey(t *testing.T) {
	t.Parallel()
	for _, want := range []bool{true, false} {
		t.Run(strconv.FormatBool(want), func(t *testing.T) {
			t.Parallel()
			data := strings.Replace(minimal, "apiKey:\n", "apiKey:\n  stripQueryKey: "+strconv.FormatBool(want)+"\n", 1)
			c, err := Parse([]byte(data), env(nil))
			if err != nil {
				t.Fatal(err)
			}
			if c.APIKey.StripQueryKey != want {
				t.Errorf("apiKey.stripQueryKey %t, want %t", c.APIKey.StripQueryKey, want)
			}
		})
	}
}

func TestParseClaims(t *testing.T) {
	t.Parallel()
	c, err := Parse([]byte(jwtOnly+"  claims:\n    userId: uid\n    companyId: tenant_id\n    companyName: tenant_name\n"+
		"    companyDomain: tenant_domain\n    roles: roles\n"+strings.TrimPrefix(minimal, jwtOnly)), env(nil))
	if err != nil {
		t.Fatal(err)
	}
	want := Claims{UserID: "uid", CompanyID: "tenant_id", CompanyName: "tenant_name", CompanyDomain: "tenant_domain", Roles: "roles"}
	if c.JWT.Claims != want {
		t.Errorf("jwt.claims %+v, want %+v", c.JWT.Claims, want)
	}
	c, err = Parse([]byte(jwtOnly+"  claims:\n    roles: \"https://idp.example.test/{projectId}/roles\"\n"+strings.TrimPrefix(minimal, jwtOnly)), env(nil))
	if err != nil {
		t.Fatal(err)
	}
	if c.JWT.Claims.Roles != "https://idp.example.test/{projectId}/roles" || c.JWT.Claims.UserID != "sub" {
		t.Errorf("jwt.claims %+v: want the roles claim with its placeholder and the other defaults", c.JWT.Claims)
	}
}

// The declared defaults are the names the JWT mode reads without configuration, so a file without jwt.claims keeps the
// mapping of the Zitadel tokens.
func TestClaimDefaultsMatchTheJWTMode(t *testing.T) {
	t.Parallel()
	c, err := Parse([]byte(minimal), env(nil))
	if err != nil {
		t.Fatal(err)
	}
	got := jwt.Claims{
		UserID: c.JWT.Claims.UserID, CompanyID: c.JWT.Claims.CompanyID, CompanyName: c.JWT.Claims.CompanyName,
		CompanyDomain: c.JWT.Claims.CompanyDomain, Roles: c.JWT.Claims.Roles,
	}
	if got != jwt.DefaultClaims() {
		t.Errorf("declared defaults %+v, the JWT mode's %+v", got, jwt.DefaultClaims())
	}
	if projectIDPlaceholder != jwt.ProjectIDPlaceholder {
		t.Errorf("placeholder %q, the JWT mode replaces %q", projectIDPlaceholder, jwt.ProjectIDPlaceholder)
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
		t.Errorf("allowPlaintext not read: %t %t %t", c.JWT.AllowPlaintext, c.APIKey.AllowPlaintext, c.Ticket.AllowPlaintext)
	}
	if c.Secrets != (Secrets{RedisPassword: "pw", APIKeyValidatorToken: "tok", TicketRecordSecret: recordSecret}) {
		t.Errorf("secrets not read from the environment")
	}
	if c.LogLevel() != slog.LevelDebug {
		t.Errorf("log level %v", c.LogLevel())
	}
	if !slices.Equal(c.JWT.Algorithms, []string{"RS256", "ES256"}) {
		t.Errorf("jwt.algorithms %q", c.JWT.Algorithms)
	}
	if len(c.Routes.AllowedModes) != 2 || !slices.Equal(c.Routes.AllowedModes["apps"], []string{"api-key", "public", "blocked"}) ||
		!slices.Equal(c.Routes.AllowedModes["idp"], []string{"public"}) {
		t.Errorf("routes.allowedModes %v", c.Routes.AllowedModes)
	}
}

func TestParseCluster(t *testing.T) {
	t.Parallel()
	doc := jwtOnly + "apiKey:\n  validatorUrl: https://validator\n" +
		"ticket:\n  redisAddr: \"\"\n  redisClusterNodes: [redis-0.redis:6379, redis-1.redis:6379, 10.0.0.3:6380]\n" +
		"  redisUsername: tickets\n  mintPathSuffix: /auth/ticket\n  redeemPaths: [/ws]\n"
	c, err := Parse([]byte(doc), env(ticketSecret))
	if err != nil {
		t.Fatal(err)
	}
	if !c.TicketsEnabled() || c.Ticket.RedisDB != 0 || c.Ticket.RedisUsername != "tickets" ||
		!slices.Equal(c.Ticket.RedisClusterNodes, []string{"redis-0.redis:6379", "redis-1.redis:6379", "10.0.0.3:6380"}) {
		t.Errorf("ticket %+v", c.Ticket)
	}
	c, err = Parse([]byte(minimal+"  redisClusterNodes: []\n"), env(nil))
	if err != nil || c.TicketsEnabled() {
		t.Errorf("an empty node list: %v, tickets %t; want tickets off", err, c.TicketsEnabled())
	}
}

func TestParseErrors(t *testing.T) {
	t.Parallel()
	validator := "apiKey:\n  validatorUrl: https://validator\n"
	tickets := jwtOnly + validator + "ticket:\n  redisAddr: redis:6379\n  mintPathSuffix: /auth/ticket\n  redeemPathSuffixes: [/graphql]\n"
	noTickets := "ticket:\n  redisAddr: \"\"\n"
	clusterTail := "  mintPathSuffix: /auth/ticket\n  redeemPathSuffixes: [/graphql]\n"
	clusterHead := jwtOnly + validator + "ticket:\n  redisAddr: \"\"\n"
	clusterTickets := clusterHead + "  redisClusterNodes: [redis-0:6379]\n" + clusterTail
	cases := []struct {
		name, doc, want string
		env             map[string]string
	}{
		{"empty file", "", "the file: got null, want object", nil},
		{"unknown key", minimal + "extra: 1\n", "the file: additional properties 'extra' not allowed", nil},
		{"not YAML", "jwt: [", "parse the YAML", nil},
		{"no issuer", "jwt:\n  jwksUrl: https://k\n" + validator + noTickets, "jwt: missing property 'issuer'", nil},
		{"empty issuer", "jwt:\n  issuer: \"\"\n  jwksUrl: https://k\n" + validator + noTickets, "jwt.issuer: minLength", nil},
		{"no key set", "jwt:\n  issuer: i\n" + validator + noTickets, "jwt: missing property 'jwksUrl'", nil},
		{"no API key validator", jwtOnly + noTickets, "the file: missing property 'apiKey'", nil},
		{"no ticket store", jwtOnly + validator, "the file: missing property 'ticket'", nil},
		{"ticket store not host:port", jwtOnly + validator + "ticket:\n  redisAddr: redis\n", "ticket.redisAddr", nil},
		{"key set not http", "jwt:\n  issuer: i\n  jwksUrl: file:///keys\n" + validator + noTickets, "jwt.jwksUrl", nil},
		{"API key validator bad port", jwtOnly + noTickets + "apiKey:\n  validatorUrl: https://validator:x\n", "want an http or https URL", nil},
		{"plaintext key set", "jwt:\n  issuer: i\n  jwksUrl: http://idp/keys\n" + validator + noTickets, "jwt.jwksUrl: 'http://idp/keys' does not match pattern '^https://'", nil},
		{"plaintext API key validator", jwtOnly + noTickets + "apiKey:\n  validatorUrl: http://validator\n", "apiKey.validatorUrl: 'http://validator' does not match pattern '^https://'", nil},
		{"CA file without TLS", tickets + "  redisCaFile: /ca.pem\n  allowPlaintext: true\n", "ticket.redisCaFile", ticketSecret},
		{"duration not a string", minimal + "timeouts:\n  dependency: 2\n", "timeouts.dependency: got number, want string", nil},
		{"duration malformed", minimal + "timeouts:\n  dependency: soon\n", "timeouts.dependency: 'soon' does not match pattern", nil},
		{"duration negative", minimal + "timeouts:\n  dependency: -1s\n", "timeouts.dependency: '-1s' does not match pattern", nil},
		{"dependency timeout too long", minimal + "timeouts:\n  dependency: 9s\n", "at most 5s", nil},
		{"log level", minimal + "log:\n  level: loud\n", "log.level: value must be one of", nil},
		{"algorithms empty", jwtOnly + "  algorithms: []\n" + validator + noTickets, "jwt.algorithms: minItems", nil},
		{"algorithm none", jwtOnly + "  algorithms: [none]\n" + validator + noTickets, `jwt.algorithms.0: value must be one of`, nil},
		{"algorithm HMAC", jwtOnly + "  algorithms: [RS256, HS256]\n" + validator + noTickets, `jwt.algorithms.1: value must be one of 'ES256', 'ES384', 'ES512', 'RS256', 'RS384', 'RS512', got "HS256"`, nil},
		{"algorithm PSS", jwtOnly + "  algorithms: [PS256]\n" + validator + noTickets, `got "PS256"`, nil},
		{"algorithm in lower case", jwtOnly + "  algorithms: [rs256]\n" + validator + noTickets, `got "rs256"`, nil},
		{"algorithms not a list", jwtOnly + "  algorithms: RS256\n" + validator + noTickets, "jwt.algorithms: got string, want array", nil},
		{"claim name empty", jwtOnly + "  claims:\n    userId: \"\"\n" + validator + noTickets, "jwt.claims.userId: minLength", nil},
		{"claim name not a string", jwtOnly + "  claims:\n    roles: [a]\n" + validator + noTickets, "jwt.claims.roles: got array, want string", nil},
		{"unknown claim key", jwtOnly + "  claims:\n    email: e\n" + validator + noTickets, "jwt.claims: additional properties 'email'", nil},
		{"claim name with a blank", jwtOnly + "  claims:\n    companyName: \"tenant name\"\n" + validator + noTickets, `jwt.claims.companyName "tenant name" holds a blank`, nil},
		{"claim name with a control character", jwtOnly + "  claims:\n    userId: \"u\\u0000\"\n" + validator + noTickets, "jwt.claims.userId", nil},
		{"two placeholders", jwtOnly + "  claims:\n    roles: \"{projectId}:{projectId}\"\n" + validator + noTickets, "jwt.claims.roles \"{projectId}:{projectId}\": the only placeholder is {projectId}, at most once", nil},
		{"unknown placeholder", jwtOnly + "  claims:\n    roles: \"{orgId}:roles\"\n" + validator + noTickets, "the only placeholder is {projectId}", nil},
		{"placeholder outside the roles claim", jwtOnly + "  claims:\n    companyId: \"org:{projectId}\"\n" + validator + noTickets, "jwt.claims.companyId \"org:{projectId}\": placeholders are only replaced in jwt.claims.roles", nil},
		{"tickets without secret", tickets, EnvTicketRecordSecret, nil},
		{"ticket secret too short", tickets, "at least 32", map[string]string{EnvTicketRecordSecret: recordSecret[:31]}},
		{"ticket TTL too long", tickets + "  ttl: 2m\n", "ticket.ttl", ticketSecret},
		{"ticket TTL not whole seconds", tickets + "  ttl: 5500ms\n", "ticket.ttl", ticketSecret},
		{"negative database", tickets + "  redisDb: -1\n", "ticket.redisDb: minimum", ticketSecret},
		{"no mint suffix", jwtOnly + validator + "ticket:\n  redisAddr: r:1\n  redeemPaths: [/ws]\n", "ticket: missing property 'mintPathSuffix'", ticketSecret},
		{"no redeem path", jwtOnly + validator + "ticket:\n  redisAddr: r:1\n  mintPathSuffix: /m\n", "ticket: missing property 'redeemPaths'", ticketSecret},
		{"redeem path without slash", tickets + "  redeemPaths: [ws]\n", "ticket.redeemPaths.0: 'ws' does not match pattern '^/'", ticketSecret},
		{"cluster and single address", clusterTickets + "  redisAddr: redis:6379\n", "ticket.redisAddr: value must be ''", ticketSecret},
		{"cluster with a database", clusterTickets + "  redisDb: 7\n", "ticket.redisDb: value must be 0", ticketSecret},
		{"cluster node without port", jwtOnly + validator + "ticket:\n  redisAddr: \"\"\n  redisClusterNodes: [redis-0]\n", "ticket.redisClusterNodes.0: 'redis-0' does not match pattern", ticketSecret},
		{"cluster node port out of range", clusterHead + "  redisClusterNodes: [redis-0:6379, redis-1:70000]\n" + clusterTail, `ticket.redisClusterNodes.1 "redis-1:70000": want a host and a port from 1 to 65535`, ticketSecret},
		{"cluster node twice", clusterHead + "  redisClusterNodes: [redis-0:6379, redis-0:6379]\n" + clusterTail, "ticket.redisClusterNodes: items at 0 and 1 are equal", ticketSecret},
		{"cluster without mint suffix", jwtOnly + validator + "ticket:\n  redisAddr: \"\"\n  redisClusterNodes: [r:1]\n  redeemPaths: [/ws]\n", "ticket: missing property 'mintPathSuffix'", ticketSecret},
		{"cluster without secret", clusterTickets, EnvTicketRecordSecret, nil},
		{"grant of an unknown mode", minimal + "routes:\n  allowedModes:\n    apps: [publik]\n", `routes.allowedModes.apps.0: value must be one of 'api-key', 'public', 'blocked', got "publik"`, nil},
		{"grant of the renamed mode none", minimal + "routes:\n  allowedModes:\n    apps: [none]\n", `got "none"`, nil},
		{"grant of jwt, which needs none", minimal + "routes:\n  allowedModes:\n    apps: [jwt]\n", `got "jwt"`, nil},
		{"grant in another case", minimal + "routes:\n  allowedModes:\n    apps: [Public]\n", `got "Public"`, nil},
		{"grant twice", minimal + "routes:\n  allowedModes:\n    apps: [public, public]\n", "routes.allowedModes.apps: items at 0 and 1 are equal", nil},
		{"grant not a list", minimal + "routes:\n  allowedModes:\n    apps: public\n", "routes.allowedModes.apps: got string, want array", nil},
		{"grant to a namespace that cannot exist", minimal + "routes:\n  allowedModes:\n    Apps_1: [public]\n", "routes.allowedModes: invalid propertyName 'Apps_1'", nil},
		{"unknown routes key", minimal + "routes:\n  modes: {}\n", "routes: additional properties 'modes' not allowed", nil},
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

func TestParseRefusesUnknownKeys(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, data, want string }{
		{"kebab-case key", minimal + "jwt:\n  issuer: i\n  jwks-url: https://idp/keys\n", "write jwksUrl instead of jwks-url"},
		{"kebab-case section", minimal + "api-key:\n  timeout: 1s\n", "write apiKey instead of api-key"},
		{"unknown key", minimal + "log:\n  format: json\n", "log: additional properties 'format' not allowed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, err := Parse([]byte(tc.data), env(nil))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, want an error containing %q", err, tc.want)
			}
		})
	}
}

func TestDeclarationsAreComplete(t *testing.T) {
	t.Parallel()
	keys := Keys()
	if len(keys) == 0 {
		t.Fatal("no key declared")
	}
	for _, k := range keys {
		if k.Doc == "" {
			t.Errorf("%s has no doc tag", k.Path)
		}
		if !strings.Contains(Reference(), k.Path) {
			t.Errorf("the reference lacks %s", k.Path)
		}
	}
	for _, e := range Environment() {
		if !strings.Contains(Reference(), e.Name) {
			t.Errorf("the reference lacks %s", e.Name)
		}
	}
	// Every literal default must parse, so a typo in a tag fails here and not at a start.
	var c Config
	if err := applyDefaults(&c, nil); err != nil {
		t.Fatal(err)
	}
}

// The declaration's allowed values are what the verifier supports, so the schema refuses nothing it could verify and
// passes nothing it would drop.
func TestAlgorithmsMatchTheVerifier(t *testing.T) {
	t.Parallel()
	f, ok := reflect.TypeFor[JWT]().FieldByName("Algorithms")
	if !ok {
		t.Fatal("no Algorithms field")
	}
	enum := strings.Fields(f.Tag.Get("enum"))
	if !slices.Equal(enum, jwt.Algorithms()) {
		t.Errorf("enum %q, the verifier supports %q", enum, jwt.Algorithms())
	}
	if err := jwt.CheckAlgorithms(strings.Fields(f.Tag.Get("default"))); err != nil {
		t.Errorf("default: %v", err)
	}
}

// The grantable modes are those the router routes to, so the configuration refuses every grant the router would
// refuse at start.
func TestAllowedModesMatchTheRouter(t *testing.T) {
	t.Parallel()
	f, ok := reflect.TypeFor[Routes]().FieldByName("AllowedModes")
	if !ok {
		t.Fatal("no AllowedModes field")
	}
	if enum := strings.Fields(f.Tag.Get("enum")); !slices.Equal(enum, authmode.Grantable()) {
		t.Errorf("enum %q, the router grants %q", enum, authmode.Grantable())
	}
	if !strings.Contains(f.Tag.Get("doc"), "gateway.envoyproxy.io/"+authmode.AnnotationKey) {
		t.Errorf("the doc does not name the annotation gateway.envoyproxy.io/%s", authmode.AnnotationKey)
	}
}

func TestSchemaDefaultsMatchTheDeclarations(t *testing.T) {
	t.Parallel()
	raw, err := json.Marshal(Schema())
	if err != nil {
		t.Fatal(err)
	}
	type prop struct {
		Default any `json:"default"`
		Items   struct {
			Enum []string `json:"enum"`
		} `json:"items"`
		MinItems int      `json:"minItems"`
		Enum     []string `json:"enum"`
	}
	var s struct {
		Required   []string `json:"required"`
		Properties struct {
			JWT struct {
				Properties struct {
					Algorithms prop `json:"algorithms"`
				} `json:"properties"`
			} `json:"jwt"`
			Ticket struct {
				Properties struct {
					RedisDB prop `json:"redisDb"`
				} `json:"properties"`
			} `json:"ticket"`
			Timeouts struct {
				Properties struct {
					Dependency prop `json:"dependency"`
				} `json:"properties"`
			} `json:"timeouts"`
		} `json:"properties"`
	}
	if err := json.Unmarshal(raw, &s); err != nil {
		t.Fatal(err)
	}
	if got := s.Properties.Timeouts.Properties.Dependency.Default; got != "2s" {
		t.Errorf("timeouts.dependency default %v, want 2s", got)
	}
	if got := s.Properties.Ticket.Properties.RedisDB.Default; got != 0.0 {
		t.Errorf("ticket.redisDb default %v, want 0", got)
	}
	algs := s.Properties.JWT.Properties.Algorithms
	if d, ok := algs.Default.([]any); !ok || len(d) != 1 || d[0] != "RS256" {
		t.Errorf("jwt.algorithms default %v, want [RS256]", algs.Default)
	}
	if algs.MinItems != 1 || algs.Enum != nil || !slices.Equal(algs.Items.Enum, jwt.Algorithms()) {
		t.Errorf("jwt.algorithms schema %+v: want minItems 1 and the enum on the items", algs)
	}
	if !slices.Equal(s.Required, []string{"jwt", "apiKey", "ticket"}) {
		t.Errorf("required sections %v", s.Required)
	}
}
