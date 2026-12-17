package main

import (
	"context"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"
)

// mapEnv looks the variables up in vars, as os.Getenv does in the environment.
func mapEnv(vars map[string]string) env {
	return func(name string) string { return vars[name] }
}

func TestNewHandlerPicksRoleAndPort(t *testing.T) {
	t.Parallel()
	vars := mapEnv(map[string]string{"MOCK_IDP_ISSUER": "https://id.mock.test", "MOCK_IDP_PROJECT_ID": "1"})
	for role, port := range map[string]string{"backend": "8080", "idp": "8080", "api-key-validator": "8088"} {
		handler, got, err := newHandler(role, vars)
		if err != nil || handler == nil || got != port {
			t.Errorf("role %s: handler %v port %q err %v, want port %s", role, handler, got, err, port)
		}
	}
	web := mapEnv(map[string]string{"MOCK_WEB_CONFIG_DIR": "/config", "MOCK_WEB_SERVICES_ORIGIN": "https://api.mock.test:8443"})
	if handler, port, err := newHandler("webclient", web); err != nil || handler == nil || port != "8080" {
		t.Errorf("role webclient: handler %v port %q err %v, want port 8080", handler, port, err)
	}
	guideEnv := mapEnv(map[string]string{"MOCK_GUIDE_CONFIG": `{"idp":"mock","gateway":"kong","cni":"cilium","servicesURL":"https://api.mock.test","appURL":"https://app.mock.test","idpURL":"https://id.mock.test","docsURL":"https://docs.mock.test"}`})
	if handler, port, err := newHandler("guide", guideEnv); err != nil || handler == nil || port != "8080" {
		t.Errorf("role guide: handler %v port %q err %v, want port 8080", handler, port, err)
	}
	proxy := mapEnv(map[string]string{"MOCK_PROXY_TARGET": "http://login.mock.test:3000"})
	if handler, port, err := newHandler("hostproxy", proxy); err != nil || handler == nil || port != "8080" {
		t.Errorf("role hostproxy: handler %v port %q err %v, want port 8080", handler, port, err)
	}
	for _, role := range []string{"", "gateway"} {
		if _, _, err := newHandler(role, vars); err == nil {
			t.Errorf("role %q accepted", role)
		}
	}
}

func TestRunSetupFailsOnBadSettings(t *testing.T) {
	t.Parallel()
	cases := map[string]struct {
		vars map[string]string
		want string
	}{
		"config missing":    {map[string]string{}, "MOCK_SETUP_CONFIG is required"},
		"config unreadable": {map[string]string{"MOCK_SETUP_CONFIG": t.TempDir() + "/absent.json"}, "absent.json"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			err := runSetup(mapEnv(tc.vars))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error %v, want one naming %s", err, tc.want)
			}
		})
	}
}

func TestNewHandlerFailsOnBadSettings(t *testing.T) {
	t.Parallel()
	cases := map[string]struct {
		role string
		vars map[string]string
		want string
	}{
		"port not a number":      {"api-key-validator", map[string]string{"MOCK_PORT": "http"}, "MOCK_PORT"},
		"port out of range":      {"backend", map[string]string{"MOCK_PORT": "65536"}, "MOCK_PORT"},
		"upload limit malformed": {"backend", map[string]string{"MOCK_UPLOAD_LIMIT": "lots"}, "MOCK_UPLOAD_LIMIT"},
		"webclient without dir":  {"webclient", map[string]string{"MOCK_WEB_SERVICES_ORIGIN": "https://g.mock.test"}, "MOCK_WEB_CONFIG_DIR is required"},
		"webclient no origin":    {"webclient", map[string]string{"MOCK_WEB_CONFIG_DIR": "/c"}, "MOCK_WEB_SERVICES_ORIGIN is required"},
		"webclient bad origin": {
			"webclient",
			map[string]string{"MOCK_WEB_CONFIG_DIR": "/c", "MOCK_WEB_SERVICES_ORIGIN": "http://g.mock.test"},
			"services origin",
		},
		"webclient bad path": {
			"webclient",
			map[string]string{"MOCK_WEB_CONFIG_DIR": "/c", "MOCK_WEB_SERVICES_ORIGIN": "https://g.mock.test", "MOCK_WEB_PATH": "x/"},
			"path must",
		},
		"idp without issuer": {"idp", map[string]string{"MOCK_IDP_PROJECT_ID": "1"}, "MOCK_IDP_ISSUER is required"},
		"idp without project": {
			"idp",
			map[string]string{"MOCK_IDP_ISSUER": "https://id.mock.test"},
			"MOCK_IDP_PROJECT_ID is required",
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, _, err := newHandler(tc.role, mapEnv(tc.vars))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error %v, want one naming %s", err, tc.want)
			}
		})
	}
}

func TestServeWaitsForRequestsInFlight(t *testing.T) {
	t.Parallel()
	started, release := make(chan struct{}), make(chan struct{})
	srv := &http.Server{ReadHeaderTimeout: time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		close(started)
		<-release
		_, _ = w.Write([]byte("done"))
	})}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithCancel(t.Context())
	served := make(chan error, 1)
	go func() { served <- serve(ctx, srv, ln, 10*time.Millisecond) }()

	answered := make(chan string, 1)
	go func() {
		resp, err := http.Get("http://" + ln.Addr().String())
		if err != nil {
			answered <- err.Error()
			return
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		answered <- string(body)
	}()
	<-started
	stop()
	select {
	case err := <-served:
		t.Fatalf("serve returned while a request was in flight: %v", err)
	case <-time.After(300 * time.Millisecond):
	}
	close(release)
	if got := <-answered; got != "done" {
		t.Fatalf("request in flight got %q, want the full answer", got)
	}
	if err := <-served; err != nil {
		t.Fatalf("serve: %v", err)
	}
}
