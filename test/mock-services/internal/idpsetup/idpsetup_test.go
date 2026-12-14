package idpsetup

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	userv2 "github.com/zitadel/zitadel-go/v3/pkg/client/zitadel/user/v2"
)

func reply(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// fakeKube serves the ConfigMap and the Secret the run writes, created empty as the chart does.
type fakeKube struct {
	mu      sync.Mutex
	objects map[string]map[string]string
	patches int
}

func (k *fakeKube) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	k.mu.Lock()
	defer k.mu.Unlock()
	data, ok := k.objects[r.URL.Path]
	if !ok {
		reply(w, http.StatusForbidden, map[string]string{"message": "not granted: " + r.URL.Path})
		return
	}
	if r.Method == http.MethodPatch {
		var patch struct {
			Data map[string]string `json:"data"`
		}
		_ = json.NewDecoder(r.Body).Decode(&patch)
		for key, v := range patch.Data {
			data[key] = v
		}
		k.patches++
	}
	reply(w, http.StatusOK, map[string]any{"data": data})
}

// fakeGateway answers discovery and the token endpoint with issuer.
func fakeGateway(issuer string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/.well-known/openid-configuration":
			reply(w, http.StatusOK, map[string]string{"issuer": issuer})
		case "/oauth/v2/token":
			user, _, _ := r.BasicAuth()
			claims, _ := json.Marshal(map[string]string{"iss": issuer, "sub": user})
			reply(w, http.StatusOK, map[string]string{"access_token": "e30." + base64.RawURLEncoding.EncodeToString(claims) + ".sig"})
		default:
			http.NotFound(w, r)
		}
	}
}

func testConfig(t *testing.T, apiURL, gatewayURL string) Config {
	t.Helper()
	pat := filepath.Join(t.TempDir(), "pat")
	if err := os.WriteFile(pat, []byte("admin-pat\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return Config{
		APIURL: apiURL, InstanceHost: "id.example.test", Issuer: "https://id.example.test:8443", GatewayURL: gatewayURL,
		PATFile:      pat,
		Organization: Organization{ID: "sandbox-company", Name: "Sandbox Company", Domain: "sandbox.test"},
		Project:      Project{ID: "000000000000000001", Name: "Sandbox", Roles: []string{"admin", "chat.user", "viewer"}},
		MachineUsers: []MachineUser{{ID: "sandbox-user-1"}, {ID: "sandbox-user-2", Roles: []string{"viewer"}}},
		HumanUser: HumanUser{
			ID: "sandbox-human-1", GivenName: "Sandbox", FamilyName: "Human", Email: "h@sandbox.test",
			Password: "Dummy-1-not-real", Roles: []string{"admin"},
		},
		Client: Client{ID: "sandbox-client", Name: "sandbox-client", RedirectURIs: []string{"https://app.example.test:8443/c/"}},
		//nolint:gosec // G101: the name of a Secret object, not a credential.
		Outputs: Outputs{Namespace: "idp", ConfigMap: "idp-sandbox", Secret: "idp-sandbox-clients"},
	}
}

type harness struct {
	zitadel *fakeZitadel
	kube    *fakeKube
	cfg     Config
	deps    deps
}

func newHarness(t *testing.T) harness {
	t.Helper()
	z := newFakeZitadel()
	apiURL := z.serve(t)
	k := &fakeKube{objects: map[string]map[string]string{
		"/api/v1/namespaces/idp/configmaps/idp-sandbox":      {},
		"/api/v1/namespaces/idp/secrets/idp-sandbox-clients": {},
	}}
	ks := httptest.NewServer(k)
	cfg := testConfig(t, apiURL, "")
	gs := httptest.NewServer(fakeGateway(cfg.Issuer))
	t.Cleanup(func() { ks.Close(); gs.Close() })
	cfg.GatewayURL = gs.URL
	return harness{z, k, cfg, deps{
		gateway: gs.Client(), kube: &kube{base: ks.URL, token: "sa", client: ks.Client()},
		timing: timing{ready: time.Second, verify: time.Second, interval: 10 * time.Millisecond},
	}}
}

func (h harness) clients(t *testing.T) Clients {
	t.Helper()
	raw, err := base64.StdEncoding.DecodeString(h.kube.objects["/api/v1/namespaces/idp/secrets/idp-sandbox-clients"][clientsKey])
	if err != nil {
		t.Fatal(err)
	}
	var c Clients
	if err := json.Unmarshal(raw, &c); err != nil {
		t.Fatal(err)
	}
	return c
}

func TestRunProvisionsOnceAndThenChangesNothing(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	ctx := context.Background()
	if err := run(ctx, h.cfg, h.deps); err != nil {
		t.Fatalf("first run: %v", err)
	}
	if h.zitadel.authority != "id.example.test" || h.zitadel.instance != "id.example.test" || h.zitadel.auth != "Bearer admin-pat" {
		t.Errorf("zitadel got authority %q, instance host %q and %q, want the instance host twice and the admin token",
			h.zitadel.authority, h.zitadel.instance, h.zitadel.auth)
	}
	if got := h.zitadel.orgs["sandbox-company"]; got != "sandbox.test" {
		t.Errorf("primary domain %q, want sandbox.test", got)
	}
	if _, ok := h.zitadel.authz["sandbox-user-1"]; ok {
		t.Error("sandbox-user-1 has no roles and must get no authorization")
	}
	if !slices.Equal(h.zitadel.authz["sandbox-user-2"], []string{"viewer"}) || !h.zitadel.members["sandbox-human-1"] {
		t.Errorf("authorizations %v, members %v", h.zitadel.authz, h.zitadel.members)
	}
	cm := h.kube.objects["/api/v1/namespaces/idp/configmaps/idp-sandbox"]
	if cm["issuer"] != h.cfg.Issuer || cm["clientId"] != "client-1" || cm["projectId"] != h.cfg.Project.ID || !strings.Contains(cm["scope"], ":aud ") {
		t.Errorf("configmap %v", cm)
	}
	first := h.clients(t)
	if len(first.Clients) != 2 || first.Clients[0].UserID != "sandbox-user-1" || first.Clients[0].ClientSecret == "" ||
		first.Clients[0].Roles == nil || !slices.Equal(first.Clients[1].Roles, []string{"viewer"}) {
		t.Errorf("clients %+v", first)
	}

	writes, patches := h.zitadel.writes, h.kube.patches
	if err := run(ctx, h.cfg, h.deps); err != nil {
		t.Fatalf("second run: %v", err)
	}
	if h.zitadel.writes != writes || h.kube.patches != patches {
		t.Errorf("second run wrote %d times to zitadel and patched %d objects, want none", h.zitadel.writes-writes, h.kube.patches-patches)
	}
	if second := h.clients(t); second.Clients[0].ClientSecret != first.Clients[0].ClientSecret {
		t.Error("second run replaced a client secret that still works")
	}
}

func TestRunAdjustsDriftedState(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	ctx := context.Background()
	if err := run(ctx, h.cfg, h.deps); err != nil {
		t.Fatalf("first run: %v", err)
	}
	// Roles changed in the Console, a secret lost from the Secret, new redirect URIs.
	h.zitadel.authz["sandbox-user-2"] = []string{"admin"}
	h.zitadel.authz["sandbox-user-1"] = []string{"viewer"}
	h.zitadel.users["sandbox-user-2"].AccessTokenType = userv2.AccessTokenType_ACCESS_TOKEN_TYPE_BEARER
	h.kube.objects["/api/v1/namespaces/idp/secrets/idp-sandbox-clients"][clientsKey] = base64.StdEncoding.EncodeToString([]byte("not json"))
	h.cfg.Client.RedirectURIs = []string{"https://app.example.test/c/"}
	if err := run(ctx, h.cfg, h.deps); err != nil {
		t.Fatalf("second run: %v", err)
	}
	if !slices.Equal(h.zitadel.authz["sandbox-user-2"], []string{"viewer"}) {
		t.Errorf("sandbox-user-2 roles %v, want [viewer]", h.zitadel.authz["sandbox-user-2"])
	}
	if _, ok := h.zitadel.authz["sandbox-user-1"]; ok {
		t.Error("sandbox-user-1 keeps an authorization")
	}
	if h.zitadel.users["sandbox-user-2"].GetAccessTokenType() != userv2.AccessTokenType_ACCESS_TOKEN_TYPE_JWT {
		t.Error("sandbox-user-2 keeps bearer access tokens")
	}
	if !slices.Equal(h.zitadel.apps["sandbox-client"], h.cfg.Client.RedirectURIs) {
		t.Errorf("redirect URIs %v", h.zitadel.apps["sandbox-client"])
	}
	if c := h.clients(t); c.Clients[0].ClientSecret != h.zitadel.secrets["sandbox-user-1"] {
		t.Error("the published secret is not the one zitadel holds")
	}
}

func TestRunFailsWhenTheUserTypeIsWrong(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.zitadel.users["sandbox-user-1"] = nil // an existing human under a machine user's ID
	err := run(context.Background(), h.cfg, h.deps)
	if err == nil || !strings.Contains(err.Error(), "sandbox-user-1 exists but is not a machine user") {
		t.Fatalf("got %v, want the user type error", err)
	}
}

func TestRunDirectsManagementCallsToTheOrganization(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	if err := run(context.Background(), h.cfg, h.deps); err != nil {
		t.Fatal(err)
	}
	// The management API has no organization field; the header directs the call.
	if h.zitadel.memberOrg != h.cfg.Organization.ID {
		t.Errorf("owner membership for organization %q, want %q", h.zitadel.memberOrg, h.cfg.Organization.ID)
	}
	if !h.zitadel.members[h.cfg.HumanUser.ID] || h.zitadel.orgs[h.cfg.Organization.ID] != h.cfg.Organization.Domain {
		t.Errorf("members %v, orgs %v", h.zitadel.members, h.zitadel.orgs)
	}
}

func TestRunFailsOnAWrongIssuer(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.cfg.Issuer = "https://id.example.test"
	err := run(context.Background(), h.cfg, h.deps)
	if err == nil || !strings.Contains(err.Error(), "discovery names issuer") {
		t.Fatalf("got %v, want the issuer mismatch", err)
	}
}

func TestRunFailsWhenZitadelNeverAnswers(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.cfg.APIURL = "http://127.0.0.1:1"
	h.deps.timing.ready = 30 * time.Millisecond
	if err := run(context.Background(), h.cfg, h.deps); err == nil || !strings.Contains(err.Error(), "did not answer") {
		t.Fatalf("got %v, want the readiness timeout", err)
	}
}

func TestLoadConfig(t *testing.T) {
	t.Parallel()
	valid := testConfig(t, "http://zitadel.idp:8080", "https://id.example.test")
	for name, tc := range map[string]struct {
		edit func(*Config)
		want string
	}{
		"valid":            {func(*Config) {}, ""},
		"bad api url":      {func(c *Config) { c.APIURL = "zitadel:8080" }, "apiURL"},
		"api url with tls": {func(c *Config) { c.APIURL = "https://zitadel.idp:8080" }, "apiURL"},
		"missing secret":   {func(c *Config) { c.Outputs.Secret = "" }, "outputs.secret"},
		"no machine users": {func(c *Config) { c.MachineUsers = nil }, "machineUsers"},
		"repeated user":    {func(c *Config) { c.MachineUsers = append(c.MachineUsers, MachineUser{ID: "sandbox-human-1"}) }, "repeats"},
		"unknown role":     {func(c *Config) { c.HumanUser.Roles = []string{"owner"} }, "owner"},
		"no redirect":      {func(c *Config) { c.Client.RedirectURIs = nil }, "redirectURIs"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			cfg := valid
			cfg.MachineUsers = slices.Clone(valid.MachineUsers)
			tc.edit(&cfg)
			raw, _ := json.Marshal(cfg)
			path := filepath.Join(t.TempDir(), "config.json")
			if err := os.WriteFile(path, raw, 0o600); err != nil {
				t.Fatal(err)
			}
			_, err := LoadConfig(path)
			if (tc.want == "") != (err == nil) || (err != nil && !strings.Contains(err.Error(), tc.want)) {
				t.Errorf("got %v, want an error naming %q", err, tc.want)
			}
		})
	}
	if _, err := LoadConfig(filepath.Join(t.TempDir(), "missing.json")); err == nil {
		t.Error("a missing file loads")
	}
}

func TestPayload(t *testing.T) {
	t.Parallel()
	for name, token := range map[string]string{
		"not a jwt":  "abc",
		"bad base64": "a.!!!.c",
		"not json":   "a." + base64.RawURLEncoding.EncodeToString([]byte("x")) + ".c",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if _, err := payload(token); err == nil {
				t.Errorf("payload(%q) succeeded", token)
			}
		})
	}
}

func TestInClusterNeedsAPod(t *testing.T) {
	t.Setenv("KUBERNETES_SERVICE_HOST", "")
	if _, err := inCluster(); err == nil {
		t.Error("inCluster succeeded outside a pod")
	}
}
