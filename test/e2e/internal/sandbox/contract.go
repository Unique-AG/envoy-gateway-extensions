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
	// AppRepoService is the app repository the API-key plugin calls.
	AppRepoService = "node-app-repository"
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

	// IdP mock service, reached through the IdP host without plugins.
	TokenPath = "/sandbox/token"
	// POST signs with a new key from then on and keeps the replaced one published, without a restart.
	RotateKeyPath = "/sandbox/rotate-key"

	// Body of the backend's /metrics: seeing it proves the block route failed.
	BackendMetricsMarker = "sandbox-backend-metrics-reached"

	// Upload limit of the backend (MOCK_UPLOAD_LIMIT default).
	UploadLimit = 512 << 20
)

// Probe routes of the other backend apps (the web app has none).
const (
	EchoV2ProbePath = "/sandbox-echo-v2/probe"
	StreamProbePath = "/sandbox-stream/probe"
)

// ProbePaths are the probe routes the apps stage enables on the services host.
var ProbePaths = []string{EchoProbePath, EchoV2ProbePath, StreamProbePath}

// ReadyPath is the probe route the readiness wait polls.
const ReadyPath = EchoProbePath

// Identity and roles minted by the IdP mock service. The roles claim uses the
// project ID of the sandbox plugin config.
const (
	UserID        = "sandbox-user-1"
	CompanyID     = "sandbox-company"
	CompanyName   = "Sandbox Company"
	CompanyDomain = "sandbox.test"
	OtherUserID   = "sandbox-user-2"
)

// Token variants of POST /sandbox/token.
const (
	VariantValid       = "valid"
	VariantExpired     = "expired"
	VariantNotYetValid = "not-yet-valid"
	VariantHS256Public = "hs256-public-key"
	VariantUnknownKey  = "unknown-key"
	VariantUnknownIss  = "unknown-issuer"
)

// API-key fixture of the app-repository mock service.
const (
	APIKeyCompany      = "sandbox-company"
	APIKeyApp          = "sandbox-app"
	APIKeyValid        = "sandbox-valid-key"
	APIKeyRevoked      = "sandbox-revoked-key"
	APIKeyOtherCompany = "sandbox-other-company-key"
	APIKeyUnknown      = "sandbox-unknown-key"
	APIKeyRolesHeader  = "api.read,api.write"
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
