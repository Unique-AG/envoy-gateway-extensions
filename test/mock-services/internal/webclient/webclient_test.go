package webclient

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

const servicesOrigin = "https://gateway.example.test:8443"

// publish writes the files the setup run publishes into a new directory.
func publish(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, value := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(value), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func published(t *testing.T) string {
	t.Helper()
	return publish(t, map[string]string{
		"issuer": "https://id.example.test:8443", "clientId": "123@sandbox", "scope": "openid urn:zitadel:iam:org:projects:roles\n",
	})
}

func newServer(t *testing.T, dir string) *Server {
	t.Helper()
	srv, err := New(Config{ConfigDir: dir, ServicesOrigin: servicesOrigin})
	if err != nil {
		t.Fatal(err)
	}
	return srv
}

// answer is a response read and closed.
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

func TestServesThePageAndItsAssets(t *testing.T) {
	t.Parallel()
	srv := newServer(t, published(t))
	cases := map[string]struct{ path, contentType, contains string }{
		"page":   {"/sandbox-client/", "text/html", "<title>Sandbox sign-in</title>"},
		"script": {"/sandbox-client/app.js", "text/javascript", "code_challenge_method"},
		"style":  {"/sandbox-client/app.css", "text/css", "color-scheme"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			resp := get(t, srv, http.MethodGet, tc.path)
			if resp.status != http.StatusOK || !strings.HasPrefix(resp.header.Get("Content-Type"), tc.contentType) {
				t.Fatalf("status %d type %q", resp.status, resp.header.Get("Content-Type"))
			}
			if got := resp.body; !strings.Contains(got, tc.contains) {
				t.Errorf("body lacks %q", tc.contains)
			}
			if resp.header.Get("Cache-Control") != "no-store" || resp.header.Get("X-Content-Type-Options") != "nosniff" {
				t.Errorf("cache and sniffing headers missing: %v", resp.header)
			}
		})
	}
}

func TestContentSecurityPolicyNamesOnlyThePageAndItsHosts(t *testing.T) {
	t.Parallel()
	csp := get(t, newServer(t, published(t)), http.MethodGet, "/sandbox-client/").header.Get("Content-Security-Policy")
	for _, want := range []string{
		"default-src 'none'", "script-src 'self'", "frame-ancestors 'none'",
		"connect-src 'self' " + servicesOrigin + " wss://gateway.example.test:8443 https://id.example.test:8443;",
	} {
		if !strings.Contains(csp, want) {
			t.Errorf("policy %q lacks %q", csp, want)
		}
	}
	// Before the setup run publishes the issuer the page still loads, and the policy leaves the issuer out.
	early := get(t, newServer(t, t.TempDir()), http.MethodGet, "/sandbox-client/").header.Get("Content-Security-Policy")
	if !strings.Contains(early, "connect-src 'self' "+servicesOrigin+" wss://gateway.example.test:8443;") {
		t.Errorf("policy before publishing: %q", early)
	}
}

func TestBarePathRedirectsToTheSlash(t *testing.T) {
	t.Parallel()
	resp := get(t, newServer(t, published(t)), http.MethodGet, "/sandbox-client")
	if resp.status != http.StatusPermanentRedirect || resp.header.Get("Location") != "/sandbox-client/" {
		t.Errorf("status %d location %q", resp.status, resp.header.Get("Location"))
	}
}

func TestConfigIsReadAtRequestTime(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	srv := newServer(t, dir)
	resp := get(t, srv, http.MethodGet, "/sandbox-client/config.json")
	if resp.status != http.StatusServiceUnavailable || !strings.Contains(resp.body, "not published yet") {
		t.Fatalf("before the setup run: status %d", resp.status)
	}
	for name, value := range map[string]string{"issuer": "https://id.example.test:8443\n", "clientId": "123@sandbox", "scope": "openid"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(value), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	resp = get(t, srv, http.MethodGet, "/sandbox-client/config.json")
	if resp.status != http.StatusOK {
		t.Fatalf("after the setup run: status %d", resp.status)
	}
	var got pageConfig
	if err := json.Unmarshal([]byte(resp.body), &got); err != nil {
		t.Fatal(err)
	}
	want := pageConfig{Issuer: "https://id.example.test:8443", ClientID: "123@sandbox", Scope: "openid", ServicesOrigin: servicesOrigin}
	if got != want {
		t.Errorf("config %+v, want %+v", got, want)
	}
}

func TestConfigRejectsAnIssuerThatIsNotAnOrigin(t *testing.T) {
	t.Parallel()
	dir := publish(t, map[string]string{"issuer": "http://id.example.test/path", "clientId": "1", "scope": "openid"})
	if resp := get(t, newServer(t, dir), http.MethodGet, "/sandbox-client/config.json"); resp.status != http.StatusServiceUnavailable {
		t.Errorf("status %d, want 503", resp.status)
	}
}

func TestOnlyReadsAreAnswered(t *testing.T) {
	t.Parallel()
	srv := newServer(t, published(t))
	if resp := get(t, srv, http.MethodPost, "/sandbox-client/"); resp.status != http.StatusMethodNotAllowed || resp.header.Get("Allow") == "" {
		t.Errorf("POST: status %d", resp.status)
	}
	head := get(t, srv, http.MethodHead, "/sandbox-client/")
	if head.status != http.StatusOK || head.body != "" {
		t.Errorf("HEAD: status %d or a body", head.status)
	}
	for _, path := range []string{"/", "/sandbox-client/other", "/sandbox-client/../app.js"} {
		if resp := get(t, srv, http.MethodGet, path); resp.status != http.StatusNotFound {
			t.Errorf("GET %s: status %d, want 404", path, resp.status)
		}
	}
	for _, path := range []string{"/healthz", "/sandbox-client/healthz"} {
		if resp := get(t, srv, http.MethodGet, path); resp.status != http.StatusOK {
			t.Errorf("GET %s: status %d, want 200", path, resp.status)
		}
	}
}

func TestNewChecksItsConfig(t *testing.T) {
	t.Parallel()
	cases := map[string]struct {
		cfg  Config
		want string
	}{
		"no directory":       {Config{ServicesOrigin: servicesOrigin}, "config directory"},
		"path without slash": {Config{Path: "client", ConfigDir: "d", ServicesOrigin: servicesOrigin}, "path must"},
		"trailing slash":     {Config{Path: "/client/", ConfigDir: "d", ServicesOrigin: servicesOrigin}, "path must"},
		"origin is http":     {Config{ConfigDir: "d", ServicesOrigin: "http://gateway.example.test"}, "services origin"},
		"origin has a path":  {Config{ConfigDir: "d", ServicesOrigin: servicesOrigin + "/x"}, "services origin"},
		"origin is empty":    {Config{ConfigDir: "d"}, "services origin"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if _, err := New(tc.cfg); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error %v, want one containing %q", err, tc.want)
			}
		})
	}
}

// The page must stay self-contained and free of the patterns that turn a claim or an answer into script.
func TestPageStaysSelfContained(t *testing.T) {
	t.Parallel()
	srv := newServer(t, published(t))
	html := get(t, srv, http.MethodGet, "/sandbox-client/").body
	js := get(t, srv, http.MethodGet, "/sandbox-client/app.js").body
	if external := regexp.MustCompile(`(?i)(src|href)="(https?:)?//`).FindString(html); external != "" {
		t.Errorf("page loads from another origin: %s", external)
	}
	if strings.Contains(html, "<script>") || regexp.MustCompile(`\son[a-z]+=`).MatchString(html) {
		t.Error("page has an inline script or event handler, which the policy blocks")
	}
	for _, banned := range []string{"innerHTML", "outerHTML", "insertAdjacentHTML", "document.write", "eval(", "localStorage"} {
		if strings.Contains(js, banned) {
			t.Errorf("app.js uses %s", banned)
		}
	}
	for _, want := range []string{"S256", "sessionStorage", "crypto.subtle.digest", "graphql-transport-ws", "/sandbox-echo/auth/ticket"} {
		if !strings.Contains(js, want) {
			t.Errorf("app.js lacks %s", want)
		}
	}
}
