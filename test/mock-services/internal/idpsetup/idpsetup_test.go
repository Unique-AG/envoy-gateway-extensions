package idpsetup

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeZitadel keeps the objects the API calls of a run create, answering as Zitadel does: 409 for an existing ID,
// 404 for a missing one. writes counts the calls that change state.
type fakeZitadel struct {
	mu         sync.Mutex
	orgs       map[string]string // ID -> primary domain
	domains    map[string]bool
	projects   map[string]bool
	roles      map[string]bool
	users      map[string]map[string]any // ID -> machine fields, or nil for a human
	secrets    map[string]string
	authz      map[string][]string // user ID -> roles
	members    map[string]bool
	apps       map[string][]string // app ID -> redirect URIs
	writes     int
	host, auth string
}

func newFakeZitadel() *fakeZitadel {
	return &fakeZitadel{
		orgs: map[string]string{}, domains: map[string]bool{}, projects: map[string]bool{}, roles: map[string]bool{},
		users: map[string]map[string]any{}, secrets: map[string]string{}, authz: map[string][]string{},
		members: map[string]bool{}, apps: map[string][]string{},
	}
}

func reply(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// exists answers 409 when ok is false (the object existed), else 200 and counts a write.
func (f *fakeZitadel) exists(w http.ResponseWriter, existed bool, v any) {
	if existed {
		reply(w, http.StatusConflict, map[string]string{"code": "already_exists"})
		return
	}
	f.writes++
	reply(w, http.StatusOK, v)
}

// fakeRequest holds the nested request fields the fake reads.
type fakeRequest struct {
	Filters []struct {
		InUserIDs struct {
			IDs []string `json:"ids"`
		} `json:"inUserIds"`
	} `json:"filters"`
	OIDC struct {
		RedirectURIs []string `json:"redirectUris"`
	} `json:"oidcConfiguration"`
	RoleKeys []string `json:"roleKeys"`
}

func (f *fakeZitadel) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.host, f.auth = r.Host, r.Header.Get("Authorization")
	raw, _ := io.ReadAll(r.Body)
	var body map[string]any
	var req fakeRequest
	_ = json.Unmarshal(raw, &body)
	_ = json.Unmarshal(raw, &req)
	str := func(k string) string { s, _ := body[k].(string); return s }
	path := r.URL.Path
	switch {
	case path == "/zitadel.org.v2.OrganizationService/AddOrganization":
		_, ok := f.orgs[str("orgId")]
		if !ok {
			f.orgs[str("orgId")] = ""
		}
		f.exists(w, ok, map[string]any{})
	case strings.HasSuffix(path, "/domains"):
		ok := f.domains[str("domain")]
		f.domains[str("domain")] = true
		f.exists(w, ok, map[string]any{})
	case path == "/zitadel.org.v2.OrganizationService/ListOrganizations":
		result := make([]any, 0, len(f.orgs))
		for id, d := range f.orgs {
			result = append(result, map[string]any{"id": id, "primaryDomain": d})
		}
		reply(w, http.StatusOK, map[string]any{"result": result})
	case strings.HasSuffix(path, "/_set_primary"):
		f.orgs[r.Header.Get("X-Zitadel-Orgid")] = strings.Split(path, "/")[6]
		f.writes++
		reply(w, http.StatusOK, map[string]any{})
	case path == "/zitadel.project.v2.ProjectService/CreateProject":
		ok := f.projects[str("projectId")]
		f.projects[str("projectId")] = true
		f.exists(w, ok, map[string]any{})
	case path == "/zitadel.project.v2.ProjectService/AddProjectRole":
		ok := f.roles[str("roleKey")]
		f.roles[str("roleKey")] = true
		f.exists(w, ok, map[string]any{})
	case path == "/zitadel.user.v2.UserService/CreateUser":
		if _, ok := f.users[str("userId")]; ok {
			// Zitadel answers an existing user ID with a failed precondition, not a conflict.
			reply(w, http.StatusBadRequest, map[string]string{"code": "failed_precondition"})
			return
		}
		m, _ := body["machine"].(map[string]any)
		f.users[str("userId")] = m
		f.exists(w, false, map[string]any{})
	case path == "/zitadel.user.v2.UserService/GetUserByID":
		m, ok := f.users[str("userId")]
		if !ok {
			reply(w, http.StatusNotFound, map[string]any{})
			return
		}
		user := map[string]any{}
		if m != nil {
			user["machine"] = map[string]any{"hasSecret": f.secrets[str("userId")] != "", "accessTokenType": m["accessTokenType"]}
		}
		reply(w, http.StatusOK, map[string]any{"user": user})
	case strings.HasSuffix(path, "/secret"):
		id := strings.Split(path, "/")[3]
		f.secrets[id] = "secret-" + id + "-" + time.Now().Format(time.RFC3339Nano)
		f.writes++
		reply(w, http.StatusOK, map[string]any{"clientSecret": f.secrets[id]})
	case path == "/zitadel.authorization.v2.AuthorizationService/ListAuthorizations":
		id := req.Filters[0].InUserIDs.IDs[0]
		var out []any
		if roles, ok := f.authz[id]; ok {
			var keys []any
			for _, k := range roles {
				keys = append(keys, map[string]any{"key": k})
			}
			out = append(out, map[string]any{"id": id, "project": map[string]any{"id": "000000000000000001"}, "roles": keys})
		}
		reply(w, http.StatusOK, map[string]any{"authorizations": out})
	case path == "/zitadel.authorization.v2.AuthorizationService/CreateAuthorization":
		_, ok := f.authz[str("userId")]
		f.authz[str("userId")] = req.RoleKeys
		f.exists(w, ok, map[string]any{})
	case path == "/zitadel.authorization.v2.AuthorizationService/UpdateAuthorization":
		f.authz[str("id")] = req.RoleKeys
		f.writes++
		reply(w, http.StatusOK, map[string]any{})
	case path == "/zitadel.authorization.v2.AuthorizationService/DeleteAuthorization":
		delete(f.authz, str("id"))
		f.writes++
		reply(w, http.StatusOK, map[string]any{})
	case path == "/management/v1/orgs/me/members":
		ok := f.members[str("userId")]
		f.members[str("userId")] = true
		f.exists(w, ok, map[string]any{})
	case path == "/zitadel.application.v2.ApplicationService/GetApplication":
		uris, ok := f.apps[str("applicationId")]
		if !ok {
			reply(w, http.StatusNotFound, map[string]any{})
			return
		}
		reply(w, http.StatusOK, map[string]any{"application": map[string]any{"oidcConfiguration": map[string]any{
			"clientId": "client-1", "redirectUris": uris, "postLogoutRedirectUris": uris,
		}}})
	case path == "/zitadel.application.v2.ApplicationService/CreateApplication",
		path == "/zitadel.application.v2.ApplicationService/UpdateApplication":
		f.apps[str("applicationId")] = req.OIDC.RedirectURIs
		f.writes++
		reply(w, http.StatusOK, map[string]any{"oidcConfiguration": map[string]any{"clientId": "client-1"}})
	default:
		reply(w, http.StatusTeapot, map[string]string{"unexpected": r.Method + " " + path})
	}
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
		Client: Client{ID: "sandbox-client", Name: "sandbox-client", RedirectURIs: []string{"https://next.example.test:8443/c/"}},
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
	zs := httptest.NewServer(z)
	k := &fakeKube{objects: map[string]map[string]string{
		"/api/v1/namespaces/idp/configmaps/idp-sandbox":      {},
		"/api/v1/namespaces/idp/secrets/idp-sandbox-clients": {},
	}}
	ks := httptest.NewServer(k)
	cfg := testConfig(t, zs.URL, "")
	gs := httptest.NewServer(fakeGateway(cfg.Issuer))
	t.Cleanup(func() { zs.Close(); ks.Close(); gs.Close() })
	cfg.GatewayURL = gs.URL
	return harness{z, k, cfg, deps{
		zitadel: zs.Client(), gateway: gs.Client(), kube: &kube{base: ks.URL, token: "sa", client: ks.Client()},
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
	if h.zitadel.host != "id.example.test" || h.zitadel.auth != "Bearer admin-pat" {
		t.Errorf("zitadel got host %q and %q, want the instance host and the admin token", h.zitadel.host, h.zitadel.auth)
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
	h.kube.objects["/api/v1/namespaces/idp/secrets/idp-sandbox-clients"][clientsKey] = base64.StdEncoding.EncodeToString([]byte("not json"))
	h.cfg.Client.RedirectURIs = []string{"https://next.example.test/c/"}
	if err := run(ctx, h.cfg, h.deps); err != nil {
		t.Fatalf("second run: %v", err)
	}
	if !slices.Equal(h.zitadel.authz["sandbox-user-2"], []string{"viewer"}) {
		t.Errorf("sandbox-user-2 roles %v, want [viewer]", h.zitadel.authz["sandbox-user-2"])
	}
	if _, ok := h.zitadel.authz["sandbox-user-1"]; ok {
		t.Error("sandbox-user-1 keeps an authorization")
	}
	if !slices.Equal(h.zitadel.apps["sandbox-client"], h.cfg.Client.RedirectURIs) {
		t.Errorf("redirect URIs %v", h.zitadel.apps["sandbox-client"])
	}
	if c := h.clients(t); c.Clients[0].ClientSecret != h.zitadel.secrets["sandbox-user-1"] {
		t.Error("the published secret is not the one zitadel holds")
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
