// Package apikeyvalidator stands in for the API key validator the gateway asks to
// validate API keys. The keys are a committed fixture, not real credentials.
package apikeyvalidator

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"net/http"

	"github.com/Unique-AG/envoy-gateway-extensions/test/mock-services/internal/httpjson"
)

//go:embed keys.json
var fixture []byte

// Key is one fixture entry: an API key bound to one company. Roles is passed on as written, so the fixture can hold
// keys without roles or with roles in a shape the gateway cannot use.
type Key struct {
	APIKey    string          `json:"apiKey"`
	CompanyID string          `json:"companyId"`
	Roles     json.RawMessage `json:"roles,omitempty"`
	Revoked   bool            `json:"revoked"`
}

// Server answers GET /api-keys/validate.
type Server struct {
	keys map[string]Key
}

// New loads the committed key fixture.
func New() (*Server, error) {
	var doc struct {
		Keys []Key `json:"keys"`
	}
	if err := json.Unmarshal(fixture, &doc); err != nil {
		return nil, fmt.Errorf("parse key fixture: %w", err)
	}
	keys := make(map[string]Key, len(doc.Keys))
	for _, key := range doc.Keys {
		keys[key.APIKey] = key
	}
	return &Server{keys: keys}, nil
}

// ServeHTTP routes the API key validator endpoints.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case "/api-keys/validate":
		s.validate(w, r)
	case "/healthz":
		httpjson.Healthz(w, r)
	default:
		httpjson.Write(w, http.StatusNotFound, map[string]string{"error": "not found", "path": r.URL.Path})
	}
}

// AppWithoutKey is an app no key is installed for.
const AppWithoutKey = "sandbox-app-without-key"

// validate answers like the real API key validator: 200 with the key's roles (no roles field for a key without them),
// 404 for AppWithoutKey, and 422 for an unknown, revoked or differently bound key; never 401 or 403. company-id, app-id
// and api-key are required; user-id is optional and, like any other app-id, not checked against the key.
func (s *Server) validate(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	companyID, appID, apiKey := query.Get("company-id"), query.Get("app-id"), query.Get("api-key")
	if companyID == "" || appID == "" || apiKey == "" {
		httpjson.Write(w, http.StatusBadRequest, map[string]string{"message": "company-id, app-id and api-key are required"})
		return
	}
	if appID == AppWithoutKey {
		httpjson.Write(w, http.StatusNotFound, map[string]string{"message": "API key not found"})
		return
	}
	key, ok := s.keys[apiKey]
	if !ok || key.Revoked || key.CompanyID != companyID {
		httpjson.Write(w, http.StatusUnprocessableEntity, map[string]string{"message": "Invalid API key"})
		return
	}
	answer := map[string]json.RawMessage{}
	if key.Roles != nil {
		answer["roles"] = key.Roles
	}
	httpjson.Write(w, http.StatusOK, answer)
}
