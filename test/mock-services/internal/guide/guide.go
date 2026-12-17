// Package guide serves the sandbox guide: one static page that lists the components, every endpoint as a link, the dummy
// test credentials and the short flows to try the gateway. The page is rendered once from the deployment's settings, so
// every link carries the host and port the sandbox resolved; it has no script and no inline style.
package guide

import (
	"bytes"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io/fs"
	"net/http"
	"net/url"
	"strings"

	"github.com/Unique-AG/envoy-gateway-extensions/test/mock-services/internal/httpjson"
)

//go:embed static
var static embed.FS

// Path is where the page is served; the route that carries it to this role matches the same prefix.
const Path = "/sandbox-guide"

// The two identity providers the sandbox runs; the page differs by what each offers.
const (
	IdPMock    = "mock"
	IdPZitadel = "zitadel"
)

// Config is what the page needs; the sandbox derives it from its settings, and Parse reads it from JSON.
type Config struct {
	// IdP is IdPMock or IdPZitadel.
	IdP string `json:"idp"`
	// Gateway and CNI name the modules the sandbox runs; Forwarder says whether the host ports go through the forwarder.
	Gateway   string `json:"gateway"`
	CNI       string `json:"cni"`
	Forwarder bool   `json:"forwarder"`
	// The origins (scheme, host, port) of the test hosts as a browser dials them.
	ServicesURL string `json:"servicesURL"`
	AppURL      string `json:"appURL"`
	IdPURL      string `json:"idpURL"`
	DocsURL     string `json:"docsURL"`
	// MetricsURL and TiltURL are the gateway's metrics on the host and the Tilt UI; empty leaves the row out.
	MetricsURL string `json:"metricsURL"`
	TiltURL    string `json:"tiltURL"`
	// SignInPath is the path of the sign-in page on the app host, Login the dummy test user and MachineUser the user
	// of make sandbox/idp-token. All three belong to IdPZitadel.
	SignInPath  string `json:"signInPath"`
	Login       Login  `json:"login"`
	MachineUser string `json:"machineUser"`
}

// Login is the dummy test user of the identity provider's login page.
type Login struct {
	Name     string `json:"name"`
	Password string `json:"password"`
}

// Parse reads a Config from the JSON of MOCK_GUIDE_CONFIG; an unknown field is an error, so a typo cannot go unseen.
func Parse(raw string) (Config, error) {
	var cfg Config
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&cfg); err != nil {
		return Config{}, fmt.Errorf("guide config: %w", err)
	}
	return cfg, nil
}

// Server is the http.Handler of the role.
type Server struct {
	page string
	css  []byte
}

type row struct {
	Name, URL, Note string
}

type component struct {
	Name, Detail string
}

// view is what the template renders.
type view struct {
	Config
	Zitadel    bool
	Components []component
	Endpoints  []row
	EchoURL    string
	ProbeURL   string
	TokenURL   string
	SignInURL  string
	IdPToken   string
	CurlEcho   string
	CurlMint   string
	CurlBad    string
}

// New checks cfg and renders the page.
func New(cfg Config) (*Server, error) {
	v, err := newView(cfg)
	if err != nil {
		return nil, err
	}
	tmpl, err := template.ParseFS(static, "static/guide.html")
	if err != nil {
		return nil, fmt.Errorf("embedded guide.html: %w", err)
	}
	var page bytes.Buffer
	if err := tmpl.Execute(&page, v); err != nil {
		return nil, fmt.Errorf("render the guide: %w", err)
	}
	css, err := fs.ReadFile(static, "static/guide.css")
	if err != nil {
		return nil, fmt.Errorf("embedded guide.css: %w", err)
	}
	return &Server{page: page.String(), css: css}, nil
}

// checkOrigin accepts an http(s) origin without path, query or user.
func checkOrigin(name, raw string) error {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" || u.User != nil || u.Path != "" ||
		u.RawQuery != "" || u.Fragment != "" {
		return fmt.Errorf("%s must be an http(s) origin such as https://host:8443, got %q", name, raw)
	}
	return nil
}

func newView(cfg Config) (view, error) {
	if cfg.IdP != IdPMock && cfg.IdP != IdPZitadel {
		return view{}, fmt.Errorf("idp must be %s or %s, got %q", IdPMock, IdPZitadel, cfg.IdP)
	}
	for name, raw := range map[string]string{"servicesURL": cfg.ServicesURL, "appURL": cfg.AppURL, "idpURL": cfg.IdPURL, "docsURL": cfg.DocsURL} {
		if err := checkOrigin(name, raw); err != nil {
			return view{}, err
		}
	}
	for name, raw := range map[string]string{"metricsURL": cfg.MetricsURL, "tiltURL": cfg.TiltURL} {
		if raw == "" {
			continue
		}
		if u, err := url.Parse(raw); err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" || u.User != nil {
			return view{}, fmt.Errorf("%s must be an http(s) URL, got %q", name, raw)
		}
	}
	if cfg.Gateway == "" || cfg.CNI == "" {
		return view{}, errors.New("gateway and cni are required")
	}
	v := view{Config: cfg, Zitadel: cfg.IdP == IdPZitadel}
	if v.Zitadel {
		if !strings.HasPrefix(cfg.SignInPath, "/") || cfg.Login.Name == "" || cfg.Login.Password == "" || cfg.MachineUser == "" {
			return view{}, errors.New("idp zitadel needs signInPath (starting with /), login name and password and machineUser")
		}
		v.SignInURL = cfg.AppURL + cfg.SignInPath
	}
	v.ProbeURL = cfg.ServicesURL + "/sandbox-echo/probe"
	v.EchoURL = cfg.ServicesURL + "/sandbox-echo/echo"
	v.TokenURL = cfg.IdPURL + "/sandbox/token"
	v.components(cfg)
	v.endpoints(cfg)
	v.commands(cfg)
	return v, nil
}

func (v *view) components(cfg Config) {
	idp := "mock identity provider: serves the key set and mints any token on request, no login page"
	if v.Zitadel {
		idp = "Zitadel with its login UI: a real identity provider with a browser sign-in"
	}
	forwarder := "none: the host dials the load balancer address directly"
	if cfg.Forwarder {
		forwarder = "an Envoy container that carries the host ports to the load balancer address of the cluster"
	}
	v.Components = []component{
		{"Cluster", "a kind cluster with one control-plane node and two workers"},
		{"CNI", cfg.CNI + ", which also announces the load balancer address of the gateway"},
		{"Gateway", cfg.Gateway + ": the gateway under test, with the plugins of a production deployment"},
		{"Identity provider", idp},
		{"Mock services", "the backends behind the gateway (echo, stream, web app), the API key validator and the ticket store, plus this page"},
		{"Forwarder", forwarder},
	}
}

func (v *view) endpoints(cfg Config) {
	v.Endpoints = []row{
		{"Guide", cfg.AppURL + Path + "/", "this page"},
		{"API probe", v.ProbeURL, "answers 200 without a token"},
		{"API echo", v.EchoURL, "needs a Bearer token; without one the gateway refuses it with 401 or 403"},
		{"Web app", cfg.AppURL + "/sandbox-web/healthz", "the web app behind the app host, no token"},
		{"Discovery", cfg.IdPURL + "/.well-known/openid-configuration", "issuer and key set location"},
		{"Key set (JWKS)", cfg.IdPURL + "/oauth/v2/keys", "the keys the gateway checks tokens against"},
	}
	if v.Zitadel {
		v.Endpoints = append(v.Endpoints,
			row{"Sign-in page", v.SignInURL, "signs a person in at Zitadel and calls the gateway with the token"},
			row{"Zitadel console", cfg.IdPURL + "/ui/console", "administration, with the same test user"})
	} else {
		v.Endpoints = append(v.Endpoints, row{"Token endpoint", v.TokenURL, "POST only: mints a token, bad ones included; a link opens a 405"})
	}
	v.Endpoints = append(v.Endpoints, row{"Docs", cfg.DocsURL + "/", "a 301 to the documentation site, no backend"})
	if cfg.MetricsURL != "" {
		v.Endpoints = append(v.Endpoints, row{"Gateway metrics", cfg.MetricsURL, "plain HTTP on a host port of worker 1, not through the gateway"})
	}
	if cfg.TiltURL != "" {
		v.Endpoints = append(v.Endpoints, row{"Tilt UI", cfg.TiltURL, "resources, logs and the links of each stage"})
	}
}

// commands builds the curl lines of the flows; -k because the browser and curl do not trust the sandbox CA.
func (v *view) commands(cfg Config) {
	if v.Zitadel {
		v.IdPToken = "make sandbox/idp-token"
		v.CurlEcho = `curl -k -H "Authorization: Bearer $(make -s sandbox/idp-token)" ` + v.EchoURL
		v.CurlMint = fmt.Sprintf(`curl -k -X POST -H "Authorization: Bearer $(make -s sandbox/idp-token)" %s/sandbox-echo/auth/ticket`, cfg.ServicesURL)
	} else {
		v.IdPToken = "curl -k -X POST " + v.TokenURL
		v.CurlEcho = fmt.Sprintf(`curl -k -H "Authorization: Bearer $(curl -ks -X POST %s | jq -r .token)" %s`, v.TokenURL, v.EchoURL)
		v.CurlMint = fmt.Sprintf(`curl -k -X POST -H "Authorization: Bearer $(curl -ks -X POST %s | jq -r .token)" %s/sandbox-echo/auth/ticket`, v.TokenURL, cfg.ServicesURL)
	}
	v.CurlBad = `curl -ki -H "Authorization: Bearer not-a-token" ` + v.EchoURL
}

// ServeHTTP answers the page under Path, its style sheet and /healthz; every other path is a 404.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		httpjson.Write(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
		return
	}
	switch r.URL.Path {
	case "/healthz", Path + "/healthz":
		httpjson.Healthz(w, r)
	case Path:
		http.Redirect(w, r, Path+"/", http.StatusPermanentRedirect)
	case Path + "/":
		s.serve(w, r, "text/html; charset=utf-8", []byte(s.page))
	case Path + "/guide.css":
		s.serve(w, r, "text/css; charset=utf-8", s.css)
	default:
		httpjson.Write(w, http.StatusNotFound, map[string]string{"error": "not found", "path": r.URL.Path})
	}
}

// serve sets what keeps the page to its own style sheet: no script at all, no framing, no referrer.
func (s *Server) serve(w http.ResponseWriter, r *http.Request, contentType string, body []byte) {
	h := w.Header()
	h.Set("Content-Security-Policy", "default-src 'none'; style-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("X-Frame-Options", "DENY")
	h.Set("Content-Type", contentType)
	h.Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		_, _ = w.Write(body)
	}
}
