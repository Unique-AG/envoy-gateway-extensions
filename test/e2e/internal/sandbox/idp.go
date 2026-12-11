package sandbox

import (
	"bytes"
	"context"
	"crypto"
	"crypto/hmac"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
)

// ClientsKey is the key of GATEWAY_IDP_CLIENTS_SECRET that holds the machine users' client credentials as JSON.
const ClientsKey = "clients.json"

// tokenScope asks a real identity provider for what the gateway checks: the project as audience, the project roles and
// the organization claims.
const tokenScope = "openid urn:zitadel:iam:org:project:id:" + ProjectID +
	":aud urn:zitadel:iam:org:projects:roles urn:zitadel:iam:user:resourceowner"

// unknownKID is the kid of tokens signed by a key no identity provider published.
const unknownKID = "sandbox-unknown-key"

// Token returns a token for tr. The IdP mock service mints it, bad variants included; without the mock a real identity
// provider issues it by client credentials of the machine user with tr's identity. A request no machine user matches
// fails on either, and a bad variant or a chosen expiry fails without the mock: gate such a case with MockIdP.
func (e *Env) Token(r *Recorder, tr TokenRequest) string {
	r.Helper()
	mock := e.Cfg.HasCapability(CapabilityMockIdP)
	if tr.Variant == VariantValid {
		user, err := machineUserFor(tr)
		if err != nil {
			r.Fatalf("%v", err)
		}
		if !mock {
			if tr.Exp != 0 {
				r.Fatalf("a token with a chosen expiry needs the mock IdP (E2E_CAPABILITIES %s); a real one sets its own", CapabilityMockIdP)
			}
			return e.clientCredentialsToken(r, user)
		}
	} else if !mock {
		r.Fatalf("a token of variant %s needs the mock IdP (E2E_CAPABILITIES %s): gate the case with MockIdP", tr.Variant, CapabilityMockIdP)
	}
	return e.mockToken(r, tr)
}

// ValidToken returns a valid token for the sandbox user with the given roles.
func (e *Env) ValidToken(r *Recorder, roles ...string) string {
	r.Helper()
	tr := DefaultTokenRequest()
	tr.Roles = roles
	return e.Token(r, tr)
}

// MockIdP reports whether the IdP mock service mints the tokens, so kase can run. Without it, it logs the skip of kase
// and returns false. A case missing from MockIdPOnly fails the test, with or without the mock.
func (e *Env) MockIdP(r *Recorder, kase string) bool {
	r.Helper()
	skip, err := e.Cfg.mockIdPSkip(kase)
	if err != nil {
		r.Fatalf("%v", err)
	}
	if skip != "" {
		r.Logf("skipped: %s", skip)
	}
	return skip == ""
}

// RequireMockIdP is MockIdP for a whole test: without the mock it skips the test.
func (e *Env) RequireMockIdP(r *Recorder, kase string) {
	r.Helper()
	skip, err := e.Cfg.mockIdPSkip(kase)
	if err != nil {
		r.Fatalf("%v", err)
	}
	if skip != "" {
		r.Skipf("%s", skip)
	}
}

// mockIdPSkip returns the skip message of kase, "" with the mock, and an error when kase is not in MockIdPOnly.
func (c Config) mockIdPSkip(kase string) (string, error) {
	i := slices.IndexFunc(MockIdPOnly, func(m MockIdPCase) bool { return m.Case == kase })
	if i < 0 {
		return "", fmt.Errorf("%q is not in MockIdPOnly: only a listed case may need the mock IdP", kase)
	}
	if c.HasCapability(CapabilityMockIdP) {
		return "", nil
	}
	return fmt.Sprintf("%s needs the mock IdP (E2E_CAPABILITIES lacks %s): %s", kase, CapabilityMockIdP, MockIdPOnly[i].Reason), nil
}

// machineUserFor finds the machine user with tr's identity: the contract's company and the user and role set tr asks for.
func machineUserFor(tr TokenRequest) (MachineUser, error) {
	if tr.CompanyID != CompanyID || tr.CompanyName != CompanyName || tr.CompanyDomain != CompanyDomain {
		return MachineUser{}, fmt.Errorf("token request for company %q (%q, %q): only the contract's company %s exists",
			tr.CompanyID, tr.CompanyName, tr.CompanyDomain, CompanyID)
	}
	roles := slices.Sorted(slices.Values(tr.Roles))
	for _, u := range MachineUsers {
		if u.Sub == tr.Sub && slices.Equal(u.Roles, roles) {
			return u, nil
		}
	}
	return MachineUser{}, fmt.Errorf("no machine user for %s with roles %v: add one to MachineUsers and to the "+
		"identity provider module that provisions them", tr.Sub, roles)
}

func (e *Env) mockToken(r *Recorder, tr TokenRequest) string {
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

// clientCredentialsToken signs user in at the identity provider's token endpoint, through the gateway's IdP host.
func (e *Env) clientCredentialsToken(r *Recorder, user MachineUser) string {
	r.Helper()
	e.clientsOnce.Do(func() { e.clients, e.clientsErr = loadClients(r.Context(), e.Cfg, e.kubeClient) })
	if e.clientsErr != nil {
		r.Fatalf("client credentials of the machine users: %v", e.clientsErr)
	}
	secret, ok := e.clients[user.ID]
	if !ok {
		r.Fatalf("the client credentials hold no machine user %s: the identity provider module provisions MachineUsers", user.ID)
	}
	form := url.Values{"grant_type": {"client_credentials"}, "scope": {tokenScope}}
	basic := base64.StdEncoding.EncodeToString([]byte(url.QueryEscape(user.ID) + ":" + url.QueryEscape(secret)))
	resp := e.MustDo(r, Request{
		Method: http.MethodPost, Host: e.Cfg.Hosts.IdP, Path: TokenEndpointPath, Body: strings.NewReader(form.Encode()),
		Header: http.Header{"Content-Type": {"application/x-www-form-urlencoded"}, "Authorization": {"Basic " + basic}},
	})
	var tok struct {
		AccessToken string `json:"access_token"`
	}
	if resp.Status != http.StatusOK || json.Unmarshal(resp.Body, &tok) != nil || tok.AccessToken == "" {
		r.Fatalf("client credentials token of %s: %d %s", user.ID, resp.Status, Snippet(resp.Body))
	}
	return tok.AccessToken
}

// loadClients reads the machine users' client secrets by client ID from GATEWAY_IDP_CLIENTS_FILE or the ClientsKey of
// GATEWAY_IDP_CLIENTS_SECRET (kind sandbox only, checked by LoadConfig).
func loadClients(ctx context.Context, cfg Config, kube func() (kubernetes.Interface, error)) (map[string]string, error) {
	var data []byte
	switch src := cfg.IdP; {
	case src.ClientsFile != "":
		raw, err := os.ReadFile(src.ClientsFile)
		if err != nil {
			return nil, fmt.Errorf("GATEWAY_IDP_CLIENTS_FILE: %w", err)
		}
		data = raw
	case src.ClientsSecret != "":
		ns, name, err := SplitNamespaced(src.ClientsSecret)
		if err != nil {
			return nil, fmt.Errorf("GATEWAY_IDP_CLIENTS_SECRET: %w", err)
		}
		cs, err := kube()
		if err != nil {
			return nil, fmt.Errorf("GATEWAY_IDP_CLIENTS_SECRET %s: %w", src.ClientsSecret, err)
		}
		secret, err := cs.CoreV1().Secrets(ns).Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			return nil, fmt.Errorf("GATEWAY_IDP_CLIENTS_SECRET %s: %w", src.ClientsSecret, err)
		}
		data = secret.Data[ClientsKey]
	default:
		return nil, fmt.Errorf("neither GATEWAY_IDP_CLIENTS_SECRET nor GATEWAY_IDP_CLIENTS_FILE is set, and E2E_CAPABILITIES "+
			"lacks %s: the suite has no way to get a token", CapabilityMockIdP)
	}
	var doc struct {
		Clients []struct {
			ClientID     string `json:"clientId"`
			ClientSecret string `json:"clientSecret"`
		} `json:"clients"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil, fmt.Errorf("parse the client credentials (%s): %w", ClientsKey, err)
	}
	out := make(map[string]string, len(doc.Clients))
	for _, c := range doc.Clients {
		if c.ClientID != "" && c.ClientSecret != "" {
			out[c.ClientID] = c.ClientSecret
		}
	}
	if len(out) == 0 {
		return nil, errors.New("the client credentials name no client with a secret")
	}
	return out, nil
}

// UnsignedToken builds an alg=none token with the claims of a valid token of the configured issuer.
func (e *Env) UnsignedToken() string {
	enc := base64.RawURLEncoding
	header, _ := json.Marshal(map[string]string{"alg": "none", "typ": "JWT"})
	now := time.Now().Unix()
	claims, _ := json.Marshal(map[string]any{
		"iss":                                   e.Cfg.IdP.Issuer,
		"sub":                                   UserID,
		"iat":                                   now,
		"exp":                                   now + 3600,
		"urn:zitadel:iam:user:resourceowner:id": CompanyID,
		"urn:zitadel:iam:user:resourceowner:name":           CompanyName,
		"urn:zitadel:iam:user:resourceowner:primary_domain": CompanyDomain,
	})
	return enc.EncodeToString(header) + "." + enc.EncodeToString(claims) + "."
}

// HS256WithPublicKey re-signs the claims of valid with HS256, keyed with the PEM of the published key that signed it:
// the algorithm confusion a verifier that trusts the token's alg falls for.
func (e *Env) HS256WithPublicKey(r *Recorder, valid string) string {
	r.Helper()
	header, payload, err := splitJWT(valid)
	if err != nil {
		r.Fatalf("valid token: %v", err)
	}
	resp := e.MustDo(r, Request{Host: e.Cfg.Hosts.IdP, Path: IdPKeysPath})
	if resp.Status != http.StatusOK {
		r.Fatalf("key set: %d %s", resp.Status, Snippet(resp.Body))
	}
	key, err := publicKeyPEM(resp.Body, header.Kid)
	if err != nil {
		r.Fatalf("key set: %v", err)
	}
	return signHS256(payload, header.Kid, key)
}

// UnknownKeyToken re-signs the claims of valid with RS256 by a fresh key that no identity provider published.
func (e *Env) UnknownKeyToken(r *Recorder, valid string) string {
	r.Helper()
	_, payload, err := splitJWT(valid)
	if err != nil {
		r.Fatalf("valid token: %v", err)
	}
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		r.Fatalf("generate a signing key: %v", err)
	}
	token, err := signRS256(payload, unknownKID, key)
	if err != nil {
		r.Fatalf("%v", err)
	}
	return token
}

// TokenExpiry reads the exp claim of a JWT without verifying it.
func TokenExpiry(token string) (time.Time, error) {
	_, payload, err := splitJWT(token)
	if err != nil {
		return time.Time{}, err
	}
	raw, err := base64.RawURLEncoding.DecodeString(payload)
	if err != nil {
		return time.Time{}, fmt.Errorf("decode the payload: %w", err)
	}
	var claims struct {
		Exp int64 `json:"exp"`
	}
	if err := json.Unmarshal(raw, &claims); err != nil || claims.Exp == 0 {
		return time.Time{}, fmt.Errorf("the payload has no numeric exp: %w", err)
	}
	return time.Unix(claims.Exp, 0), nil
}

type jwtHeader struct {
	Alg string `json:"alg"`
	Kid string `json:"kid"`
}

// splitJWT returns the decoded header and the still encoded payload of a compact JWT.
func splitJWT(token string) (jwtHeader, string, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return jwtHeader{}, "", fmt.Errorf("a JWT has 3 parts, this one %d", len(parts))
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return jwtHeader{}, "", fmt.Errorf("decode the header: %w", err)
	}
	var h jwtHeader
	if err := json.Unmarshal(raw, &h); err != nil {
		return jwtHeader{}, "", fmt.Errorf("parse the header: %w", err)
	}
	return h, parts[1], nil
}

func signingInput(alg, kid, payload string) string {
	header, _ := json.Marshal(map[string]string{"alg": alg, "kid": kid, "typ": "JWT"})
	return base64.RawURLEncoding.EncodeToString(header) + "." + payload
}

func signHS256(payload, kid string, key []byte) string {
	input := signingInput("HS256", kid, payload)
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(input))
	return input + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

func signRS256(payload, kid string, key *rsa.PrivateKey) (string, error) {
	input := signingInput("RS256", kid, payload)
	sum := sha256.Sum256([]byte(input))
	sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, sum[:])
	if err != nil {
		return "", fmt.Errorf("sign RS256: %w", err)
	}
	return input + "." + base64.RawURLEncoding.EncodeToString(sig), nil
}

// jwk is the part of a JSON Web Key the suite reads: an RSA public key.
type jwk struct {
	Kid string `json:"kid"`
	Kty string `json:"kty"`
	N   string `json:"n"`
	E   string `json:"e"`
}

// publicKeyPEM returns the PKIX PEM of the RSA key kid in a JWKS document, or of its first key when kid is empty.
func publicKeyPEM(jwks []byte, kid string) ([]byte, error) {
	var doc struct {
		Keys []jwk `json:"keys"`
	}
	if err := json.Unmarshal(jwks, &doc); err != nil {
		return nil, fmt.Errorf("parse the key set: %w", err)
	}
	i := slices.IndexFunc(doc.Keys, func(k jwk) bool { return kid == "" || k.Kid == kid })
	if i < 0 {
		return nil, fmt.Errorf("no key with kid %q", kid)
	}
	k := doc.Keys[i]
	if k.Kty != "RSA" {
		return nil, fmt.Errorf("key %q has type %q, want RSA", k.Kid, k.Kty)
	}
	n, errN := base64.RawURLEncoding.DecodeString(k.N)
	e, errE := base64.RawURLEncoding.DecodeString(k.E)
	if errN != nil || errE != nil || len(n) == 0 || len(e) == 0 || len(e) > 4 {
		return nil, fmt.Errorf("key %q: bad RSA modulus or exponent", k.Kid)
	}
	der, err := x509.MarshalPKIXPublicKey(&rsa.PublicKey{N: new(big.Int).SetBytes(n), E: int(new(big.Int).SetBytes(e).Int64())})
	if err != nil {
		return nil, fmt.Errorf("key %q: %w", k.Kid, err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}), nil
}
