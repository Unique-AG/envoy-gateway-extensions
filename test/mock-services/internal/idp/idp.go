// Package idp is a mock identity provider shaped like the Zitadel instance the gateway validates tokens against: a
// JWKS endpoint, a discovery document, a token endpoint that also issues deliberately broken tokens and a key rotation.
package idp

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"fmt"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"

	"github.com/Unique-AG/envoy-gateway-extensions/test/mock-services/internal/httpjson"
)

// Config holds the identity provider settings.
type Config struct {
	// Issuer is the iss claim and the base of the discovery document.
	Issuer string
	// UnknownIssuer is the iss of the unknown-issuer variant, one the gateway does not trust.
	UnknownIssuer string
	// ProjectID selects the roles claim urn:zitadel:iam:org:project:<id>:roles.
	ProjectID string
}

// Server issues and publishes the signing keys. Keys are generated at start,
// so tokens do not survive a restart; run a single replica.
type Server struct {
	cfg      Config
	host     string // of the issuer: the instance this server is
	otherKey *rsa.PrivateKey

	mu       sync.RWMutex
	current  signingKey
	previous *signingKey // published until the next rotation, as an issuer keeps a replaced key for its tokens
}

type signingKey struct {
	key    *rsa.PrivateKey
	kid    string
	pubPEM []byte
}

func newSigningKey() (signingKey, error) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return signingKey{}, fmt.Errorf("generate signing key: %w", err)
	}
	der, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	if err != nil {
		return signingKey{}, fmt.Errorf("encode public key: %w", err)
	}
	sum := sha256.Sum256(der)
	return signingKey{
		key:    key,
		kid:    base64.RawURLEncoding.EncodeToString(sum[:12]),
		pubPEM: pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}),
	}, nil
}

// New generates the signing key and the key that is never published.
func New(cfg Config) (*Server, error) {
	issuer, err := url.Parse(cfg.Issuer)
	if err != nil || issuer.Hostname() == "" {
		return nil, fmt.Errorf("issuer %q has no host", cfg.Issuer)
	}
	current, err := newSigningKey()
	if err != nil {
		return nil, err
	}
	other, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return nil, fmt.Errorf("generate unpublished key: %w", err)
	}
	return &Server{cfg: cfg, host: strings.ToLower(issuer.Hostname()), otherKey: other, current: current}, nil
}

// PublicKeyPEM returns the current signing key's public half in PEM form.
func (s *Server) PublicKeyPEM() []byte { return s.signing().pubPEM }

func (s *Server) signing() signingKey {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.current
}

// Rotate signs from now on with a new key and keeps the replaced one published, without a restart: a gateway that
// cached the key set sees only an unknown kid. It returns the new kid.
func (s *Server) Rotate() (string, error) {
	next, err := newSigningKey()
	if err != nil {
		return "", err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	replaced := s.current
	s.current, s.previous = next, &replaced
	return next.kid, nil
}

// ServeHTTP routes the identity provider endpoints.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case "/oauth/v2/keys":
		s.jwks(w, r)
	case "/.well-known/openid-configuration":
		s.discovery(w, r)
	case "/sandbox/token":
		s.token(w, r)
	case "/sandbox/rotate-key":
		s.rotate(w, r)
	case "/healthz":
		httpjson.Healthz(w, r)
	default:
		httpjson.Write(w, http.StatusNotFound, map[string]string{"error": "not found", "path": r.URL.Path})
	}
}

// jwks publishes the key set to requests for this instance only, as Zitadel picks its instance by host: an in-cluster
// caller must name the public host in Forwarded, which takes precedence over Host.
func (s *Server) jwks(w http.ResponseWriter, r *http.Request) {
	if host := requestHost(r); host != s.host {
		httpjson.Write(w, http.StatusNotFound, map[string]string{"error": "unknown instance", "host": host})
		return
	}
	s.mu.RLock()
	published := []signingKey{s.current}
	if s.previous != nil {
		published = append(published, *s.previous)
	}
	s.mu.RUnlock()
	keys := make([]map[string]string, 0, len(published))
	for _, k := range published {
		keys = append(keys, map[string]string{
			"use": "sig",
			"kty": "RSA",
			"kid": k.kid,
			"alg": "RS256",
			"n":   base64.RawURLEncoding.EncodeToString(k.key.N.Bytes()),
			"e":   base64.RawURLEncoding.EncodeToString(big.NewInt(int64(k.key.E)).Bytes()),
		})
	}
	httpjson.Write(w, http.StatusOK, map[string]any{"keys": keys})
}

func (s *Server) rotate(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		httpjson.Write(w, http.StatusMethodNotAllowed, map[string]string{"error": "use POST"})
		return
	}
	kid, err := s.Rotate()
	if err != nil {
		httpjson.Write(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	httpjson.Write(w, http.StatusOK, map[string]string{"kid": kid})
}

// requestHost is the host a request is meant for: the first host= of Forwarded (RFC 7239), else Host, without port.
func requestHost(r *http.Request) string {
	host := r.Host
	for _, element := range strings.FieldsFunc(r.Header.Get("Forwarded"), func(c rune) bool { return c == ',' || c == ';' }) {
		name, value, ok := strings.Cut(strings.TrimSpace(element), "=")
		if ok && strings.EqualFold(name, "host") {
			host = strings.Trim(value, `"`)
			break
		}
	}
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	return strings.ToLower(host)
}

func (s *Server) discovery(w http.ResponseWriter, _ *http.Request) {
	httpjson.Write(w, http.StatusOK, map[string]any{
		"issuer":                                s.cfg.Issuer,
		"jwks_uri":                              s.cfg.Issuer + "/oauth/v2/keys",
		"id_token_signing_alg_values_supported": []string{"RS256"},
		"response_types_supported":              []string{"id_token"},
		"subject_types_supported":               []string{"public"},
	})
}
