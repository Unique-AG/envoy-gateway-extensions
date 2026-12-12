// Command monitoring-check is the readiness check of the sandbox's optional monitoring stage: it waits until the
// stack's Prometheus reports every given scrape job up and its Grafana lists every given dashboard. It reads both
// through the API server's service proxy with the pinned kubectl, so it needs no route and no port on the host.
// Usage: go run ./monitoring-check -kubectl <kubectl> -context <context> -release <namespace>/<name>
// [-grafana-path /grafana/] [-job <job>]... [-dashboard <uid>]... [-timeout 5m]
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"slices"
	"strings"
	"time"
)

// listFlag collects the values of a flag given more than once.
type listFlag []string

func (l *listFlag) String() string { return strings.Join(*l, ",") }

func (l *listFlag) Set(v string) error {
	if v == "" {
		return errors.New("must not be empty")
	}
	*l = append(*l, v)
	return nil
}

type config struct {
	kubectl, context   string
	namespace, release string
	grafanaPath        string
	jobs, dashboards   []string
	timeout, interval  time.Duration
}

// getter reads one path of the Kubernetes API, as kubectl get --raw does.
type getter func(ctx context.Context, path string) ([]byte, error)

func kubectlGetter(kubectl, kubeContext string) getter {
	return func(ctx context.Context, path string) ([]byte, error) {
		//nolint:gosec // G204: the binary is the pinned kubectl of make; the arguments are separate words, not a shell line.
		cmd := exec.CommandContext(ctx, kubectl, "--context", kubeContext, "get", "--raw", path)
		var stderr strings.Builder
		cmd.Stderr = &stderr
		out, err := cmd.Output()
		if err != nil {
			return nil, fmt.Errorf("kubectl get --raw %s: %w: %s", path, err, strings.TrimSpace(stderr.String()))
		}
		return out, nil
	}
}

// proxyPath is the path of an HTTP request to a Service's named port through the API server's service proxy.
func proxyPath(namespace, service, port, path string) string {
	return fmt.Sprintf("/api/v1/namespaces/%s/services/http:%s:%s/proxy%s", namespace, service, port, path)
}

// upResponse is the part of a Prometheus instant query answer for up that names each target's job and value.
type upResponse struct {
	Status string `json:"status"`
	Data   struct {
		Result []struct {
			Metric map[string]string `json:"metric"`
			Value  [2]any            `json:"value"`
		} `json:"result"`
	} `json:"data"`
}

// downJobs returns a problem for every job of jobs that has no target in the answer to the query up, or a target that
// is not up.
func downJobs(body []byte, jobs []string) ([]string, error) {
	var resp upResponse
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, fmt.Errorf("parse the Prometheus answer: %w", err)
	}
	if resp.Status != "success" {
		return nil, fmt.Errorf("prometheus answered status %q", resp.Status)
	}
	total, up := map[string]int{}, map[string]int{}
	for _, r := range resp.Data.Result {
		job := r.Metric["job"]
		total[job]++
		if v, ok := r.Value[1].(string); ok && v == "1" {
			up[job]++
		}
	}
	var problems []string
	for _, job := range jobs {
		switch {
		case total[job] == 0:
			problems = append(problems, fmt.Sprintf("job %s: no target", job))
		case up[job] < total[job]:
			problems = append(problems, fmt.Sprintf("job %s: %d of %d targets up", job, up[job], total[job]))
		}
	}
	return problems, nil
}

// dashboard is the part of an entry of Grafana's dashboard search that identifies it.
type dashboard struct {
	UID string `json:"uid"`
}

// missingDashboards returns a problem for every UID of uids that the answer of Grafana's dashboard search lacks.
func missingDashboards(body []byte, uids []string) ([]string, error) {
	var found []dashboard
	if err := json.Unmarshal(body, &found); err != nil {
		return nil, fmt.Errorf("parse the Grafana answer: %w", err)
	}
	var problems []string
	for _, uid := range uids {
		if !slices.Contains(found, dashboard{UID: uid}) {
			problems = append(problems, fmt.Sprintf("dashboard %s: not listed by Grafana", uid))
		}
	}
	return problems, nil
}

// check asks Prometheus and Grafana once and returns what is not there yet. An error of a request is a problem too:
// the stack may still be starting.
func check(ctx context.Context, get getter, cfg config) []string {
	var problems []string
	if len(cfg.jobs) > 0 {
		body, err := get(ctx, proxyPath(cfg.namespace, cfg.release+"-prometheus", "http-web", "/api/v1/query?query=up"))
		if err == nil {
			var down []string
			down, err = downJobs(body, cfg.jobs)
			problems = append(problems, down...)
		}
		if err != nil {
			problems = append(problems, err.Error())
		}
	}
	if len(cfg.dashboards) > 0 {
		path := strings.TrimSuffix(cfg.grafanaPath, "/") + "/api/search?type=dash-db"
		body, err := get(ctx, proxyPath(cfg.namespace, cfg.release+"-grafana", "http-web", path))
		if err == nil {
			var missing []string
			missing, err = missingDashboards(body, cfg.dashboards)
			problems = append(problems, missing...)
		}
		if err != nil {
			problems = append(problems, err.Error())
		}
	}
	return problems
}

// wait repeats check until it finds no problem or the timeout ends, and then fails with the last problems.
func wait(ctx context.Context, get getter, cfg config, out io.Writer) error {
	ctx, cancel := context.WithTimeout(ctx, cfg.timeout)
	defer cancel()
	for {
		problems := check(ctx, get, cfg)
		if len(problems) == 0 {
			_, _ = fmt.Fprintf(out, "monitoring ready: %d jobs up, %d dashboards listed\n", len(cfg.jobs), len(cfg.dashboards))
			return nil
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("monitoring not ready after %s: %s", cfg.timeout, strings.Join(problems, "; "))
		case <-time.After(cfg.interval):
		}
	}
}

func parseFlags(args []string) (config, error) {
	fs := flag.NewFlagSet("monitoring-check", flag.ContinueOnError)
	cfg := config{interval: 5 * time.Second}
	var release string
	var jobs, dashboards listFlag
	fs.StringVar(&cfg.kubectl, "kubectl", "kubectl", "the kubectl binary")
	fs.StringVar(&cfg.context, "context", "", "the kube context of the sandbox")
	fs.StringVar(&release, "release", "", "the <namespace>/<name> of the stack's release")
	fs.StringVar(&cfg.grafanaPath, "grafana-path", "/", "the path Grafana serves under")
	fs.Var(&jobs, "job", "a scrape job that must be up (repeatable)")
	fs.Var(&dashboards, "dashboard", "the UID of a dashboard Grafana must list (repeatable)")
	fs.DurationVar(&cfg.timeout, "timeout", 5*time.Minute, "how long to wait")
	if err := fs.Parse(args); err != nil {
		return config{}, fmt.Errorf("parse the flags: %w", err)
	}
	namespace, name, ok := strings.Cut(release, "/")
	if !ok || namespace == "" || name == "" || strings.Contains(name, "/") {
		return config{}, fmt.Errorf("-release %q must be <namespace>/<name>", release)
	}
	if cfg.context == "" {
		return config{}, errors.New("-context is required")
	}
	if len(jobs) == 0 && len(dashboards) == 0 {
		return config{}, errors.New("nothing to check: give -job or -dashboard")
	}
	cfg.namespace, cfg.release, cfg.jobs, cfg.dashboards = namespace, name, jobs, dashboards
	return cfg, nil
}

func main() {
	if err := run(os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "monitoring-check:", err)
		os.Exit(1)
	}
}

func run(args []string, stdout io.Writer) error {
	cfg, err := parseFlags(args)
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	return wait(ctx, kubectlGetter(cfg.kubectl, cfg.context), cfg, stdout)
}
