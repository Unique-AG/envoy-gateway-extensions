package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"
)

// queueEvent is the event of the workflow runs the merge queue starts on the commit it then lands on main.
const queueEvent = "merge_group"

// workflowDir is where GitHub reads workflows from; the Actions API names a run's workflow by its path below the root.
const workflowDir = ".github/workflows"

var (
	fullSHA        = regexp.MustCompile(`^[0-9a-f]{40}$`)
	repositoryName = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$`)
)

// workflowRun is one run as the Actions API lists it; status and conclusion are those of its latest attempt.
type workflowRun struct {
	ID         int64     `json:"id"`
	Name       string    `json:"name"`
	Path       string    `json:"path"`
	Status     string    `json:"status"`
	Conclusion string    `json:"conclusion"`
	HTMLURL    string    `json:"html_url"`
	CreatedAt  time.Time `json:"created_at"`
}

func (r workflowRun) String() string {
	state := r.Status
	if r.Status == "completed" {
		state = r.Conclusion
	}
	if r.HTMLURL == "" {
		return fmt.Sprintf("%s (%s)", r.Path, state)
	}
	return fmt.Sprintf("%s (%s) %s", r.Path, state, r.HTMLURL)
}

// runLister returns the merge queue's runs on the commit and the HTTP status of the answer.
type runLister func(ctx context.Context) ([]workflowRun, int, error)

// runsClient lists the workflow runs of one repository through the Actions API.
type runsClient struct {
	api        string
	repository string
	sha        string
	token      string
	http       *http.Client
}

// queueRuns lists every merge_group run on the commit, page by page.
func (c *runsClient) queueRuns(ctx context.Context) ([]workflowRun, int, error) {
	var all []workflowRun
	for page := 1; ; page++ {
		var batch struct {
			TotalCount int           `json:"total_count"`
			Runs       []workflowRun `json:"workflow_runs"`
		}
		target := fmt.Sprintf("%s/repos/%s/actions/runs?event=%s&head_sha=%s&per_page=100&page=%d",
			strings.TrimSuffix(c.api, "/"), c.repository, queueEvent, c.sha, page)
		status, err := githubRequest(ctx, c.http, c.token, http.MethodGet, target, &batch)
		if err != nil {
			return nil, status, fmt.Errorf("list the %s runs on %s: %w", queueEvent, c.sha, err)
		}
		all = append(all, batch.Runs...)
		if len(batch.Runs) < 100 || len(all) >= batch.TotalCount {
			return all, status, nil
		}
	}
}

// queueWorkflows returns the path of every workflow in dir that triggers on merge_group, the set the queue ran on the
// commit whose checkout dir belongs to. Each of require (file names) must be among them.
func queueWorkflows(dir string, require []string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("read the workflows: %w", err)
	}
	var out []string
	for _, e := range entries {
		if e.IsDir() || (filepath.Ext(e.Name()) != ".yaml" && filepath.Ext(e.Name()) != ".yml") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, e.Name())) //nolint:gosec // G304: a workflow of the folder make names.
		if err != nil {
			return nil, fmt.Errorf("read workflow %s: %w", e.Name(), err)
		}
		queued, err := triggersQueue(data)
		if err != nil {
			return nil, fmt.Errorf("workflow %s: %w", e.Name(), err)
		}
		if queued {
			out = append(out, path.Join(workflowDir, e.Name()))
		}
	}
	for _, r := range require {
		if !slices.Contains(out, path.Join(workflowDir, r)) {
			return nil, fmt.Errorf("workflow %s must run in the merge queue, but %s holds no such workflow with a %s trigger",
				r, dir, queueEvent)
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("no workflow in %s triggers on %s", dir, queueEvent)
	}
	return out, nil
}

// triggersQueue says whether a workflow's on: names merge_group, in any of its three forms.
func triggersQueue(data []byte) (bool, error) {
	var wf struct {
		On yaml.Node `yaml:"on"`
	}
	if err := yaml.Unmarshal(data, &wf); err != nil {
		return false, fmt.Errorf("parse: %w", err)
	}
	switch wf.On.Kind {
	case yaml.ScalarNode:
		return wf.On.Value == queueEvent, nil
	case yaml.SequenceNode:
		return slices.ContainsFunc(wf.On.Content, func(n *yaml.Node) bool { return n.Value == queueEvent }), nil
	case yaml.MappingNode:
		for i := 0; i < len(wf.On.Content); i += 2 {
			if wf.On.Content[i].Value == queueEvent {
				return true, nil
			}
		}
		return false, nil
	default:
		return false, errors.New("no on: key")
	}
}

// queueState sorts the required workflows by the latest run each has on the commit; pending holds a run without a URL
// for a workflow that has none yet.
type queueState struct {
	passed, pending, failed []workflowRun
}

func judge(runs []workflowRun, required []string) queueState {
	latest := map[string]workflowRun{}
	for _, r := range runs {
		cur, ok := latest[r.Path]
		if !ok || r.CreatedAt.After(cur.CreatedAt) || (r.CreatedAt.Equal(cur.CreatedAt) && r.ID > cur.ID) {
			latest[r.Path] = r
		}
	}
	var s queueState
	for _, p := range required {
		r, ok := latest[p]
		switch {
		case !ok:
			s.pending = append(s.pending, workflowRun{Path: p, Status: "not started"})
		case r.Status != "completed":
			s.pending = append(s.pending, r)
		case r.Conclusion == "success":
			s.passed = append(s.passed, r)
		default:
			s.failed = append(s.failed, r)
		}
	}
	return s
}

// queueCheck polls the merge queue's runs on one commit until every required workflow passed, one failed, or ctx
// ends. A server error or rate limit is retried at the next look; any other API error ends the check.
type queueCheck struct {
	runs     runLister
	required []string
	interval time.Duration
	out      io.Writer
}

func (q queueCheck) wait(ctx context.Context) ([]workflowRun, error) {
	var last queueState
	for {
		runs, status, err := q.runs(ctx)
		switch {
		case err != nil && ctx.Err() != nil:
			return nil, q.timedOut(last)
		case err != nil && status != 0 && status < 500 && status != http.StatusTooManyRequests:
			return nil, err
		case err != nil:
			if err := report(q.out, fmt.Sprintf("retrying: %v", err)); err != nil {
				return nil, err
			}
		case len(runs) == 0:
			return nil, fmt.Errorf("no %s run on this commit: it did not land through the merge queue, so nothing "+
				"proves it was tested; land the change as a new commit through the queue", queueEvent)
		default:
			last = judge(runs, q.required)
			if len(last.failed) > 0 {
				return nil, fmt.Errorf("the merge queue's checks on this commit did not pass: %s", listRuns(last.failed))
			}
			if len(last.pending) == 0 {
				return last.passed, nil
			}
			if err := report(q.out, "waiting for "+listRuns(last.pending)); err != nil {
				return nil, err
			}
		}
		select {
		case <-ctx.Done():
			return nil, q.timedOut(last)
		case <-time.After(q.interval):
		}
	}
}

func (q queueCheck) timedOut(last queueState) error {
	if len(last.pending) == 0 {
		return errors.New("timed out before the merge queue's runs on this commit could be read")
	}
	return fmt.Errorf("timed out waiting for the merge queue's checks on this commit: %s", listRuns(last.pending))
}

func listRuns(runs []workflowRun) string {
	parts := make([]string, 0, len(runs))
	for _, r := range runs {
		parts = append(parts, r.String())
	}
	return strings.Join(parts, "; ")
}

// verifyInput is what verify-tested checks: that the checkout is sha and the merge queue's checks passed on it.
type verifyInput struct {
	repository string
	sha        string
	workflows  string
	require    repeated
	interval   time.Duration
	summary    string
}

// verifyTested fails unless the checkout is in.sha and every workflow the merge queue runs passed on exactly that
// commit, and then records the commit and its tree in the summary file.
func verifyTested(ctx context.Context, in verifyInput, git gitRunner, runs runLister, w io.Writer) error {
	if !fullSHA.MatchString(in.sha) {
		return fmt.Errorf("-sha %q: want a full commit sha", in.sha)
	}
	if !repositoryName.MatchString(in.repository) {
		return fmt.Errorf("-repository %q: want owner/name", in.repository)
	}
	required, err := queueWorkflows(in.workflows, in.require)
	if err != nil {
		return err
	}
	head, err := git(ctx, "rev-parse", "HEAD")
	if err != nil {
		return fmt.Errorf("read the checkout's commit: %w", err)
	}
	if strings.TrimSpace(head) != in.sha {
		return fmt.Errorf("the checkout is %s, not the commit %s to verify", strings.TrimSpace(head), in.sha)
	}
	tree, err := git(ctx, "rev-parse", in.sha+"^{tree}")
	if err != nil {
		return fmt.Errorf("read the tree of %s: %w", in.sha, err)
	}
	passed, err := queueCheck{runs: runs, required: required, interval: in.interval, out: w}.wait(ctx)
	if err != nil {
		return err
	}
	for _, r := range passed {
		if err := report(w, "passed "+r.String()); err != nil {
			return err
		}
	}
	if err := report(w, fmt.Sprintf("commit %s (tree %s) passed the merge queue", in.sha, strings.TrimSpace(tree))); err != nil {
		return err
	}
	if in.summary == "" {
		return nil
	}
	return writeSummary(in.summary, in.sha, strings.TrimSpace(tree), passed)
}

// writeSummary appends the verdict as Markdown, the format of a job summary.
func writeSummary(file, sha, tree string, passed []workflowRun) error {
	var b strings.Builder
	fmt.Fprintf(&b, "### Tested by the merge queue\n\nCommit `%s`, tree `%s`: every workflow the merge queue runs "+
		"passed on this commit, the one the artifacts are built from.\n\n| Workflow | Run |\n| --- | --- |\n", sha, tree)
	for _, r := range passed {
		fmt.Fprintf(&b, "| %s (`%s`) | [%s](%s) |\n", r.Name, r.Path, r.Conclusion, r.HTMLURL)
	}
	f, err := os.OpenFile(file, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600) //nolint:gosec // G304: the summary file make names.
	if err != nil {
		return fmt.Errorf("open the summary: %w", err)
	}
	if _, err := f.WriteString(b.String()); err != nil {
		_ = f.Close()
		return fmt.Errorf("write the summary: %w", err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("write the summary: %w", err)
	}
	return nil
}
