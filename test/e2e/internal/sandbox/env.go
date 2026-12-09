package sandbox

import (
	"bytes"
	"context"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"k8s.io/client-go/kubernetes"
)

const maxBody = 4 << 20

// Env is the configured suite: where the gateway is, how to reach it and
// which CA to trust. Tests get it with Get.
type Env struct {
	Cfg    Config
	Path   DialPath
	Roots  *x509.CertPool
	client *http.Client

	kubeOnce sync.Once
	kube     kubernetes.Interface
	kubeErr  error
}

// Setup loads the config, the CA and the dial path, logs the path, and waits
// until the probe route answers 200.
func Setup(ctx context.Context, getenv func(string) string, resolver Resolver, logf func(string, ...any)) (*Env, error) {
	cfg, err := LoadConfig(getenv)
	if err != nil {
		return nil, err
	}
	roots, err := LoadCA(ctx, cfg, func() (kubernetes.Interface, error) { return KubeClient(cfg.KubeContext) })
	if err != nil {
		return nil, err
	}
	path, err := ChooseDialPath(ctx, cfg, resolver)
	if err != nil {
		return nil, err
	}
	logf("sandbox suite: %s", path)
	env := &Env{Cfg: cfg, Path: path, Roots: roots, client: NewHTTPClient(path, roots, true)}
	readyURL := cfg.URL(cfg.Hosts.Services, ReadyPath)
	if err := WaitReady(ctx, env.client, readyURL, cfg.ReadyTimeout, 2*time.Second); err != nil {
		return nil, fmt.Errorf("gateway not ready (%s): %w", path, err)
	}
	return env, nil
}

var (
	setupOnce sync.Once
	shared    *Env
	setupErr  error
)

// Get returns the suite environment, setting it up on first use. A setup
// failure ends the test binary with one message instead of failing every test.
func Get(tb testing.TB) *Env {
	tb.Helper()
	setupOnce.Do(func() {
		shared, setupErr = Setup(context.Background(), os.Getenv, net.DefaultResolver, log.Printf)
	})
	if setupErr != nil {
		fmt.Fprintf(os.Stderr, "sandbox suite setup failed: %v\n", setupErr)
		os.Exit(1)
	}
	return shared
}

// Run records the test under its test ID with the known-findings rule.
func (e *Env) Run(t *testing.T, id string, body func(r *Recorder)) {
	t.Helper()
	Record(t, id, e.Cfg.KnownFindings[id], body)
}

// Long skips a long test under -short.
func Long(t *testing.T) {
	t.Helper()
	if testing.Short() {
		t.Skip("long test: skipped with -short")
	}
}

// Kube returns the client for E2E_KUBE_CONTEXT or skips the test naming it.
func (e *Env) Kube(r *Recorder) kubernetes.Interface {
	r.Helper()
	if e.Cfg.KubeContext == "" {
		r.Skipf("%v: this test needs cluster access", ErrNoKubeContext)
	}
	e.kubeOnce.Do(func() { e.kube, e.kubeErr = KubeClient(e.Cfg.KubeContext) })
	if e.kubeErr != nil {
		r.Fatalf("kube client: %v", e.kubeErr)
	}
	return e.kube
}

// Client is the shared keep-alive client.
func (e *Env) Client() *http.Client { return e.client }

// FreshClient opens a new connection per request.
func (e *Env) FreshClient() *http.Client { return NewHTTPClient(e.Path, e.Roots, false) }

// Request is one call through the gateway.
type Request struct {
	Method        string
	Host          string
	Path          string // with query
	Header        http.Header
	Body          io.Reader
	ContentLength int64
	Client        *http.Client  // nil: the shared client
	Timeout       time.Duration // 0: 30 s
}

// Response is a fully read answer.
type Response struct {
	Status int
	Header http.Header
	Body   []byte
}

// Echo decodes the body as the backend's echo; false means the backend did
// not answer (the gateway did).
func (r Response) Echo() (Echo, bool) {
	var e Echo
	if err := json.Unmarshal(r.Body, &e); err != nil || e.Instance == "" || e.Headers == nil {
		return Echo{}, false
	}
	return e, true
}

// Do sends req; transport errors are returned, not recorded.
func (e *Env) Do(ctx context.Context, req Request) (Response, error) {
	if req.Method == "" {
		req.Method = http.MethodGet
	}
	if req.Timeout == 0 {
		req.Timeout = 30 * time.Second
	}
	client := req.Client
	if client == nil {
		client = e.client
	}
	ctx, cancel := context.WithTimeout(ctx, req.Timeout)
	defer cancel()
	hreq, err := http.NewRequestWithContext(ctx, req.Method, e.Cfg.URL(req.Host, req.Path), req.Body)
	if err != nil {
		return Response{}, fmt.Errorf("request %s %s: %w", req.Method, req.Path, err)
	}
	if req.ContentLength > 0 {
		hreq.ContentLength = req.ContentLength
	}
	for k, vs := range req.Header {
		for _, v := range vs {
			hreq.Header.Add(k, v)
		}
	}
	resp, err := client.Do(hreq)
	if err != nil {
		return Response{}, fmt.Errorf("gateway request: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBody))
	if err != nil {
		return Response{}, fmt.Errorf("reading %s %s: %w", req.Method, req.Path, err)
	}
	return Response{Status: resp.StatusCode, Header: resp.Header, Body: body}, nil
}

// MustDo is Do that stops the test on a transport error.
func (e *Env) MustDo(r *Recorder, req Request) Response {
	r.Helper()
	resp, err := e.Do(r.Context(), req)
	if err != nil {
		r.Fatalf("%s %s%s: %v", or(req.Method, "GET"), req.Host, req.Path, err)
	}
	return resp
}

// MustEcho calls the backend and stops the test unless it answers 200 with an echo.
func (e *Env) MustEcho(r *Recorder, req Request) Echo {
	r.Helper()
	resp := e.MustDo(r, req)
	echo, ok := resp.Echo()
	if resp.Status != http.StatusOK || !ok {
		r.Fatalf("%s%s: want 200 from the backend, got %d %s", req.Host, req.Path, resp.Status, Snippet(resp.Body))
	}
	return echo
}

// Token mints a token from the IdP mock service through the IdP host.
func (e *Env) Token(r *Recorder, tr TokenRequest) string {
	r.Helper()
	body, err := json.Marshal(tr)
	if err != nil {
		r.Fatalf("token request: %v", err)
	}
	resp := e.MustDo(r, Request{
		Method: http.MethodPost, Host: e.Cfg.Hosts.IdP, Path: TokenPath,
		Header: http.Header{"Content-Type": {"application/json"}}, Body: bytes.NewReader(body),
	})
	var tok TokenResponse
	if resp.Status != http.StatusOK || json.Unmarshal(resp.Body, &tok) != nil || tok.Token == "" {
		r.Fatalf("minting a %s token: %d %s", tr.Variant, resp.Status, Snippet(resp.Body))
	}
	return tok.Token
}

// ValidToken mints a valid token for the sandbox user with the given roles.
func (e *Env) ValidToken(r *Recorder, roles ...string) string {
	r.Helper()
	tr := DefaultTokenRequest()
	tr.Roles = roles
	return e.Token(r, tr)
}

// UnsignedToken builds an alg=none token with the claims of a valid token.
func (e *Env) UnsignedToken() string {
	enc := base64.RawURLEncoding
	header, _ := json.Marshal(map[string]string{"alg": "none", "typ": "JWT"})
	now := time.Now().Unix()
	claims, _ := json.Marshal(map[string]any{
		"iss":                                   "https://" + e.Cfg.Hosts.IdP,
		"sub":                                   UserID,
		"iat":                                   now,
		"exp":                                   now + 3600,
		"urn:zitadel:iam:user:resourceowner:id": CompanyID,
		"urn:zitadel:iam:user:resourceowner:name":           CompanyName,
		"urn:zitadel:iam:user:resourceowner:primary_domain": CompanyDomain,
	})
	return enc.EncodeToString(header) + "." + enc.EncodeToString(claims) + "."
}

// Bearer returns an Authorization header for token.
func Bearer(token string) http.Header {
	return http.Header{"Authorization": {"Bearer " + token}}
}

// APIKeyHeader returns the headers of an API-key call for the fixture company and app.
func APIKeyHeader(key string) http.Header {
	h := http.Header{"X-App-Id": {APIKeyApp}, "X-Company-Id": {APIKeyCompany}}
	if key != "" {
		h.Set("Authorization", "Bearer "+key)
	}
	return h
}

// ExpectRejected checks that the gateway refused a request on its own: 401 or 403, a short generic body without the
// credential, and no backend answer. The status is logged so the gateway's real behaviour stays visible.
func ExpectRejected(r *Recorder, what string, resp Response, credential string) {
	r.Helper()
	r.Logf("%s: gateway answered %d %s", what, resp.Status, Snippet(resp.Body))
	if resp.Status != http.StatusUnauthorized && resp.Status != http.StatusForbidden {
		r.Errorf("%s: want 401 or 403, got %d", what, resp.Status)
	}
	if _, ok := resp.Echo(); ok {
		r.Errorf("%s: the backend answered, the request was not stopped at the gateway", what)
	}
	if len(resp.Body) > 512 {
		r.Errorf("%s: rejection body is %d bytes, want a short generic message", what, len(resp.Body))
	}
	if credential != "" && bytes.Contains(resp.Body, []byte(credential)) {
		r.Errorf("%s: rejection body echoes the credential", what)
	}
	lower := strings.ToLower(string(resp.Body))
	for _, detail := range []string{"expired", "signature", "issuer", "algorithm", "revoked", "kid"} {
		if strings.Contains(lower, detail) {
			r.Errorf("%s: rejection body names the reason (%q), want a generic message", what, detail)
		}
	}
}

// SpoofHeaders sets each of names to "spoofed-<name>" on h (a new header when nil) and returns it.
func SpoofHeaders(h http.Header, names ...string) http.Header {
	if h == nil {
		h = http.Header{}
	}
	for _, n := range names {
		h.Set(n, "spoofed-"+n)
	}
	return h
}

// ExpectSpoofedHeadersDropped checks that the backend answered on route and got no SpoofHeaders value of names.
// leakIsKnown records a leak with Findingf; a missing backend answer is always an Errorf.
func ExpectSpoofedHeadersDropped(r *Recorder, route string, resp Response, leakIsKnown bool, names ...string) {
	r.Helper()
	echo, ok := resp.Echo()
	if resp.Status != http.StatusOK || !ok {
		r.Errorf("%s: want 200 from the backend, got %d %s", route, resp.Status, Snippet(resp.Body))
		return
	}
	report := r.Errorf
	if leakIsKnown {
		report = r.Findingf
	}
	for _, n := range names {
		for _, v := range echo.Values(n) {
			if strings.Contains(v, "spoofed-") {
				report("%s: client copy of %s reached the backend (%q)", route, n, v)
			}
		}
	}
}

// ExpectClientIPNotSpoofed checks the client IP the backend saw against the spoofed value the client sent in
// X-Real-IP and X-Forwarded-For. Only a spoofed leftmost X-Forwarded-For may be a known finding.
func ExpectClientIPNotSpoofed(r *Recorder, echo Echo, spoofed string) {
	r.Helper()
	xff, realIP := strings.Join(echo.Values("X-Forwarded-For"), ","), echo.Header("X-Real-IP")
	r.Logf("backend saw X-Forwarded-For %q, X-Real-IP %q, remote %s", xff, realIP, echo.RemoteAddr)
	if strings.TrimSpace(realIP) == spoofed {
		r.Errorf("X-Real-IP at the backend is the spoofed %s", spoofed)
	}
	if leftmost := strings.TrimSpace(strings.Split(xff, ",")[0]); leftmost == spoofed {
		r.Findingf("the leftmost X-Forwarded-For at the backend is the spoofed %s (%q)", spoofed, xff)
	}
}

// Snippet shortens a body for messages.
func Snippet(body []byte) string {
	s := strings.TrimSpace(string(body))
	if len(s) > 200 {
		s = s[:200] + "…"
	}
	if s == "" {
		return "(empty body)"
	}
	return s
}
