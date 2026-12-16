package sandbox

import (
	"net/http"
	"strings"
	"time"
)

// Routes of the sandbox apps as the gateway exposes them. The apps stage owns
// the routes; this is the one place the suite names them.
const (
	EchoApp    = "sandbox-echo"
	EchoV2App  = "sandbox-echo-v2"
	StreamApp  = "sandbox-stream"
	WebApp     = "sandbox-web"
	IdPService = "zitadel"
	// APIKeyValidatorService is the API key validator mock service the gateway asks to validate API keys.
	APIKeyValidatorService = "api-key-validator"
	// GatewayNamespace holds the gateway pods; backends admit app.kubernetes.io/name=gateway from it only.
	GatewayNamespace = "system"
	IdPPort          = 8080
	IdPKeysPath      = "/oauth/v2/keys"
	// MockHealthPath answers on every mock service whatever the host, unlike the key set.
	MockHealthPath = "/healthz"

	// sandbox-echo default route: JWT plugin, strip-path.
	EchoPath       = "/sandbox-echo/echo"
	GraphQLPath    = "/sandbox-echo/graphql"
	TicketMintPath = "/sandbox-echo/auth/ticket"
	WSEchoPath     = "/sandbox-echo/ws/echo"
	EchoSlowPath   = "/sandbox-echo/slow"
	EchoSSEPath    = "/sandbox-echo/sse"
	EchoUploadPath = "/sandbox-echo/upload"
	BlockedPath    = "/sandbox-echo/metrics"
	EchoProbePath  = "/sandbox-echo/probe"

	// sandbox-echo versioned route: API-key plugin, /public kept by the rewrite.
	VersionedEchoPath  = "/public/sandbox-echo/echo"
	APIVersionHeader   = "x-api-version"
	APIVersionV2       = "2026-03-01"
	VersionedPathAtApp = "/public/echo"

	// sandbox-echo scoped route: no auth, exact paths rewritten to /scoped/<path>.
	ScopedEchoPath   = "/scoped/sandbox-echo/echo"
	ScopedUploadPath = "/scoped/sandbox-echo/upload"
	ScopedEchoAtApp  = "/scoped/echo"

	// sandbox-stream default route: JWT plugin, one-hour read timeout.
	StreamSSEPath  = "/sandbox-stream/sse"
	StreamSlowPath = "/sandbox-stream/slow"

	// sandbox-web on the web host: no auth, Upgrade stripped, root redirect.
	WebEchoPath = "/sandbox-web/echo"
	WebWSPath   = "/sandbox-web/ws/echo"

	// sandbox-echo routes that answer without credentials, one per kind a deployment opts out: an MCP host, SCIM, webhooks
	// and the root .well-known. The backend sees the prefix replaced by /echo/<kind>. MCPAdminPath is on the MCP host
	// too and stays protected.
	MCPPath       = "/mcp"
	MCPAdminPath  = "/mcp-admin"
	SCIMPath      = "/scim"
	WebhookPath   = "/webhooks"
	WellKnownPath = "/.well-known"

	// IdP mock service, reached through the IdP host without plugins.
	TokenPath = "/sandbox/token"
	// POST signs with a new key from then on and keeps the replaced one published, without a restart.
	RotateKeyPath = "/sandbox/rotate-key"

	// Body of the backend's /metrics: seeing it proves the block route failed.
	BackendMetricsMarker = "sandbox-backend-metrics-reached"

	// Upload limit of the backend (MOCK_UPLOAD_LIMIT default).
	UploadLimit = 512 << 20

	// sandbox-stream scoped upload route: no auth, an upload limit of 4 GiB (MOCK_UPLOAD_LIMIT of the release), for the
	// largest uploads T-42 tries.
	StreamUploadPath  = "/scoped/sandbox-stream/upload"
	StreamUploadLimit = 4 << 30
)

// Auth modes a route chooses with the annotation GATEWAY_ROUTE_MODE_ANNOTATION names, and the namespace the route mode
// tests create their routes in, on hosts of the wildcard listener, with the echo app's Service as backend.
const (
	RouteModeJWT     = "jwt"
	RouteModeAPIKey  = "api-key"
	RouteModePublic  = "public"
	RouteModeBlocked = "blocked"
	RouteNamespace   = "apps"
	EchoServicePort  = 80
)

// GRPCEchoPrefix names the response header in which the echo app's gRPC health service returns each x- header of a call
// (GRPCEchoPrefix of the backend in test/mock-services).
const GRPCEchoPrefix = "echo-"

// WildcardHost is a host of the Gateway's wildcard listener, *.wild.<domain>.
func WildcardHost(domain, label string) string { return label + ".wild." + domain }

// Probe routes of the other backend apps (the web app has none).
const (
	EchoV2ProbePath = "/sandbox-echo-v2/probe"
	StreamProbePath = "/sandbox-stream/probe"
)

// ProbePaths are the probe routes the apps stage enables on the services host.
var ProbePaths = []string{EchoProbePath, EchoV2ProbePath, StreamProbePath}

// ReadyPath is the probe route the readiness wait polls.
const ReadyPath = EchoProbePath

// Identity and roles of the tokens, minted by the IdP mock service or provisioned at a real identity provider. The
// roles claim uses the project ID of the sandbox plugin config.
const (
	UserID        = "sandbox-user-1"
	CompanyID     = "sandbox-company"
	CompanyName   = "Sandbox Company"
	CompanyDomain = "sandbox.test"
	OtherUserID   = "sandbox-user-2"
	ProjectID     = "000000000000000001"
)

// CapabilityMockIdP in E2E_CAPABILITIES says the identity provider is the IdP mock service, which mints any token on
// request, bad ones included. Without it the suite takes tokens from a real identity provider.
const CapabilityMockIdP = "mock-idp"

// CapabilityCoexistence in E2E_CAPABILITIES says two gateways serve every route side by side, each on an address of its
// own (GATEWAY_PRIMARY_ADDR, GATEWAY_SECONDARY_ADDR), and GATEWAY_SHIFT_COMMAND moves new connections between them.
const CapabilityCoexistence = "coexistence"

// TokenEndpointPath is the OAuth token endpoint of a real identity provider (Zitadel), on the IdP host.
const TokenEndpointPath = "/oauth/v2/token"

// MachineUser is an identity a real identity provider holds for the suite. Zitadel grants a user one role set per
// project, so every role set a test asks for has a user of its own; the IdP module's setup run provisions the same list.
type MachineUser struct {
	ID    string   // user ID, so the token's sub, and the client ID of its client credentials
	Sub   string   // the user a test asks for
	Roles []string // the role set a test asks for, sorted
}

// MachineUsers are the only identities a test may ask a real identity provider for. Only the users without extra role
// sets carry the contract's user IDs, so a test that checks x-user-id asks for one of those.
var MachineUsers = []MachineUser{
	{ID: UserID, Sub: UserID},
	{ID: OtherUserID, Sub: OtherUserID, Roles: []string{"viewer"}},
	{ID: "sandbox-user-admin", Sub: UserID, Roles: []string{"admin"}},
	{ID: "sandbox-user-all-roles", Sub: UserID, Roles: []string{"admin", "chat.user", "viewer"}},
}

// MockIdPCase is a test, or a part of one, that only the IdP mock service can run.
type MockIdPCase struct {
	Case   string
	Reason string
}

// MockIdPOnly are the only cases that may skip without the mock; the table "Tests that need the mock IdP" of the
// suite's README lists the same.
var MockIdPOnly = []MockIdPCase{
	{"T-02 expired token", "a real identity provider mints no expired token, and forging one takes its private key"},
	{"T-02 not-yet-valid token", "a real identity provider mints no token that becomes valid later, and forging one takes its private key"},
	{"T-02 unknown issuer", "a valid signature on a foreign issuer takes the trusted identity provider's private key"},
	{"T-27", "rotates the signing key on request, which only the mock offers"},
	{"T-28 key-set outages", "need a signing key the gateway never fetched, which the mock gets by a restart"},
	{"T-54", "the sandbox's identity provider adds the company claims to every token; only the mock mints one without them"},
}

// Token variants of POST /sandbox/token.
const (
	VariantValid       = "valid"
	VariantExpired     = "expired"
	VariantNotYetValid = "not-yet-valid"
	VariantHS256Public = "hs256-public-key"
	VariantUnknownKey  = "unknown-key"
	VariantUnknownIss  = "unknown-issuer"
	VariantNoCompany   = "no-company"
)

// API-key fixture of the API key validator mock service.
const (
	APIKeyCompany = "sandbox-company"
	APIKeyApp     = "sandbox-app"
	// APIKeyAppWithoutKey is an app the validator knows no key for: it answers 404, a wrong key 422.
	APIKeyAppWithoutKey = "sandbox-app-without-key"
	APIKeyValid         = "sandbox-valid-key"
	APIKeyRevoked       = "sandbox-revoked-key"
	APIKeyOtherCompany  = "sandbox-other-company-key"
	APIKeyUnknown       = "sandbox-unknown-key"
	APIKeyRolesHeader   = "api.read,api.write"
	// Valid keys whose answer carries no roles, or roles in a shape the gateway cannot use: x-user-roles stays unset.
	APIKeyNoRoles       = "sandbox-no-roles-key"
	APIKeyUnusableRoles = "sandbox-unusable-roles-key"
)

// IdentityHeaders are the headers the gateway sets from a token, ticket or API key.
var IdentityHeaders = []string{"x-user-id", "x-company-id", "x-company-name", "x-company-domain", "x-user-roles"}

// Echo is the backend's answer on /echo/*.
type Echo struct {
	Method     string      `json:"method"`
	Path       string      `json:"path"`
	RawQuery   string      `json:"rawQuery"`
	Headers    http.Header `json:"headers"`
	RemoteAddr string      `json:"remoteAddr"`
	Instance   string      `json:"instance"`
	Body       string      `json:"body"`
}

// Header returns the first value of name, case-insensitively.
func (e Echo) Header(name string) string {
	if v := e.Values(name); len(v) > 0 {
		return v[0]
	}
	return ""
}

// Has reports whether the backend received name at all.
func (e Echo) Has(name string) bool { return len(e.Values(name)) > 0 }

// Values returns every value of name, case-insensitively.
func (e Echo) Values(name string) []string {
	var out []string
	for k, v := range e.Headers {
		if strings.EqualFold(k, name) {
			out = append(out, v...)
		}
	}
	return out
}

// RemoteIP is the IP part of RemoteAddr: the gateway pod that proxied.
func (e Echo) RemoteIP() string {
	addr := e.RemoteAddr
	if i := strings.LastIndex(addr, ":"); i >= 0 {
		addr = addr[:i]
	}
	return strings.Trim(addr, "[]")
}

// Me is the identity the GraphQL handlers report.
type Me struct {
	UserID    string   `json:"userId"`
	CompanyID string   `json:"companyId"`
	Roles     []string `json:"roles"`
}

// GraphQLQueryMe asks the backend for the identity headers it received.
const GraphQLQueryMe = "{ me { userId companyId roles } }"

// GraphQLSubscriptionMe subscribes to the identity events.
const GraphQLSubscriptionMe = "subscription { me { userId companyId roles } }"

// WSAck is the connection_ack payload and the first /ws/echo message: what
// the backend saw on the upgrade request.
type WSAck struct {
	Headers    http.Header `json:"headers"`
	RawQuery   string      `json:"rawQuery"`
	Instance   string      `json:"instance"`
	RemoteAddr string      `json:"remoteAddr"`
}

// Echo views the ack as an Echo for header lookups.
func (a WSAck) Echo() Echo {
	return Echo{Headers: a.Headers, RawQuery: a.RawQuery, Instance: a.Instance, RemoteAddr: a.RemoteAddr}
}

// SubscriptionEvent is the payload of each graphql-transport-ws next message.
type SubscriptionEvent struct {
	Data struct {
		Me  Me  `json:"me"`
		Seq int `json:"seq"`
	} `json:"data"`
	Received time.Time `json:"-"` // when the client read it off the connection
}

// SSEEvent is the data of each /sse event.
type SSEEvent struct {
	Seq        int       `json:"seq"`
	Instance   string    `json:"instance"`
	RemoteAddr string    `json:"remoteAddr"`
	Received   time.Time `json:"-"` // when the client read it off the connection
}

// UploadResult is the 200 answer of PUT /upload.
type UploadResult struct {
	Bytes int64 `json:"bytes"`
}

// UploadRejected is the backend's own 413 answer, so a gateway 413 is told apart.
type UploadRejected struct {
	Error string `json:"error"`
	Limit int64  `json:"limit"`
}

// TokenRequest is the body of POST /sandbox/token; no roles means no roles claim.
type TokenRequest struct {
	Variant       string   `json:"variant"`
	Sub           string   `json:"sub"`
	CompanyID     string   `json:"companyId"`
	CompanyName   string   `json:"companyName"`
	CompanyDomain string   `json:"companyDomain"`
	Roles         []string `json:"roles,omitempty"`
	Exp           int64    `json:"exp,omitempty"`
}

// TokenResponse is the answer of POST /sandbox/token.
type TokenResponse struct {
	Token string `json:"token"`
}

// DefaultTokenRequest is a valid token for the sandbox user without roles.
func DefaultTokenRequest() TokenRequest {
	return TokenRequest{
		Variant:       VariantValid,
		Sub:           UserID,
		CompanyID:     CompanyID,
		CompanyName:   CompanyName,
		CompanyDomain: CompanyDomain,
	}
}

// TicketResponse is the mint answer of the WebSocket ticket endpoint.
type TicketResponse struct {
	Ticket    string `json:"ticket"`
	ExpiresIn int    `json:"expires_in"`
}

// OptOutRoute is a route that answers without credentials: its host, the path that selects it and the path the backend
// sees for a request to Path + "/probe".
type OptOutRoute struct {
	Name string
	Host func(Hosts) string
	Path string
	// AtApp is the path at the backend for the request path Path + "/probe".
	AtApp string
}

// OptOutRoutes are the routes the sandbox opts out of authentication.
var OptOutRoutes = []OptOutRoute{
	{"MCP host", func(h Hosts) string { return h.MCP }, MCPPath, "/echo/probe"},
	{"SCIM", func(h Hosts) string { return h.Services }, SCIMPath, "/echo/scim/probe"},
	{"webhook", func(h Hosts) string { return h.Services }, WebhookPath, "/echo/webhooks/probe"},
	{".well-known", func(h Hosts) string { return h.Services }, WellKnownPath, "/echo/well-known/probe"},
}
