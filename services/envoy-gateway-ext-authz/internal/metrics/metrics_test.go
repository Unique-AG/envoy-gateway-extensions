package metrics

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestHandler(t *testing.T) {
	t.Parallel()
	m := New()
	m.Decision("jwt", OutcomeAllowed, "", 3*time.Millisecond)
	m.Decision("jwt", OutcomeDenied, "missing_credential", time.Millisecond)
	m.DependencyError(DependencyKeySet)
	srv := httptest.NewServer(m.Handler())
	t.Cleanup(srv.Close)
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL, http.NoBody)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range []string{
		`ext_authz_decisions_total{mode="jwt",outcome="allowed"} 1`,
		`ext_authz_decisions_total{mode="jwt",outcome="denied"} 1`,
		`ext_authz_denials_total{mode="jwt",reason="missing_credential"} 1`,
		`ext_authz_dependency_errors_total{dependency="key_set"} 1`,
		`ext_authz_check_duration_seconds_count{mode="jwt"} 2`,
		`go_goroutines`,
	} {
		if !strings.Contains(string(body), line) {
			t.Errorf("metrics lack %s", line)
		}
	}
}
