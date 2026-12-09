package idp

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"github.com/Unique-AG/envoy-gateway-extensions/test/mock-services/internal/httpjson"
)

// Defaults for a token request that leaves a field out. Roles have no default:
// a request without roles gets no project roles claim.
const (
	DefaultUserID        = "sandbox-user"
	DefaultCompanyID     = "sandbox-company"
	DefaultCompanyName   = "Sandbox Company"
	DefaultCompanyDomain = "sandbox.example"
	defaultLifetime      = time.Hour
)

// Token variants.
const (
	VariantValid         = "valid"            // RS256 by the published key
	VariantExpired       = "expired"          // exp one hour ago
	VariantNotYetValid   = "not-yet-valid"    // nbf one hour ahead
	VariantHS256         = "hs256-public-key" // HS256 with the PEM public key as secret
	VariantUnknownKey    = "unknown-key"      // RS256 by a key that is not published
	VariantUnknownIssuer = "unknown-issuer"   // valid signature, other iss
)

// UnknownIssuer is the iss of the unknown-issuer variant.
const UnknownIssuer = "https://unknown-issuer.127.0.0.1.nip.io"

// TokenRequest is the JSON body of POST /sandbox/token; every field is optional. Exp is an absolute unix time that
// replaces the default one-hour lifetime of every variant except expired and not-yet-valid.
type TokenRequest struct {
	Variant       string   `json:"variant"`
	Sub           string   `json:"sub"`
	CompanyID     string   `json:"companyId"`
	CompanyName   string   `json:"companyName"`
	CompanyDomain string   `json:"companyDomain"`
	Roles         []string `json:"roles"`
	Exp           *int64   `json:"exp"`
}

// TokenResponse is the answer of POST /sandbox/token.
type TokenResponse struct {
	Token string `json:"token"`
}

func (s *Server) token(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		httpjson.Write(w, http.StatusMethodNotAllowed, map[string]string{"error": "use POST"})
		return
	}
	var req TokenRequest
	if r.ContentLength != 0 {
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&req); err != nil {
			httpjson.Write(w, http.StatusBadRequest, map[string]string{"error": "body must be JSON: " + err.Error()})
			return
		}
	}
	resp, err := s.Issue(req, time.Now())
	if err != nil {
		status := http.StatusInternalServerError
		var bad badRequestError
		if errors.As(err, &bad) {
			status = http.StatusBadRequest
		}
		httpjson.Write(w, status, map[string]string{"error": err.Error()})
		return
	}
	httpjson.Write(w, http.StatusOK, resp)
}

type badRequestError string

func (e badRequestError) Error() string { return string(e) }

// Issue signs the token for req as of now.
func (s *Server) Issue(req TokenRequest, now time.Time) (TokenResponse, error) {
	if req.Variant == "" {
		req.Variant = VariantValid
	}
	req.Sub = orDefault(req.Sub, DefaultUserID)
	req.CompanyID = orDefault(req.CompanyID, DefaultCompanyID)
	req.CompanyName = orDefault(req.CompanyName, DefaultCompanyName)
	req.CompanyDomain = orDefault(req.CompanyDomain, DefaultCompanyDomain)

	issuer := s.cfg.Issuer
	iat, nbf, exp := now, now, now.Add(defaultLifetime)
	if req.Exp != nil {
		exp = time.Unix(*req.Exp, 0)
	}
	method := jwt.SigningMethod(jwt.SigningMethodRS256)
	var signKey any = s.key
	kid := s.kid

	switch req.Variant {
	case VariantValid:
	case VariantExpired:
		iat, nbf, exp = now.Add(-2*time.Hour), now.Add(-2*time.Hour), now.Add(-time.Hour)
	case VariantNotYetValid:
		nbf, exp = now.Add(time.Hour), now.Add(2*time.Hour)
	case VariantHS256:
		method, signKey = jwt.SigningMethodHS256, s.pubPEM
	case VariantUnknownKey:
		signKey, kid = s.otherKey, "sandbox-unknown-key"
	case VariantUnknownIssuer:
		issuer = UnknownIssuer
	default:
		return TokenResponse{}, badRequestError("unknown variant " + req.Variant)
	}

	claims := jwt.MapClaims{
		"iss":                                   issuer,
		"sub":                                   req.Sub,
		"aud":                                   []string{s.cfg.ProjectID},
		"iat":                                   iat.Unix(),
		"nbf":                                   nbf.Unix(),
		"exp":                                   exp.Unix(),
		"jti":                                   randomID(),
		"urn:zitadel:iam:user:resourceowner:id": req.CompanyID,
		"urn:zitadel:iam:user:resourceowner:name":           req.CompanyName,
		"urn:zitadel:iam:user:resourceowner:primary_domain": req.CompanyDomain,
	}
	if len(req.Roles) > 0 {
		// Zitadel shape: role key -> {organization id: organization domain}.
		granted := make(map[string]map[string]string, len(req.Roles))
		for _, role := range req.Roles {
			granted[role] = map[string]string{req.CompanyID: req.CompanyDomain}
		}
		claims["urn:zitadel:iam:org:project:"+s.cfg.ProjectID+":roles"] = granted
	}

	token := jwt.NewWithClaims(method, claims)
	token.Header["kid"] = kid
	signed, err := token.SignedString(signKey)
	if err != nil {
		return TokenResponse{}, fmt.Errorf("sign %s token: %w", req.Variant, err)
	}
	return TokenResponse{Token: signed}, nil
}

func orDefault(value, def string) string {
	if value == "" {
		return def
	}
	return value
}

func randomID() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
