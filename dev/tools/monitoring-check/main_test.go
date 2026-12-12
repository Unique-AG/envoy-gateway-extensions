package main

import (
	"context"
	"errors"
	"io"
	"slices"
	"strings"
	"testing"
	"time"
)

const upAnswer = `{"status":"success","data":{"resultType":"vector","result":[
{"metric":{"__name__":"up","job":"authz"},"value":[1700000000,"1"]},
{"metric":{"__name__":"up","job":"authz"},"value":[1700000000,"1"]},
{"metric":{"__name__":"up","job":"proxy"},"value":[1700000000,"1"]},
{"metric":{"__name__":"up","job":"proxy"},"value":[1700000000,"0"]}]}}`

func TestDownJobs(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		body string
		jobs []string
		want []string
		err  string
	}{
		{name: "every target up", body: upAnswer, jobs: []string{"authz"}},
		{name: "one target down", body: upAnswer, jobs: []string{"proxy"}, want: []string{"job proxy: 1 of 2 targets up"}},
		{name: "no target", body: upAnswer, jobs: []string{"controller"}, want: []string{"job controller: no target"}},
		{name: "failed query", body: `{"status":"error"}`, jobs: []string{"authz"}, err: `status "error"`},
		{name: "not JSON", body: `<html>`, jobs: []string{"authz"}, err: "parse the Prometheus answer"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := downJobs([]byte(tc.body), tc.jobs)
			if tc.err != "" {
				if err == nil || !strings.Contains(err.Error(), tc.err) {
					t.Fatalf("downJobs() error = %v, want %q", err, tc.err)
				}
				return
			}
			if err != nil || !slices.Equal(got, tc.want) {
				t.Errorf("downJobs() = %v, %v, want %v", got, err, tc.want)
			}
		})
	}
}

func TestMissingDashboards(t *testing.T) {
	t.Parallel()
	body := []byte(`[{"uid":"authz","title":"Authz"},{"uid":"global","title":"Global"}]`)
	got, err := missingDashboards(body, []string{"authz", "clusters"})
	if err != nil || !slices.Equal(got, []string{"dashboard clusters: not listed by Grafana"}) {
		t.Errorf("missingDashboards() = %v, %v", got, err)
	}
	if _, err := missingDashboards([]byte(`{"message":"Unauthorized"}`), []string{"authz"}); err == nil {
		t.Error("missingDashboards() of an error object: want an error")
	}
}

// fakeGetter answers each path from answers; a path without an answer fails like an unreachable service.
func fakeGetter(answers map[string]string) getter {
	return func(_ context.Context, path string) ([]byte, error) {
		body, ok := answers[path]
		if !ok {
			return nil, errors.New("no endpoints available for service " + path)
		}
		return []byte(body), nil
	}
}

func testConfig() config {
	return config{
		namespace: "system", release: "stack", grafanaPath: "/grafana/",
		jobs: []string{"authz"}, dashboards: []string{"authz"},
		timeout: time.Second, interval: time.Millisecond,
	}
}

const (
	prometheusPath = "/api/v1/namespaces/system/services/http:stack-prometheus:http-web/proxy/api/v1/query?query=up"
	grafanaPath    = "/api/v1/namespaces/system/services/http:stack-grafana:http-web/proxy/grafana/api/search?type=dash-db"
)

func TestCheck(t *testing.T) {
	t.Parallel()
	ready := fakeGetter(map[string]string{prometheusPath: upAnswer, grafanaPath: `[{"uid":"authz"}]`})
	if problems := check(t.Context(), ready, testConfig()); len(problems) != 0 {
		t.Errorf("check() = %v, want no problem", problems)
	}
	starting := fakeGetter(map[string]string{grafanaPath: `[]`})
	problems := check(t.Context(), starting, testConfig())
	if len(problems) != 2 || !strings.Contains(problems[0], "no endpoints") || problems[1] != "dashboard authz: not listed by Grafana" {
		t.Errorf("check() = %v, want the unreachable Prometheus and the missing dashboard", problems)
	}
}

func TestWait(t *testing.T) {
	t.Parallel()
	ready := fakeGetter(map[string]string{prometheusPath: upAnswer, grafanaPath: `[{"uid":"authz"}]`})
	if err := wait(t.Context(), ready, testConfig(), io.Discard); err != nil {
		t.Errorf("wait() = %v, want nil", err)
	}
	cfg := testConfig()
	cfg.timeout = 20 * time.Millisecond
	err := wait(t.Context(), fakeGetter(nil), cfg, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "monitoring not ready after 20ms") {
		t.Errorf("wait() = %v, want a timeout naming the problems", err)
	}
}

func TestParseFlags(t *testing.T) {
	t.Parallel()
	cfg, err := parseFlags([]string{"-context", "kind-x", "-release", "system/stack", "-job", "a", "-job", "b", "-dashboard", "d"})
	if err != nil || cfg.namespace != "system" || cfg.release != "stack" || !slices.Equal(cfg.jobs, []string{"a", "b"}) ||
		!slices.Equal(cfg.dashboards, []string{"d"}) {
		t.Fatalf("parseFlags() = %+v, %v", cfg, err)
	}
	for _, args := range [][]string{
		{"-context", "kind-x", "-release", "stack", "-job", "a"},
		{"-release", "system/stack", "-job", "a"},
		{"-context", "kind-x", "-release", "system/stack"},
		{"-context", "kind-x", "-release", "system/stack", "-job", ""},
	} {
		if _, err := parseFlags(args); err == nil {
			t.Errorf("parseFlags(%q): want an error", args)
		}
	}
}
