package guide

import (
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
)

func zitadelConfig() Config {
	return Config{
		IdP: IdPZitadel, Gateway: "kong", CNI: "cilium", Forwarder: true,
		ServicesURL: "https://api.example.test:8443", AppURL: "https://app.example.test:8443",
		IdPURL: "https://id.example.test:8443", DocsURL: "https://docs.example.test:8443",
		MetricsURL: "http://127.0.0.1:18100/metrics", TiltURL: "http://localhost:10351",
		SignInPath: "/sandbox-client/", Login: Login{Name: "human@example.test", Password: "Dummy-Password-not-real"},
		MachineUser: "machine-1",
	}
}

func mockConfig() Config {
	cfg := zitadelConfig()
	cfg.IdP, cfg.SignInPath, cfg.Login, cfg.MachineUser = IdPMock, "", Login{}, ""
	return cfg
}

func render(t *testing.T, cfg Config) *Server {
	t.Helper()
	srv, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return srv
}

type answer struct {
	status int
	header http.Header
	body   string
}

func get(t *testing.T, srv http.Handler, method, path string) answer {
	t.Helper()
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest(method, path, http.NoBody))
	resp := rec.Result()
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return answer{status: resp.StatusCode, header: resp.Header, body: string(b)}
}

func TestPageLinksUseTheResolvedHostsAndPort(t *testing.T) {
	t.Parallel()
	cases := map[string]struct {
		cfg     Config
		want    []string
		missing []string
	}{
		"zitadel": {
			cfg: zitadelConfig(),
			want: []string{
				`href="https://api.example.test:8443/sandbox-echo/probe"`,
				`href="https://api.example.test:8443/sandbox-echo/echo"`,
				`href="https://id.example.test:8443/.well-known/openid-configuration"`,
				`href="https://id.example.test:8443/oauth/v2/keys"`,
				`href="https://id.example.test:8443/ui/console"`,
				`href="https://app.example.test:8443/sandbox-client/"`,
				`href="https://app.example.test:8443/sandbox-guide/"`,
				`href="https://docs.example.test:8443/"`,
				`href="http://127.0.0.1:18100/metrics"`,
				`href="http://localhost:10351"`,
				"human@example.test", "Dummy-Password-not-real", "machine-1", "make sandbox/idp-token", "Dummy values",
			},
			missing: []string{"/sandbox/token"},
		},
		"mock": {
			cfg: mockConfig(),
			want: []string{
				`href="https://api.example.test:8443/sandbox-echo/probe"`,
				`href="https://id.example.test:8443/oauth/v2/keys"`,
				`href="https://id.example.test:8443/sandbox/token"`,
				"no users and no login",
			},
			missing: []string{"/sandbox-client/", "/ui/console", "Dummy-Password", "make sandbox/idp-token"},
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			resp := get(t, render(t, tc.cfg), http.MethodGet, Path+"/")
			if resp.status != http.StatusOK || !strings.HasPrefix(resp.header.Get("Content-Type"), "text/html") {
				t.Fatalf("status %d, content type %q, want 200 text/html", resp.status, resp.header.Get("Content-Type"))
			}
			for _, want := range tc.want {
				if !strings.Contains(resp.body, want) {
					t.Errorf("page lacks %q", want)
				}
			}
			for _, missing := range tc.missing {
				if strings.Contains(resp.body, missing) {
					t.Errorf("page has %q, which this identity provider does not offer", missing)
				}
			}
		})
	}
}

func TestPageLeavesOutRowsWithoutAValue(t *testing.T) {
	t.Parallel()
	cfg := zitadelConfig()
	cfg.MetricsURL, cfg.TiltURL = "", ""
	body := get(t, render(t, cfg), http.MethodGet, Path+"/").body
	for _, row := range []string{"Gateway metrics", "Tilt UI"} {
		if strings.Contains(body, row) {
			t.Errorf("page has the row %q without a URL", row)
		}
	}
}

func TestComponentsFollowTheSettings(t *testing.T) {
	t.Parallel()
	direct := zitadelConfig()
	direct.Forwarder, direct.Gateway = false, "envoy"
	body := get(t, render(t, direct), http.MethodGet, Path+"/").body
	for _, want := range []string{"envoy: the gateway under test", "none: the host dials the load balancer address directly", "Zitadel with its login UI"} {
		if !strings.Contains(body, want) {
			t.Errorf("page lacks %q", want)
		}
	}
	if body := get(t, render(t, mockConfig()), http.MethodGet, Path+"/").body; !strings.Contains(body, "mock identity provider") {
		t.Error("the mock page does not name the mock identity provider")
	}
}

var inlineStyle = regexp.MustCompile(`(?i)<style|\sstyle=|<script|\son[a-z]+=`)

func TestResponsesCarryAStrictPolicyAndNoScript(t *testing.T) {
	t.Parallel()
	for name, cfg := range map[string]Config{"zitadel": zitadelConfig(), "mock": mockConfig()} {
		srv := render(t, cfg)
		for _, path := range []string{Path + "/", Path + "/guide.css"} {
			resp := get(t, srv, http.MethodGet, path)
			csp := resp.header.Get("Content-Security-Policy")
			for _, want := range []string{"default-src 'none'", "style-src 'self'", "frame-ancestors 'none'", "base-uri 'none'"} {
				if !strings.Contains(csp, want) {
					t.Errorf("%s %s: policy %q lacks %q", name, path, csp, want)
				}
			}
			if strings.Contains(csp, "script-src") || strings.Contains(csp, "unsafe") || strings.Contains(csp, "http") {
				t.Errorf("%s %s: policy %q allows more than the page's own style sheet", name, path, csp)
			}
			if resp.header.Get("X-Content-Type-Options") != "nosniff" || resp.header.Get("Cache-Control") != "no-store" {
				t.Errorf("%s %s: missing nosniff or no-store", name, path)
			}
		}
		if page := get(t, srv, http.MethodGet, Path+"/").body; inlineStyle.MatchString(page) {
			t.Errorf("%s: the page has a script, an inline style or an event handler: %s", name, inlineStyle.FindString(page))
		}
	}
}

func TestRoutes(t *testing.T) {
	t.Parallel()
	srv := render(t, zitadelConfig())
	cases := []struct {
		name, method, path string
		status             int
		allow              string
	}{
		{name: "page", method: http.MethodGet, path: Path + "/", status: http.StatusOK},
		{name: "head of the page", method: http.MethodHead, path: Path + "/", status: http.StatusOK},
		{name: "path without slash", method: http.MethodGet, path: Path, status: http.StatusPermanentRedirect},
		{name: "style sheet", method: http.MethodGet, path: Path + "/guide.css", status: http.StatusOK},
		{name: "health", method: http.MethodGet, path: "/healthz", status: http.StatusOK},
		{name: "health under the path", method: http.MethodGet, path: Path + "/healthz", status: http.StatusOK},
		{name: "root", method: http.MethodGet, path: "/", status: http.StatusNotFound},
		{name: "other path", method: http.MethodGet, path: "/sandbox-client/", status: http.StatusNotFound},
		{name: "index file", method: http.MethodGet, path: Path + "/index.html", status: http.StatusNotFound},
		{name: "post", method: http.MethodPost, path: Path + "/", status: http.StatusMethodNotAllowed, allow: "GET, HEAD"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			resp := get(t, srv, tc.method, tc.path)
			if resp.status != tc.status || resp.header.Get("Allow") != tc.allow {
				t.Errorf("%s %s: status %d Allow %q, want %d %q", tc.method, tc.path, resp.status, resp.header.Get("Allow"), tc.status, tc.allow)
			}
			if tc.status == http.StatusPermanentRedirect && resp.header.Get("Location") != Path+"/" {
				t.Errorf("redirect Location %q, want %q", resp.header.Get("Location"), Path+"/")
			}
			if tc.method == http.MethodHead && resp.body != "" {
				t.Errorf("HEAD answered a body of %d bytes", len(resp.body))
			}
		})
	}
}

func TestPageEscapesTheSettings(t *testing.T) {
	t.Parallel()
	cfg := zitadelConfig()
	cfg.Login.Password = `<b>"x"</b>`
	body := get(t, render(t, cfg), http.MethodGet, Path+"/").body
	if strings.Contains(body, "<b>") || !strings.Contains(body, "&lt;b&gt;") {
		t.Error("a setting reached the page unescaped")
	}
}

func TestNewRejectsAnInvalidConfig(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name   string
		mutate func(*Config)
		want   string
	}{
		{"unknown idp", func(c *Config) { c.IdP = "okta" }, "idp must be"},
		{"services without scheme", func(c *Config) { c.ServicesURL = "api.example.test" }, "servicesURL"},
		{"app with a path", func(c *Config) { c.AppURL = "https://app.example.test/x" }, "appURL"},
		{"idp with a user", func(c *Config) { c.IdPURL = "https://u@id.example.test" }, "idpURL"},
		{"docs empty", func(c *Config) { c.DocsURL = "" }, "docsURL"},
		{"metrics not http", func(c *Config) { c.MetricsURL = "javascript:alert(1)" }, "metricsURL"},
		{"tilt without host", func(c *Config) { c.TiltURL = "http://" }, "tiltURL"},
		{"no gateway", func(c *Config) { c.Gateway = "" }, "gateway and cni"},
		{"zitadel without sign-in path", func(c *Config) { c.SignInPath = "" }, "signInPath"},
		{"zitadel without password", func(c *Config) { c.Login.Password = "" }, "password"},
		{"zitadel without machine user", func(c *Config) { c.MachineUser = "" }, "machineUser"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			cfg := zitadelConfig()
			tc.mutate(&cfg)
			if _, err := New(cfg); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error %v, want one that contains %q", err, tc.want)
			}
		})
	}
}

func TestParse(t *testing.T) {
	t.Parallel()
	cfg, err := Parse(`{"idp":"mock","gateway":"kong","cni":"cilium","servicesURL":"https://a.test","appURL":"https://b.test","idpURL":"https://c.test","docsURL":"https://d.test"}`)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := New(cfg); err != nil {
		t.Errorf("a parsed config is rejected: %v", err)
	}
	for name, raw := range map[string]string{"not JSON": "idp=mock", "unknown field": `{"idp":"mock","typo":1}`, "empty": ""} {
		if _, err := Parse(raw); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}
