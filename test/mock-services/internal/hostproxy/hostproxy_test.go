package hostproxy

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// upstream answers with the request line and the headers the proxy decides.
func upstream(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Seen-Host", r.Host)
		w.Header().Set("X-Seen-Forwarded-Host", r.Header.Get("X-Forwarded-Host"))
		w.Header().Set("X-Seen-Forwarded-Proto", r.Header.Get("X-Forwarded-Proto"))
		w.Header().Set("X-Seen-Public-Host", r.Header.Get("X-Zitadel-Public-Host"))
		w.Header().Set("X-Seen-Request", r.Method+" "+r.URL.RequestURI())
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestForwardsTheDialledHostWithItsPort(t *testing.T) {
	t.Parallel()
	up := upstream(t)
	handler, err := New(up.URL)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "http://id.example.test:8443/ui/v2/login/loginname?requestId=1", strings.NewReader("x"))
	req.Header.Set("X-Forwarded-Host", "id.example.test") // what the gateway sends: no port
	req.Header.Set("X-Forwarded-Proto", "https")
	req.Header.Set("X-Zitadel-Public-Host", "spoofed.example.test")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	resp := rec.Result()
	defer resp.Body.Close()
	if got := resp.Header.Get("X-Seen-Request"); got != "POST /ui/v2/login/loginname?requestId=1" {
		t.Errorf("upstream saw %q", got)
	}
	for header, want := range map[string]string{
		"X-Seen-Host": "id.example.test:8443", "X-Seen-Forwarded-Host": "id.example.test:8443",
		"X-Seen-Forwarded-Proto": "https", "X-Seen-Public-Host": "id.example.test:8443",
	} {
		if got := resp.Header.Get(header); got != want {
			t.Errorf("%s = %q, want %q", header, got, want)
		}
	}
}

func TestHealthzIsAnsweredWithoutTheUpstream(t *testing.T) {
	t.Parallel()
	handler, err := New("http://127.0.0.1:1") // nothing listens there
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/healthz", http.NoBody))
	if rec.Code != http.StatusOK {
		t.Errorf("healthz answered %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/ui/v2/login", http.NoBody))
	if rec.Code != http.StatusBadGateway {
		t.Errorf("a dead upstream answered %d, want 502", rec.Code)
	}
}

func TestNewChecksTheTarget(t *testing.T) {
	t.Parallel()
	for _, bad := range []string{"", "zitadel-login:3000", "ftp://h", "http://", "http://h/path", "http://u@h", "http://h?q=1"} {
		if _, err := New(bad); err == nil {
			t.Errorf("target %q accepted", bad)
		}
	}
	for _, good := range []string{"http://zitadel-login:3000", "http://zitadel-login.idp:3000/", "https://h"} {
		if _, err := New(good); err != nil {
			t.Errorf("target %q: %v", good, err)
		}
	}
}
