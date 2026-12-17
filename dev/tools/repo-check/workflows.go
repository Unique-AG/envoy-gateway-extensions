package main

import (
	"encoding/json"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"sigs.k8s.io/yaml"
)

const (
	actionsDir         = ".github/actions/"
	gatekeeperWorkflow = workflowsDir + "gatekeeper.yaml"
	e2eWorkflow        = workflowsDir + "sandbox-e2e.yaml"
	gatekeeperAction   = "upsidr/merge-gatekeeper@"
	checkoutAction     = "actions/checkout@"
)

type workflow struct {
	On any `json:"on"`
	// YAML 1.1 reads an unquoted on: key as the boolean true.
	OnBool      any                    `json:"true"`
	Permissions any                    `json:"permissions"`
	Jobs        map[string]workflowJob `json:"jobs"`
}

type workflowJob struct {
	Name     string `json:"name"`
	Uses     string `json:"uses"`
	Timeout  any    `json:"timeout-minutes"`
	Strategy struct {
		Matrix any `json:"matrix"`
	} `json:"strategy"`
	Steps []workflowStep `json:"steps"`
}

type workflowStep struct {
	Uses string         `json:"uses"`
	With map[string]any `json:"with"`
}

// checkWorkflowShape is R9: the workflow requirements of CONTRIBUTING.md that actionlint does not check. Every job has
// a timeout-minutes, every checkout (composite actions too) sets persist-credentials: false, the top-level permissions
// are at most contents: read, no workflow runs on pull_request_target, one that runs on pull_request also runs on
// merge_group, and the ignored list of the gatekeeper equals the job names of the end-to-end workflow.
func checkWorkflowShape(r *repo) ([]finding, error) {
	var found []finding
	parsed := map[string]workflow{}
	data := map[string][]byte{}
	for _, file := range r.files {
		switch {
		case path.Dir(file)+"/" == workflowsDir:
			d, err := r.read(file)
			if err != nil {
				return nil, err
			}
			var wf workflow
			if err := yaml.Unmarshal(d, &wf); err != nil {
				continue // R10 reports the invalid YAML
			}
			parsed[file], data[file] = wf, d
			found = append(found, workflowShape(file, d, wf)...)
		case strings.HasPrefix(file, actionsDir) && (path.Base(file) == "action.yaml" || path.Base(file) == "action.yml"):
			f, err := actionCheckouts(r, file)
			if err != nil {
				return nil, err
			}
			found = append(found, f...)
		}
	}
	gk, okGK := parsed[gatekeeperWorkflow]
	e2e, okE2E := parsed[e2eWorkflow]
	if okGK && okE2E {
		found = append(found, gatekeeperIgnored(data[gatekeeperWorkflow], gk, e2e)...)
	}
	return found, nil
}

func workflowShape(file string, data []byte, wf workflow) []finding {
	var found []finding
	events := triggers(wf.On)
	if wf.On == nil {
		events = triggers(wf.OnBool)
	}
	onLine := lineMatch(data, `(?m)^["']?on["']?:`)
	if events["pull_request_target"] {
		found = append(found, finding{
			file, lineMatch(data, `(?m)^\s+pull_request_target:`), "R9",
			"runs on pull_request_target, which hands pull request code a privileged token: use pull_request",
		})
	}
	if events["pull_request"] && !events["merge_group"] {
		found = append(found, finding{
			file, onLine, "R9",
			"runs on pull_request but not on merge_group, so the merge queue never runs it",
		})
	}
	if msg := permissionsProblem(wf.Permissions); msg != "" {
		found = append(found, finding{file, lineMatch(data, `(?m)^permissions:`), "R9", msg})
	}
	for _, id := range sortedKeys(wf.Jobs) {
		job := wf.Jobs[id]
		jobAt := jobOffset(data, id)
		// A job that calls a reusable workflow cannot set timeout-minutes; the called workflow's jobs carry it.
		if job.Uses == "" && job.Timeout == nil {
			found = append(found, finding{
				file, offsetLine(data, jobAt), "R9",
				fmt.Sprintf("job %s has no timeout-minutes (the default is 360 minutes)", id),
			})
		}
		found = append(found, checkoutFindings(file, data, jobAt, "job "+id, job.Steps)...)
	}
	return found
}

// triggers returns the event names of an on: value, which is a string, a list or a map.
func triggers(on any) map[string]bool {
	events := map[string]bool{}
	switch v := on.(type) {
	case string:
		events[v] = true
	case []any:
		for _, e := range v {
			if s, ok := e.(string); ok {
				events[s] = true
			}
		}
	case map[string]any:
		for e := range v {
			events[e] = true
		}
	}
	return events
}

// permissionsProblem returns why the top-level permissions grant more than contents: read, or "".
func permissionsProblem(p any) string {
	switch v := p.(type) {
	case nil:
		return "no top-level permissions, so the token gets the repository default: set contents: read or less"
	case map[string]any:
		var wider []string
		for _, scope := range sortedKeys(v) {
			level, _ := v[scope].(string)
			if level == "none" || (scope == "contents" && level == "read") {
				continue
			}
			wider = append(wider, scope+": "+level)
		}
		if len(wider) > 0 {
			return "top-level permissions grant " + strings.Join(wider, ", ") +
				": keep them at contents: read or less and grant more to the job that needs it"
		}
		return ""
	default:
		return fmt.Sprintf("top-level permissions %v: use a map with contents: read or less", v)
	}
}

// checkoutFindings reports every checkout step that keeps the token in the git config. from is the offset where the
// steps start, so the n-th checkout step is the n-th checkout after it.
func checkoutFindings(file string, data []byte, from int, owner string, steps []workflowStep) []finding {
	var found []finding
	n := 0
	for _, step := range steps {
		if !strings.HasPrefix(step.Uses, checkoutAction) {
			continue
		}
		at := nthMatch(data, from, `uses:\s*["']?`+regexp.QuoteMeta(checkoutAction), n)
		n++
		if v, ok := step.With["persist-credentials"]; ok && (v == false || v == "false") {
			continue
		}
		found = append(found, finding{
			file, offsetLine(data, at), "R9",
			"checkout in " + owner + " does not set persist-credentials: false",
		})
	}
	return found
}

func actionCheckouts(r *repo, file string) ([]finding, error) {
	data, err := r.read(file)
	if err != nil {
		return nil, err
	}
	var action struct {
		Runs struct {
			Steps []workflowStep `json:"steps"`
		} `json:"runs"`
	}
	if err := yaml.Unmarshal(data, &action); err != nil {
		return []finding{{file, 0, "R9", fmt.Sprintf("invalid YAML: %v", err)}}, nil
	}
	return checkoutFindings(file, data, 0, "action "+path.Base(path.Dir(file)), action.Runs.Steps), nil
}

// gatekeeperIgnored compares the ignored input of merge-gatekeeper with the job names of the end-to-end workflow, which
// reports its own required check and whose cancelled scenarios the gatekeeper would count as failed.
func gatekeeperIgnored(data []byte, gk, e2e workflow) []finding {
	var ignored []string
	have := false
	for _, id := range sortedKeys(gk.Jobs) {
		for _, step := range gk.Jobs[id].Steps {
			if strings.HasPrefix(step.Uses, gatekeeperAction) {
				have = true
				list, _ := step.With["ignored"].(string)
				for _, name := range strings.Split(list, ",") {
					if name = strings.TrimSpace(name); name != "" {
						ignored = append(ignored, name)
					}
				}
			}
		}
	}
	if !have {
		return []finding{{gatekeeperWorkflow, 0, "R9", "no " + strings.TrimSuffix(gatekeeperAction, "@") + " step"}}
	}
	line := lineMatch(data, `(?m)^\s+ignored:`)
	var found []finding
	var names []string
	for _, id := range sortedKeys(e2e.Jobs) {
		expanded, err := jobNames(id, e2e.Jobs[id])
		if err != nil {
			found = append(found, finding{e2eWorkflow, 0, "R9", err.Error()})
			continue
		}
		names = append(names, expanded...)
	}
	for _, name := range names {
		if !slices.Contains(ignored, name) {
			found = append(found, finding{
				gatekeeperWorkflow, line, "R9",
				fmt.Sprintf("ignored lacks %q, a job name of %s", name, path.Base(e2eWorkflow)),
			})
		}
	}
	for _, name := range ignored {
		if !slices.Contains(names, name) {
			found = append(found, finding{
				gatekeeperWorkflow, line, "R9",
				fmt.Sprintf("ignored names %q, which is no job name of %s", name, path.Base(e2eWorkflow)),
			})
		}
	}
	return found
}

var (
	expression    = regexp.MustCompile(`\$\{\{\s*(.*?)\s*\}\}`)
	matrixKey     = regexp.MustCompile(`^matrix\.([A-Za-z0-9_-]+)$`)
	quotedLiteral = regexp.MustCompile(`'([^']*)'`)
)

// jobNames returns the check names of a job: its name (the job id without one), once per matrix combination when the
// name uses matrix values. A name that needs anything else to resolve is an error, because R9 cannot compare it.
func jobNames(id string, job workflowJob) ([]string, error) {
	name := job.Name
	if name == "" {
		name = id
	}
	if !expression.MatchString(name) {
		return []string{name}, nil
	}
	combos := matrixCombos(job.Strategy.Matrix)
	if len(combos) == 0 {
		return nil, fmt.Errorf("job %s: the name %q uses expressions but no matrix values are written in the workflow", id, name)
	}
	var names []string
	for _, combo := range combos {
		var missing string
		expanded := expression.ReplaceAllStringFunc(name, func(e string) string {
			m := matrixKey.FindStringSubmatch(expression.FindStringSubmatch(e)[1])
			if m == nil {
				missing = e
				return e
			}
			v, ok := combo[m[1]]
			if !ok {
				missing = e
			}
			return v
		})
		if missing != "" {
			return nil, fmt.Errorf("job %s: %s in the name %q does not resolve to a matrix value", id, missing, name)
		}
		if !slices.Contains(names, expanded) {
			names = append(names, expanded)
		}
	}
	return names, nil
}

// matrixCombos returns the combinations of a matrix: a YAML map, or an expression whose quoted literals are JSON
// matrices (fromJSON(cond && '{...}' || '{...}')), in which case every literal counts.
func matrixCombos(matrix any) []map[string]string {
	switch v := matrix.(type) {
	case map[string]any:
		return staticCombos(v)
	case string:
		var combos []map[string]string
		for _, m := range quotedLiteral.FindAllStringSubmatch(v, -1) {
			var literal map[string]any
			if json.Unmarshal([]byte(m[1]), &literal) != nil {
				continue
			}
			combos = append(combos, staticCombos(literal)...)
		}
		return combos
	}
	return nil
}

// staticCombos expands a matrix map as GitHub does: the product of the list keys without the exclude entries, then
// each include entry extends the combinations whose values it does not overwrite, or is a combination of its own.
func staticCombos(matrix map[string]any) []map[string]string {
	combos := []map[string]string{{}}
	var base []string
	for _, key := range sortedKeys(matrix) {
		values, ok := matrix[key].([]any)
		if !ok || key == "include" || key == "exclude" {
			continue
		}
		base = append(base, key)
		var next []map[string]string
		for _, c := range combos {
			for _, v := range values {
				n := map[string]string{key: scalar(v)}
				for k, cv := range c {
					n[k] = cv
				}
				next = append(next, n)
			}
		}
		combos = next
	}
	if len(base) == 0 {
		combos = nil
	}
	if exclude, ok := matrix["exclude"].([]any); ok {
		combos = slices.DeleteFunc(combos, func(c map[string]string) bool {
			return slices.ContainsFunc(exclude, func(e any) bool { return matches(c, entry(e), nil) })
		})
	}
	include, _ := matrix["include"].([]any)
	for _, e := range include {
		extra := entry(e)
		extended := false
		for _, c := range combos {
			if matches(c, extra, base) {
				for k, v := range extra {
					c[k] = v
				}
				extended = true
			}
		}
		if !extended {
			combos = append(combos, extra)
		}
	}
	return combos
}

// matches tells whether combo agrees with every value of e; with keys set, only on those keys.
func matches(combo, e map[string]string, keys []string) bool {
	for k, v := range e {
		if keys != nil && !slices.Contains(keys, k) {
			continue
		}
		if combo[k] != v {
			return false
		}
	}
	return true
}

func entry(e any) map[string]string {
	out := map[string]string{}
	if m, ok := e.(map[string]any); ok {
		for k, v := range m {
			out[k] = scalar(v)
		}
	}
	return out
}

// scalar renders a matrix value as GitHub does in an expression: 2, not 2.0.
func scalar(v any) string {
	switch s := v.(type) {
	case string:
		return s
	case float64:
		return strconv.FormatFloat(s, 'f', -1, 64)
	default:
		return fmt.Sprint(s)
	}
}

// jobOffset returns the offset of a job's key under jobs:, or 0.
func jobOffset(data []byte, id string) int {
	jobs := regexp.MustCompile(`(?m)^jobs:`).FindIndex(data)
	if jobs == nil {
		return 0
	}
	re := regexp.MustCompile(`(?m)^\s+["']?` + regexp.QuoteMeta(id) + `["']?:`)
	if loc := re.FindIndex(data[jobs[1]:]); loc != nil {
		return jobs[1] + loc[0]
	}
	return 0
}

// nthMatch returns the offset of the n-th (0-based) match of pattern at or after from, or -1.
func nthMatch(data []byte, from int, pattern string, n int) int {
	locs := regexp.MustCompile(pattern).FindAllIndex(data[from:], n+1)
	if len(locs) <= n {
		return -1
	}
	return from + locs[n][0]
}

// offsetLine returns the line of an offset; 0 (the whole file) for an offset not found.
func offsetLine(data []byte, offset int) int {
	if offset <= 0 {
		return 0
	}
	return lineOf(data, offset)
}

func lineMatch(data []byte, pattern string) int {
	if loc := regexp.MustCompile(pattern).FindIndex(data); loc != nil {
		return lineOf(data, loc[0])
	}
	return 0
}

// platformLiteral is an image platform written as a value; make image/meta is the only place that names them.
var platformLiteral = regexp.MustCompile(`\blinux/(?:amd64|arm64|arm)\b`)

// checkPlatformLiteral is R14: no workflow or action repeats an image platform, so a platform added to IMAGE_PLATFORMS
// in make/static.mk is built, scanned and published without a second edit. Comment lines are left out.
func checkPlatformLiteral(r *repo) ([]finding, error) {
	var found []finding
	for _, name := range r.files {
		if !strings.HasPrefix(name, workflowsDir) && !strings.HasPrefix(name, actionsDir) {
			continue
		}
		data, err := r.read(name)
		if err != nil {
			return nil, err
		}
		for i, line := range strings.Split(string(data), "\n") {
			if strings.HasPrefix(strings.TrimSpace(line), "#") || !platformLiteral.MatchString(line) {
				continue
			}
			found = append(found, finding{name, i + 1, "R14", "an image platform is written here: take the platforms from make image/meta"})
		}
	}
	return found, nil
}
