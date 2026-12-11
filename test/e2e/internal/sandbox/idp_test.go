package sandbox

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/fake"
)

func TestMachineUserForMapsTheContractIdentities(t *testing.T) {
	t.Parallel()
	request := func(sub string, roles ...string) TokenRequest {
		tr := DefaultTokenRequest()
		tr.Sub, tr.Roles = sub, roles
		return tr
	}
	foreign := DefaultTokenRequest()
	foreign.CompanyID = "other-company"
	cases := []struct {
		name string
		tr   TokenRequest
		want string // machine user ID, "" for an error
	}{
		{"no roles", request(UserID), UserID},
		{"admin", request(UserID, "admin"), "sandbox-user-admin"},
		{"all roles in any order", request(UserID, "viewer", "admin", "chat.user"), "sandbox-user-all-roles"},
		{"other user", request(OtherUserID, "viewer"), OtherUserID},
		{"unprovisioned role set", request(UserID, "viewer"), ""},
		{"unknown user", request("sandbox-user-9"), ""},
		{"foreign company", foreign, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			got, err := machineUserFor(c.tr)
			switch {
			case c.want == "" && err == nil:
				t.Fatalf("want an error, got %s", got.ID)
			case c.want != "" && (err != nil || got.ID != c.want):
				t.Fatalf("want %s, got %q, %v", c.want, got.ID, err)
			}
		})
	}
}

func TestMockIdPSkipOnlyForListedCases(t *testing.T) {
	t.Parallel()
	mock := Config{Capabilities: map[string]bool{CapabilityMockIdP: true}}
	withoutMock := Config{Capabilities: map[string]bool{}}
	if msg, err := mock.mockIdPSkip("T-27"); msg != "" || err != nil {
		t.Errorf("with the mock: want no skip, got %q, %v", msg, err)
	}
	msg, err := withoutMock.mockIdPSkip("T-27")
	if err != nil || !strings.Contains(msg, "T-27 needs the mock IdP (E2E_CAPABILITIES lacks mock-idp): ") {
		t.Errorf("without the mock: got %q, %v", msg, err)
	}
	for _, cfg := range []Config{mock, withoutMock} {
		if _, err := cfg.mockIdPSkip("T-01"); err == nil || !strings.Contains(err.Error(), "not in MockIdPOnly") {
			t.Errorf("unlisted case: want an error, got %v", err)
		}
	}
}

func TestMockIdPGatesRecordedTests(t *testing.T) {
	t.Parallel()
	env := &Env{Cfg: Config{Capabilities: map[string]bool{}}}
	cases := []struct {
		name    string
		body    func(r *Recorder)
		outcome Outcome
		msg     string
	}{
		{"whole test skips", func(r *Recorder) { env.RequireMockIdP(r, "T-27") }, OutcomeSkip, "T-27 needs the mock IdP"},
		{"part of a test runs on", func(r *Recorder) {
			if env.MockIdP(r, "T-28 key-set outages") {
				r.Errorf("the mock-only part ran")
			}
		}, OutcomePass, ""},
		{"unlisted whole test fails", func(r *Recorder) { env.RequireMockIdP(r, "T-01") }, OutcomeFail, "not in MockIdPOnly"},
		{"unlisted part fails", func(r *Recorder) { env.MockIdP(r, "T-02 garbage") }, OutcomeFail, "not in MockIdPOnly"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			outcome, msg := Check(t, "T-00", false, c.body)
			if outcome != c.outcome || !strings.Contains(msg, c.msg) {
				t.Fatalf("got %v %q, want %v containing %q", outcome, msg, c.outcome, c.msg)
			}
		})
	}
}

// idpServer is a TLS identity provider on the IdP host: a client credentials token endpoint and a key set with key.
type idpServer struct {
	env      *Env
	key      *rsa.PrivateKey
	requests chan *http.Request
}

func newIDPServer(t *testing.T, clientsFile string) *idpServer {
	t.Helper()
	const host = "id.sandbox.test"
	caPEM, cert := testCA(t, host)
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	s := &idpServer{key: key, requests: make(chan *http.Request, 8)}
	mux := http.NewServeMux()
	mux.HandleFunc("POST "+TokenEndpointPath, func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		s.requests <- r
		user, _, _ := r.BasicAuth()
		_ = json.NewEncoder(w).Encode(map[string]string{"access_token": "token-of-" + user})
	})
	mux.HandleFunc("GET "+IdPKeysPath, func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"keys": []map[string]string{
			{"kid": "other", "kty": "RSA", "n": "AQAB", "e": "AQAB"},
			{
				"kid": "signing", "kty": "RSA",
				"n": base64.RawURLEncoding.EncodeToString(key.N.Bytes()),
				"e": base64.RawURLEncoding.EncodeToString(big.NewInt(int64(key.E)).Bytes()),
			},
		}})
	})
	srv := httptest.NewUnstartedServer(mux)
	srv.TLS = &tls.Config{Certificates: []tls.Certificate{cert}}
	srv.StartTLS()
	t.Cleanup(srv.Close)
	_, port, _ := net.SplitHostPort(srv.Listener.Addr().String())
	p, _ := strconv.Atoi(port)
	roots := x509.NewCertPool()
	roots.AppendCertsFromPEM(caPEM)
	path := DialPath{Kind: PathAddr, Addr: srv.Listener.Addr().String()}
	cfg := Config{Port: p, Hosts: Hosts{IdP: host}, Capabilities: map[string]bool{}, IdP: IdPConfig{ClientsFile: clientsFile}}
	s.env = &Env{Cfg: cfg, Path: path, Roots: roots, client: NewHTTPClient(path, roots, true)}
	return s
}

func writeClients(t *testing.T, ids ...string) string {
	t.Helper()
	var doc struct {
		Clients []map[string]string `json:"clients"`
	}
	for _, id := range ids {
		doc.Clients = append(doc.Clients, map[string]string{"userId": id, "clientId": id, "clientSecret": "secret of " + id})
	}
	raw, _ := json.Marshal(doc)
	file := filepath.Join(t.TempDir(), "clients.json")
	if err := os.WriteFile(file, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	return file
}

func TestTokenWithoutTheMockUsesClientCredentials(t *testing.T) {
	t.Parallel()
	s := newIDPServer(t, writeClients(t, UserID, "sandbox-user-admin"))
	var token string
	if outcome, msg := Check(t, "T-01", false, func(r *Recorder) { token = s.env.ValidToken(r, "admin") }); outcome != OutcomePass {
		t.Fatalf("token: %s", msg)
	}
	if token != "token-of-sandbox-user-admin" {
		t.Fatalf("token %q, want the one of sandbox-user-admin", token)
	}
	req := <-s.requests
	user, secret, _ := req.BasicAuth()
	if user != "sandbox-user-admin" || secret != "secret+of+sandbox-user-admin" {
		t.Errorf("basic auth %q:%q, want the form-encoded client credentials of sandbox-user-admin", user, secret)
	}
	if got := req.PostForm.Get("grant_type"); got != "client_credentials" {
		t.Errorf("grant_type %q", got)
	}
	if got := req.PostForm.Get("scope"); !strings.Contains(got, "urn:zitadel:iam:org:project:id:"+ProjectID+":aud") ||
		!strings.Contains(got, "urn:zitadel:iam:org:projects:roles") || !strings.Contains(got, "urn:zitadel:iam:user:resourceowner") {
		t.Errorf("scope %q lacks the project audience, the roles or the resource owner", got)
	}
}

func TestTokenWithoutTheMockRefusesWhatOnlyTheMockMints(t *testing.T) {
	t.Parallel()
	s := newIDPServer(t, writeClients(t, UserID))
	expiring := DefaultTokenRequest()
	expiring.Exp = time.Now().Unix()
	expired := DefaultTokenRequest()
	expired.Variant = VariantExpired
	cases := []struct {
		name string
		tr   TokenRequest
		want string
	}{
		{"chosen expiry", expiring, "a token with a chosen expiry needs the mock IdP"},
		{"bad variant", expired, "a token of variant expired needs the mock IdP"},
		{"unprovisioned client", func() TokenRequest { tr := DefaultTokenRequest(); tr.Roles = []string{"admin"}; return tr }(), "hold no machine user sandbox-user-admin"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			outcome, msg := Check(t, "T-01", false, func(r *Recorder) { s.env.Token(r, c.tr) })
			if outcome != OutcomeFail || !strings.Contains(msg, c.want) {
				t.Fatalf("got %v %q, want a failure with %q", outcome, msg, c.want)
			}
		})
	}
}

func TestLoadClientsFromSecretOrFile(t *testing.T) {
	t.Parallel()
	raw := []byte(`{"clients":[{"userId":"u1","clientId":"u1","clientSecret":"s1"},{"clientId":"u2"}]}`)
	cs := fake.NewClientset(&corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Namespace: "idp", Name: "clients"},
		Data:       map[string][]byte{ClientsKey: raw},
	})
	kube := func() (kubernetes.Interface, error) { return cs, nil }
	noKube := func() (kubernetes.Interface, error) { return nil, errors.New("no cluster") }
	file := filepath.Join(t.TempDir(), "clients.json")
	if err := os.WriteFile(file, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name string
		idp  IdPConfig
		kube func() (kubernetes.Interface, error)
		want string // error substring, "" for success
	}{
		{"secret", IdPConfig{ClientsSecret: "idp/clients"}, kube, ""},
		{"file", IdPConfig{ClientsFile: file}, noKube, ""},
		{"missing secret", IdPConfig{ClientsSecret: "idp/other"}, kube, "GATEWAY_IDP_CLIENTS_SECRET idp/other"},
		{"no cluster", IdPConfig{ClientsSecret: "idp/clients"}, noKube, "no cluster"},
		{"missing file", IdPConfig{ClientsFile: file + ".missing"}, noKube, "GATEWAY_IDP_CLIENTS_FILE"},
		{"no source", IdPConfig{}, kube, "neither GATEWAY_IDP_CLIENTS_SECRET nor GATEWAY_IDP_CLIENTS_FILE"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			got, err := loadClients(context.Background(), Config{IdP: c.idp}, c.kube)
			if c.want != "" {
				if err == nil || !strings.Contains(err.Error(), c.want) {
					t.Fatalf("want an error with %q, got %v", c.want, err)
				}
				return
			}
			if err != nil || len(got) != 1 || got["u1"] != "s1" {
				t.Fatalf("got %v, %v; want only u1 (u2 has no secret)", got, err)
			}
		})
	}
}

func TestLoadClientsRejectsEmptyOrBadJSON(t *testing.T) {
	t.Parallel()
	for name, raw := range map[string]string{"bad JSON": "{", "no client": `{"clients":[]}`} {
		file := filepath.Join(t.TempDir(), "clients.json")
		if err := os.WriteFile(file, []byte(raw), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := loadClients(context.Background(), Config{IdP: IdPConfig{ClientsFile: file}}, nil); err == nil {
			t.Errorf("%s: want an error", name)
		}
	}
}

func TestForgedTokensKeepTheClaimsOfTheValidOne(t *testing.T) {
	t.Parallel()
	s := newIDPServer(t, "")
	payload := base64.RawURLEncoding.EncodeToString([]byte(`{"sub":"sandbox-user-1","exp":4102444800}`))
	valid, err := signRS256(payload, "signing", s.key)
	if err != nil {
		t.Fatal(err)
	}
	var hs256, unknown string
	if outcome, msg := Check(t, "T-02", false, func(r *Recorder) {
		hs256, unknown = s.env.HS256WithPublicKey(r, valid), s.env.UnknownKeyToken(r, valid)
	}); outcome != OutcomePass {
		t.Fatalf("forging: %s", msg)
	}

	header, body, err := splitJWT(hs256)
	if err != nil || header.Alg != "HS256" || header.Kid != "signing" || body != payload {
		t.Fatalf("HS256 token: header %+v, payload %q, %v", header, body, err)
	}
	der, _ := x509.MarshalPKIXPublicKey(&s.key.PublicKey)
	pemKey := "-----BEGIN PUBLIC KEY-----\n"
	for b := base64.StdEncoding.EncodeToString(der); b != ""; {
		n := min(64, len(b))
		pemKey, b = pemKey+b[:n]+"\n", b[n:]
	}
	pemKey += "-----END PUBLIC KEY-----\n"
	mac := hmac.New(sha256.New, []byte(pemKey))
	mac.Write([]byte(hs256[:strings.LastIndex(hs256, ".")]))
	if sig := hs256[strings.LastIndex(hs256, ".")+1:]; sig != base64.RawURLEncoding.EncodeToString(mac.Sum(nil)) {
		t.Error("the HS256 signature is not keyed with the PEM of the signing key")
	}

	header, body, err = splitJWT(unknown)
	if err != nil || header.Alg != "RS256" || header.Kid != unknownKID || body != payload {
		t.Fatalf("unknown-key token: header %+v, payload %q, %v", header, body, err)
	}
	if exp, err := TokenExpiry(unknown); err != nil || exp.Unix() != 4102444800 {
		t.Errorf("TokenExpiry: %v, %v", exp, err)
	}
}

func TestForgingNeedsAnRSAKeyOfTheSigner(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name, jwks, kid string
	}{
		{"not JSON", "{", ""},
		{"unknown kid", `{"keys":[{"kid":"a","kty":"RSA","n":"AQAB","e":"AQAB"}]}`, "b"},
		{"EC key", `{"keys":[{"kid":"a","kty":"EC"}]}`, "a"},
		{"bad modulus", `{"keys":[{"kid":"a","kty":"RSA","n":"!","e":"AQAB"}]}`, "a"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			if _, err := publicKeyPEM([]byte(c.jwks), c.kid); err == nil {
				t.Fatal("want an error")
			}
		})
	}
	for _, token := range []string{"a.b", "!.b.c", base64.RawURLEncoding.EncodeToString([]byte("[")) + ".b.c"} {
		if _, _, err := splitJWT(token); err == nil {
			t.Errorf("splitJWT(%q): want an error", token)
		}
	}
	if _, err := TokenExpiry("e30.e30.x"); err == nil {
		t.Error("TokenExpiry without exp: want an error")
	}
}

func TestUnsignedTokenCarriesTheConfiguredIssuer(t *testing.T) {
	t.Parallel()
	env := &Env{Cfg: Config{IdP: IdPConfig{Issuer: "https://id.example.test:8443"}}}
	parts := strings.Split(env.UnsignedToken(), ".")
	raw, _ := base64.RawURLEncoding.DecodeString(parts[1])
	var claims struct {
		Iss string `json:"iss"`
	}
	if err := json.Unmarshal(raw, &claims); err != nil || claims.Iss != "https://id.example.test:8443" || parts[2] != "" {
		t.Fatalf("claims %s, signature %q", raw, parts[2])
	}
}
