package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

const testSHA = "0123456789abcdef0123456789abcdef01234567"

func testRun(path, status, conclusion string, id int64) workflowRun {
	return workflowRun{
		ID: id, Name: filepath.Base(path), Path: path, Status: status, Conclusion: conclusion,
		HTMLURL: fmt.Sprintf("https://github.example/runs/%d", id), CreatedAt: testNow.Add(time.Duration(id) * time.Second),
	}
}

func TestTriggersQueue(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		on      string
		want    bool
		wantErr string
	}{
		{name: "mapping", on: "on:\n  pull_request:\n  merge_group:\n    types: [checks_requested]\n", want: true},
		{name: "sequence", on: "on: [push, merge_group]\n", want: true},
		{name: "scalar", on: "on: merge_group\n", want: true},
		{name: "push only", on: "on:\n  push:\n    branches: [main]\n", want: false},
		{name: "no trigger", on: "name: x\n", wantErr: "no on: key"},
		{name: "not YAML", on: "on: [\n", wantErr: "parse"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, err := triggersQueue([]byte(tt.on))
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("triggersQueue() = %v, want %q", err, tt.wantErr)
				}
				return
			}
			if err != nil || got != tt.want {
				t.Fatalf("triggersQueue() = %v, %v, want %v", got, err, tt.want)
			}
		})
	}
}

// testWorkflows writes a workflow folder: two queue workflows, one that runs only on push, and a file to ignore.
func testWorkflows(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	files := map[string]string{
		"e2e.yaml":     "on:\n  pull_request:\n  merge_group:\n",
		"gate.yml":     "on: [pull_request, merge_group]\n",
		"publish.yaml": "on:\n  push:\n",
		"README.md":    "not a workflow",
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestQueueWorkflows(t *testing.T) {
	t.Parallel()
	dir := testWorkflows(t)
	tests := []struct {
		name    string
		dir     string
		require []string
		want    string
		wantErr string
	}{
		{name: "every queue workflow", dir: dir, require: []string{"e2e.yaml"}, want: ".github/workflows/e2e.yaml .github/workflows/gate.yml"},
		{name: "a required workflow outside the queue", dir: dir, require: []string{"publish.yaml"}, wantErr: "publish.yaml must run in the merge queue"},
		{name: "a required workflow that does not exist", dir: dir, require: []string{"gone.yaml"}, wantErr: "gone.yaml"},
		{name: "no folder", dir: filepath.Join(dir, "missing"), wantErr: "read the workflows"},
		{name: "no queue workflow", dir: t.TempDir(), wantErr: "no workflow"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, err := queueWorkflows(tt.dir, tt.require)
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("queueWorkflows() = %v, want %q", err, tt.wantErr)
				}
				return
			}
			if err != nil || strings.Join(got, " ") != tt.want {
				t.Fatalf("queueWorkflows() = %v, %v, want %s", got, err, tt.want)
			}
		})
	}
}

func TestJudge(t *testing.T) {
	t.Parallel()
	required := []string{"a.yaml", "b.yaml"}
	tests := []struct {
		name                    string
		runs                    []workflowRun
		passed, pending, failed int
	}{
		{name: "all passed", runs: []workflowRun{testRun("a.yaml", "completed", "success", 1), testRun("b.yaml", "completed", "success", 2)}, passed: 2},
		{name: "one still going", runs: []workflowRun{testRun("a.yaml", "completed", "success", 1), testRun("b.yaml", "in_progress", "", 2)}, passed: 1, pending: 1},
		{name: "one not started", runs: []workflowRun{testRun("a.yaml", "completed", "success", 1)}, passed: 1, pending: 1},
		{name: "a skipped run is no pass", runs: []workflowRun{testRun("a.yaml", "completed", "skipped", 1), testRun("b.yaml", "completed", "success", 2)}, passed: 1, failed: 1},
		{
			name: "the latest run counts",
			runs: []workflowRun{
				testRun("a.yaml", "completed", "failure", 1), testRun("a.yaml", "completed", "success", 3),
				testRun("b.yaml", "completed", "success", 2), testRun("b.yaml", "completed", "cancelled", 4),
			},
			passed: 1, failed: 1,
		},
		{name: "other workflows do not count", runs: []workflowRun{testRun("c.yaml", "completed", "failure", 1)}, pending: 2},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s := judge(tt.runs, required)
			if len(s.passed) != tt.passed || len(s.pending) != tt.pending || len(s.failed) != tt.failed {
				t.Fatalf("judge() = %d passed, %d pending, %d failed, want %d, %d, %d",
					len(s.passed), len(s.pending), len(s.failed), tt.passed, tt.pending, tt.failed)
			}
		})
	}
}

// fakeActions answers the run listing with the next of its answers, the last one again once they run out; an answer
// with a status serves that error instead.
type fakeActions struct {
	mu      sync.Mutex
	answers []fakeAnswer
	calls   int
	pages   []string
}

type fakeAnswer struct {
	status int
	runs   []workflowRun
}

func (f *fakeActions) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	q := r.URL.Query()
	if r.Header.Get("Authorization") != "Bearer token" {
		http.Error(w, "bad credentials", http.StatusUnauthorized)
		return
	}
	if r.URL.Path != "/repos/example/repo/actions/runs" || q.Get("event") != "merge_group" || q.Get("head_sha") != testSHA {
		http.Error(w, "unexpected request "+r.URL.String(), http.StatusBadRequest)
		return
	}
	a := f.answers[min(f.calls, len(f.answers)-1)]
	if q.Get("page") == "1" {
		f.calls++
	}
	f.pages = append(f.pages, q.Get("page"))
	if a.status != 0 {
		http.Error(w, "fake error", a.status)
		return
	}
	var page int
	_, _ = fmt.Sscan(q.Get("page"), &page)
	start := min((page-1)*100, len(a.runs))
	end := min(start+100, len(a.runs))
	_ = json.NewEncoder(w).Encode(map[string]any{"total_count": len(a.runs), "workflow_runs": a.runs[start:end]})
}

func passing(paths ...string) []workflowRun {
	out := make([]workflowRun, 0, len(paths))
	for i, p := range paths {
		out = append(out, testRun(p, "completed", "success", int64(100+i)))
	}
	return out
}

func gitAt(head string) gitRunner {
	return func(_ context.Context, args ...string) (string, error) {
		if args[1] == "HEAD" {
			return head + "\n", nil
		}
		return "fedcba9876543210fedcba9876543210fedcba98\n", nil
	}
}

func TestVerifyTested(t *testing.T) {
	t.Parallel()
	e2e, gate := ".github/workflows/e2e.yaml", ".github/workflows/gate.yml"
	noise := make([]workflowRun, 0, 150) // more runs than one page holds, of workflows outside the folder
	for i := range cap(noise) {
		noise = append(noise, testRun(fmt.Sprintf(".github/workflows/other-%d.yaml", i), "completed", "failure", int64(1000+i)))
	}
	tests := []struct {
		name      string
		answers   []fakeAnswer
		head      string
		timeout   time.Duration
		wantErr   string
		wantCalls int
	}{
		{name: "everything passed", answers: []fakeAnswer{{runs: passing(e2e, gate)}}, wantCalls: 1},
		{
			name:      "the end-to-end run finishes while waiting",
			answers:   []fakeAnswer{{runs: []workflowRun{testRun(e2e, "in_progress", "", 1), testRun(gate, "completed", "success", 2)}}, {runs: passing(e2e, gate)}},
			wantCalls: 2,
		},
		{
			name:      "a workflow starts late",
			answers:   []fakeAnswer{{runs: passing(gate)}, {runs: passing(e2e, gate)}},
			wantCalls: 2,
		},
		{
			name:      "server errors are retried",
			answers:   []fakeAnswer{{status: http.StatusBadGateway}, {runs: passing(e2e, gate)}},
			wantCalls: 2,
		},
		{name: "runs over two pages", answers: []fakeAnswer{{runs: append(noise, passing(e2e, gate)...)}}, wantCalls: 1},
		{
			name:    "a failed run",
			answers: []fakeAnswer{{runs: []workflowRun{testRun(e2e, "completed", "failure", 7), testRun(gate, "completed", "success", 2)}}},
			wantErr: "did not pass: .github/workflows/e2e.yaml (failure) https://github.example/runs/7", wantCalls: 1,
		},
		{name: "no merge queue run", answers: []fakeAnswer{{runs: nil}}, wantErr: "did not land through the merge queue", wantCalls: 1},
		{name: "a client error ends the check", answers: []fakeAnswer{{status: http.StatusForbidden}}, wantErr: "403", wantCalls: 1},
		{
			name:    "still going at the timeout",
			answers: []fakeAnswer{{runs: []workflowRun{testRun(e2e, "queued", "", 8), testRun(gate, "completed", "success", 2)}}},
			timeout: 50 * time.Millisecond,
			wantErr: "timed out waiting for the merge queue's checks on this commit: .github/workflows/e2e.yaml (queued) https://github.example/runs/8",
		},
		{name: "another checkout", answers: []fakeAnswer{{runs: passing(e2e, gate)}}, head: strings.Repeat("a", 40), wantErr: "the checkout is aaaa"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			fake := &fakeActions{answers: tt.answers}
			srv := httptest.NewServer(fake)
			t.Cleanup(srv.Close)
			timeout := 10 * time.Second
			if tt.timeout != 0 {
				timeout = tt.timeout
			}
			ctx, cancel := context.WithTimeout(context.Background(), timeout)
			t.Cleanup(cancel)
			summary := filepath.Join(t.TempDir(), "summary.md")
			in := verifyInput{
				repository: "example/repo", sha: testSHA, workflows: testWorkflows(t), require: repeated{"e2e.yaml"},
				interval: time.Millisecond, summary: summary,
			}
			c := &runsClient{api: srv.URL, repository: in.repository, sha: in.sha, token: "token", http: srv.Client()}
			head := testSHA
			if tt.head != "" {
				head = tt.head
			}
			var out bytes.Buffer
			err := verifyTested(ctx, in, gitAt(head), c.queueRuns, &out)
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("verifyTested() = %v, want %q", err, tt.wantErr)
				}
			} else if err != nil {
				t.Fatalf("verifyTested() = %v; output:\n%s", err, out.String())
			}
			if tt.wantCalls != 0 && fake.calls != tt.wantCalls {
				t.Errorf("listed the runs %d times, want %d", fake.calls, tt.wantCalls)
			}
			data, readErr := os.ReadFile(summary) //nolint:gosec // G304: a file of the test's temporary directory.
			if tt.wantErr != "" {
				if !errors.Is(readErr, os.ErrNotExist) {
					t.Errorf("a failed check wrote the summary: %v", readErr)
				}
				return
			}
			if readErr != nil || !strings.Contains(string(data), "Commit `"+testSHA+"`, tree `fedcba98") ||
				!strings.Contains(string(data), "(`.github/workflows/e2e.yaml`) | [success]") {
				t.Errorf("summary = %q, %v", data, readErr)
			}
		})
	}
}

func TestVerifyTestedArguments(t *testing.T) {
	t.Parallel()
	never := func(context.Context) ([]workflowRun, int, error) { return nil, 0, errors.New("not called") }
	tests := []struct {
		name    string
		in      verifyInput
		wantErr string
	}{
		{name: "short sha", in: verifyInput{repository: "example/repo", sha: "abc"}, wantErr: "full commit sha"},
		{name: "bad repository", in: verifyInput{repository: "example", sha: testSHA}, wantErr: "owner/name"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			err := verifyTested(context.Background(), tt.in, gitAt(testSHA), never, &bytes.Buffer{})
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("verifyTested() = %v, want %q", err, tt.wantErr)
			}
		})
	}
}
