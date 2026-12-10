// Package idp is a mock identity provider shaped like the Zitadel instance the gateway validates tokens against: a
// JWKS endpoint, a discovery document and a token endpoint that also issues deliberately broken tokens.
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
	"net/http"

	"github.com/Unique-AG/envoy-gateway-extensions/test/mock-services/internal/httpjson"
)

// Defaults match the Kong plugin configuration these services are tested with (issuer host
// and project ID).
const (
	DefaultIssuer    = "https://id.127.0.0.1.nip.io"
	DefaultProjectID = "000000000000000001"
)

// Config holds the identity provider settings.
type Config struct {
	// Issuer is the iss claim and the base of the discovery document.
	Issuer string
	// ProjectID selects the roles claim urn:zitadel:iam:org:project:<id>:roles.
	ProjectID string
}

// Server issues and publishes the signing keys. Keys are generated at start,
// so tokens do not survive a restart; run a single replica.
type Server struct {
	cfg      Config
	key      *rsa.PrivateKey
	kid      string
	otherKey *rsa.PrivateKey
	pubPEM   []byte
}

// New generates the signing key and the key that is never published.
func New(cfg Config) (*Server, error) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return nil, fmt.Errorf("generate signing key: %w", err)
	}
	other, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return nil, fmt.Errorf("generate unpublished key: %w", err)
	}
	der, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	if err != nil {
		return nil, fmt.Errorf("encode public key: %w", err)
	}
	sum := sha256.Sum256(der)
	return &Server{
		cfg:      cfg,
		key:      key,
		kid:      base64.RawURLEncoding.EncodeToString(sum[:12]),
		otherKey: other,
		pubPEM:   pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}),
	}, nil
}

// PublicKeyPEM returns the published key in PEM form.
func (s *Server) PublicKeyPEM() []byte { return s.pubPEM }

// ServeHTTP routes the identity provider endpoints.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case "/oauth/v2/keys":
		s.jwks(w, r)
	case "/.well-known/openid-configuration":
		s.discovery(w, r)
	case "/sandbox/token":
		s.token(w, r)
	case "/healthz":
		httpjson.Healthz(w, r)
	default:
		httpjson.Write(w, http.StatusNotFound, map[string]string{"error": "not found", "path": r.URL.Path})
	}
}

func (s *Server) jwks(w http.ResponseWriter, _ *http.Request) {
	pub := s.key.PublicKey
	httpjson.Write(w, http.StatusOK, map[string]any{"keys": []map[string]string{{
		"use": "sig",
		"kty": "RSA",
		"kid": s.kid,
		"alg": "RS256",
		"n":   base64.RawURLEncoding.EncodeToString(pub.N.Bytes()),
		"e":   base64.RawURLEncoding.EncodeToString(big.NewInt(int64(pub.E)).Bytes()),
	}}})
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
