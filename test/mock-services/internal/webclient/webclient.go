// Package webclient serves the sign-in page of the sandbox: a static single-page client that signs a person in at the
// real identity provider (Authorization Code with PKCE), calls a JWT route with the token and opens a ticketed
// WebSocket. The identity provider settings are read from files at request time, so the page needs no rebuild when the
// setup run publishes them.
package webclient

import (
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/Unique-AG/envoy-gateway-extensions/test/mock-services/internal/httpjson"
)

//go:embed static
var static embed.FS

// DefaultPath is where the page is served unless Config.Path says otherwise.
const DefaultPath = "/sandbox-client"

// Config says where the page lives and where to find what it signs in against.
type Config struct {
	// Path is the route prefix the gateway keeps, without a trailing slash.
	Path string
	// ConfigDir holds one file per setting the setup run publishes: issuer, clientId, scope.
	ConfigDir string
	// ServicesOrigin is the origin of the gateway host the page calls with its token (scheme, host, port).
	ServicesOrigin string
}

// Server is the http.Handler of the role.
type Server struct {
	cfg            Config
	servicesOrigin *url.URL
	files          map[string]asset
}

type asset struct {
	contentType string
	body        []byte
}

// New checks cfg and loads the embedded page.
func New(cfg Config) (*Server, error) {
	if cfg.Path == "" {
		cfg.Path = DefaultPath
	}
	if len(cfg.Path) < 2 || !strings.HasPrefix(cfg.Path, "/") || strings.HasSuffix(cfg.Path, "/") {
		return nil, fmt.Errorf("path must look like /sandbox-client, got %q", cfg.Path)
	}
	if cfg.ConfigDir == "" {
		return nil, errors.New("config directory is required")
	}
	origin, err := parseOrigin("services origin", cfg.ServicesOrigin)
	if err != nil {
		return nil, err
	}
	files := map[string]asset{}
	for name, contentType := range map[string]string{
		"index.html": "text/html; charset=utf-8",
		"app.js":     "text/javascript; charset=utf-8",
		"app.css":    "text/css; charset=utf-8",
	} {
		body, err := fs.ReadFile(static, "static/"+name)
		if err != nil {
			return nil, fmt.Errorf("embedded %s: %w", name, err)
		}
		files[name] = asset{contentType: contentType, body: body}
	}
	return &Server{cfg: cfg, servicesOrigin: origin, files: files}, nil
}

// parseOrigin accepts an https origin without path, query or user.
func parseOrigin(what, raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
		return nil, fmt.Errorf("%s must be an https origin such as https://host:8443, got %q", what, raw)
	}
	return u, nil
}

// ServeHTTP answers the page, its two assets and config.json under the path, and /healthz.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		httpjson.Write(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
		return
	}
	switch r.URL.Path {
	case "/healthz", s.cfg.Path + "/healthz":
		httpjson.Healthz(w, r)
	case s.cfg.Path:
		http.Redirect(w, r, s.cfg.Path+"/", http.StatusPermanentRedirect)
	case s.cfg.Path + "/":
		s.serve(w, r, "index.html")
	case s.cfg.Path + "/app.js":
		s.serve(w, r, "app.js")
	case s.cfg.Path + "/app.css":
		s.serve(w, r, "app.css")
	case s.cfg.Path + "/config.json":
		s.config(w)
	default:
		httpjson.Write(w, http.StatusNotFound, map[string]string{"error": "not found", "path": r.URL.Path})
	}
}

// pageConfig is what the page needs to sign in and to call the gateway.
type pageConfig struct {
	Issuer         string `json:"issuer"`
	ClientID       string `json:"clientId"`
	Scope          string `json:"scope"`
	ServicesOrigin string `json:"servicesOrigin"`
}

// settings reads the published files; a missing or empty one means the setup run has not finished.
func (s *Server) settings() (pageConfig, error) {
	cfg := pageConfig{ServicesOrigin: s.servicesOrigin.String()}
	for name, target := range map[string]*string{"issuer": &cfg.Issuer, "clientId": &cfg.ClientID, "scope": &cfg.Scope} {
		//nolint:gosec // G304: the directory is the deployment's mount and the names are the three fixed settings.
		raw, err := os.ReadFile(filepath.Join(s.cfg.ConfigDir, name))
		if err != nil || strings.TrimSpace(string(raw)) == "" {
			return pageConfig{}, fmt.Errorf("the identity provider setting %q is not published yet", name)
		}
		*target = strings.TrimSpace(string(raw))
	}
	if _, err := parseOrigin("issuer", cfg.Issuer); err != nil {
		return pageConfig{}, err
	}
	return cfg, nil
}

func (s *Server) config(w http.ResponseWriter) {
	cfg, err := s.settings()
	if err != nil {
		w.Header().Set("Cache-Control", "no-store")
		httpjson.Write(w, http.StatusServiceUnavailable, map[string]string{"error": err.Error()})
		return
	}
	s.headers(w, cfg.Issuer)
	w.Header().Set("Cache-Control", "no-store")
	httpjson.Write(w, http.StatusOK, cfg)
}

func (s *Server) serve(w http.ResponseWriter, r *http.Request, name string) {
	cfg, err := s.settings()
	issuer := ""
	if err == nil {
		issuer = cfg.Issuer
	}
	s.headers(w, issuer)
	a := s.files[name]
	w.Header().Set("Content-Type", a.contentType)
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		_, _ = w.Write(a.body)
	}
}

// headers sets what keeps the page to its own script and to the two hosts it talks to: no inline script, no framing,
// no referrer. issuer is empty until the setup run has published it.
func (s *Server) headers(w http.ResponseWriter, issuer string) {
	connect := []string{"'self'", s.servicesOrigin.String(), "wss://" + s.servicesOrigin.Host}
	if issuer != "" {
		connect = append(connect, issuer)
	}
	h := w.Header()
	h.Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; connect-src "+
		strings.Join(connect, " ")+"; base-uri 'none'; form-action 'none'; frame-ancestors 'none'")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("X-Frame-Options", "DENY")
}
