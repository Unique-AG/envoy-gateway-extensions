package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const goToolsWorkflow = "name: \"Go · tools\"\non:\n  pull_request:\n  merge_group:\npermissions:\n  contents: read\n" +
	"jobs:\n  go:\n    timeout-minutes: 10\n    steps:\n" +
	"      - uses: actions/checkout@0000000000000000000000000000000000000000\n        with:\n          persist-credentials: false\n" +
	"      - uses: ./.github/actions/go-module\n        with:\n          module: dev/tools\n"

// e2eWorkflowYAML has a plain job and a matrix job whose name and scenarios come from JSON literals, as
// sandbox-e2e.yaml.
const e2eWorkflowYAML = "name: \"Sandbox · E2E\"\n" +
	"on:\n" +
	"  pull_request:\n" +
	"  merge_group:\n" +
	"permissions:\n" +
	"  contents: read\n" +
	"jobs:\n" +
	"  plan:\n" +
	"    name: Sandbox e2e plan\n" +
	"    timeout-minutes: 5\n" +
	"    steps:\n" +
	"      - run: make plan\n" +
	"  e2e:\n" +
	"    name: Sandbox e2e · ${{ matrix.mode }} · workers ${{ matrix.workers }}\n" +
	"    timeout-minutes: ${{ needs.plan.outputs.tests == 'full' && 60 || 30 }}\n" +
	"    strategy:\n" +
	"      matrix: >-\n" +
	"        ${{ fromJSON(needs.plan.outputs.setups == 'all'\n" +
	"        && '{\"include\":[{\"mode\":\"a\",\"workers\":1},{\"mode\":\"b\",\"workers\":2}]}'\n" +
	"        || '{\"include\":[{\"mode\":\"a\",\"workers\":2}]}') }}\n" +
	"    steps:\n" +
	"      - run: make e2e\n"

// gatekeeperYAML ignores exactly the job names of e2eWorkflowYAML.
const gatekeeperYAML = "name: \"Gatekeeper\"\n" +
	"on:\n" +
	"  pull_request:\n" +
	"  merge_group:\n" +
	"permissions: {}\n" +
	"jobs:\n" +
	"  gatekeeper:\n" +
	"    timeout-minutes: 30\n" +
	"    permissions:\n" +
	"      checks: read\n" +
	"    steps:\n" +
	"      - uses: upsidr/merge-gatekeeper@0000000000000000000000000000000000000000\n" +
	"        with:\n" +
	"          ignored: \"Sandbox e2e plan,\\\n" +
	"            Sandbox e2e · a · workers 1,Sandbox e2e · b · workers 2,Sandbox e2e · a · workers 2\"\n"

// validRepo is a small repository that passes every rule; each test case changes it in one place.
func validRepo() map[string]string {
	return map[string]string{
		"Makefile": strings.Join([]string{
			".PHONY: help check",
			"include make/go.mk make/policy.mk",
			"check: go/lint/dev/tools ## Every check",
			"",
		}, "\n"),
		"make/go.mk": strings.Join([]string{
			"go/lint/%:",
			"\tcd $* && go vet ./...",
			"",
		}, "\n"),
		"make/policy.mk": strings.Join([]string{
			".PHONY: policy/repo policy/pins",
			"# renovate: datasource=docker depName=renovate/renovate",
			"RENOVATE_IMAGE := renovate/renovate:45.15.1",
			"policy/repo:",
			"\tgo run ./repo-check .",
			"policy/pins:",
			"\tgo run ./repo-check -write .",
			"",
		}, "\n"),
		"CLAUDE.md": strings.Join([]string{
			"# Example",
			"",
			"Done means `make check` passes; `make go/lint/dev/tools GO_MODULES=dev/tools` lints one module.",
			"Rules are in `.claude/rules/` and the docs start at [docs/README.md](docs/README.md#index).",
			"",
			"```sh",
			"make -s policy/pins   # regenerate the pins page",
			"```",
			"",
		}, "\n"),
		".claude/rules/go.md":   "---\npaths:\n  - \"dev/tools/**/*.{go,mod}\"\n---\n\n# Go\n\nRun `make check`.\n",
		".claude/settings.json": `{"$schema": "https://json.schemastore.org/claude-code-settings.json", "permissions": {"deny": ["Bash(git push --force *)"]}}`,
		"dev/tools/main.go":     "package main\n",
		"dev/sandbox/config/settings.env": strings.Join([]string{
			"# renovate: datasource=docker depName=kindest/node",
			"KIND_NODE_IMAGE=kindest/node:v1.37.0",
			"",
		}, "\n"),
		"docs/README.md":           "# Index\n\nSee the [record](decisions/0001-record-decisions.md) and [pins](reference/pins.md).\n",
		"docs/decisions/README.md": "# Decisions\n",
		"docs/decisions/0001-record-decisions.md": strings.Join([]string{
			"# 0001 Record decisions", "", "## Status", "", "Accepted", "", "## Context", "", "## Decision", "",
			"## Consequences", "",
		}, "\n"),
		"dev/tools/go.mod":                   "module example.test/tools\n",
		".github/workflows/go-tools.yaml":    goToolsWorkflow,
		".github/workflows/sandbox-e2e.yaml": e2eWorkflowYAML,
		".github/workflows/gatekeeper.yaml":  gatekeeperYAML,
		".github/actions/setup/action.yaml": "runs:\n  using: composite\n  steps:\n" +
			"    - uses: actions/checkout@0000000000000000000000000000000000000000\n      with:\n        persist-credentials: \"false\"\n",
		"dev/tools/run":     "#!/usr/bin/env python3\n",
		"docs/img/flow.svg": validSVG,
	}
}

// validSVG passes R16: a viewBox, a title and a desc, and references inside the file only.
const validSVG = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 10 10"><title>Flow</title><desc>A box.</desc>` +
	`<style>rect { fill: #fff; }</style><defs><marker id="a"/></defs><rect width="10" height="10" marker-end="url(#a)"/></svg>` + "\n"

// chartSettings pins one chart of each source kind, every Renovate comment naming the source of its key.
const chartSettings = "# renovate: datasource=docker depName=kindest/node\nKIND_NODE_IMAGE=kindest/node:v1.37.0\n" +
	"# renovate: datasource=helm depName=cilium registryUrl=https://helm.example.test\nCILIUM_CHART_VERSION=1.0.0\n" +
	"CILIUM_CHART_REPO=https://helm.example.test\n" +
	"# renovate: datasource=docker depName=quay.example.test/charts/cert-manager\nCERT_MANAGER_CHART_VERSION=v1.0.0\n" +
	"CERT_MANAGER_CHART_REPO=oci://quay.example.test/charts/cert-manager\n" +
	"CHART_REGISTRY=oci://ghcr.example.test/charts\n" +
	"# renovate: datasource=docker depName=ghcr.example.test/charts/web-app\nWEB_APP_CHART_VERSION=1.0.0\n"

// fixture writes the files into a temporary directory and returns the repository with the pins page generated.
func fixture(t *testing.T, files map[string]string) *repo {
	t.Helper()
	dir := t.TempDir()
	for name, content := range files {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = root.Close() })
	names := make([]string, 0, len(files))
	for name := range files {
		names = append(names, name)
	}
	r, err := newRepo(root, names)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// withPins adds the generated pins page, as make policy/pins does.
func withPins(t *testing.T, files map[string]string) map[string]string {
	t.Helper()
	pins, found, err := readPins(fixture(t, files))
	if err != nil || len(found) > 0 {
		t.Fatalf("readPins: %v %v", err, found)
	}
	files[pinsDoc] = string(renderPins(pins))
	return files
}

func TestValidRepoPasses(t *testing.T) {
	t.Parallel()
	found, err := runChecks(fixture(t, withPins(t, validRepo())))
	if err != nil {
		t.Fatal(err)
	}
	if len(found) > 0 {
		t.Fatalf("findings on the valid repository: %v", found)
	}
}

func TestChangelogIsNotChecked(t *testing.T) {
	t.Parallel()
	files := validRepo()
	files[changelog] = "# Changelog\n\n## 0.1.0\n\n* **charts:** move `dev/tools/gone.go`, see [x](nothing.md) and `make nope`\n"
	found, err := runChecks(fixture(t, withPins(t, files)))
	if err != nil {
		t.Fatal(err)
	}
	if len(found) > 0 {
		t.Fatalf("findings on the changelog: %v", found)
	}
}

func TestChartSourcesPass(t *testing.T) {
	t.Parallel()
	files := validRepo()
	files["dev/sandbox/config/settings.env"] = chartSettings
	found, err := runChecks(fixture(t, withPins(t, files)))
	if err != nil {
		t.Fatal(err)
	}
	if len(found) > 0 {
		t.Fatalf("findings on matching chart sources: %v", found)
	}
}

func TestEveryRuleFails(t *testing.T) {
	t.Parallel()
	const deleted = "\x00"
	tests := []struct {
		name   string
		change map[string]string
		file   string
		rule   string
		msg    string
	}{
		{
			"unknown make target",
			map[string]string{".claude/rules/go.md": "---\npaths: [\"dev/tools/*.go\"]\n---\n\nRun `make nonexistent`.\n"},
			".claude/rules/go.md", "R1", "make nonexistent: no such Makefile target",
		},
		{
			"target without its domain prefix",
			map[string]string{".claude/rules/go.md": "---\npaths: [\"dev/tools/*.go\"]\n---\n\nRun `make lint/dev/tools`.\n"},
			".claude/rules/go.md", "R1", "make lint/dev/tools: no such Makefile target",
		},
		{
			"unknown make target in a code block",
			map[string]string{"docs/README.md": "# Index\n\n```sh\nmake check nope\n```\n\n[pins](reference/pins.md) [record](decisions/0001-record-decisions.md)\n"},
			"docs/README.md", "R1", "make nope",
		},
		{
			"broken link",
			map[string]string{"docs/README.md": "# Index\n\n[x](nothing.md) [pins](reference/pins.md)\n"},
			"docs/README.md", "R1", "link nothing.md: no such file",
		},
		{
			"broken anchor",
			map[string]string{"CLAUDE.md": "# Example\n\n[docs](docs/README.md#missing)\n"},
			"CLAUDE.md", "R1", "no heading with anchor #missing",
		},
		{
			"link outside the repository",
			map[string]string{"CLAUDE.md": "# Example\n\n[up](../x.md)\n"},
			"CLAUDE.md", "R1", "leaves the repository",
		},
		{
			"missing path in inline code",
			map[string]string{"CLAUDE.md": "# Example\n\nSee `dev/tools/gone.go`.\n"},
			"CLAUDE.md", "R1", "`dev/tools/gone.go`: no such file",
		},
		{
			"CLAUDE.md over 120 lines",
			map[string]string{"CLAUDE.md": "# Example\n" + strings.Repeat("line\n", 120)},
			"CLAUDE.md", "R2", "121 lines, the budget is 120",
		},
		{
			"CLAUDE.md over 8 KiB",
			map[string]string{"CLAUDE.md": "# Example\n" + strings.Repeat("x", 9000) + "\n"},
			"CLAUDE.md", "R2", "bytes, the budget is 8192",
		},
		{
			"rule over 60 lines",
			map[string]string{".claude/rules/go.md": "---\npaths: [\"dev/tools/*.go\"]\n---\n" + strings.Repeat("line\n", 58)},
			".claude/rules/go.md", "R2", "61 lines, the budget is 60",
		},
		{
			"import in CLAUDE.md",
			map[string]string{"CLAUDE.md": "# Example\n\n@docs/README.md\n"},
			"CLAUDE.md", "R3", "@docs/README.md imports a file",
		},
		{"no root CLAUDE.md", map[string]string{"CLAUDE.md": deleted}, "CLAUDE.md", "R3", "missing"},
		{"nested CLAUDE.md", map[string]string{"dev/sandbox/CLAUDE.md": "# Sandbox\n"}, "dev/sandbox/CLAUDE.md", "R3", "nested"},
		{"personal CLAUDE.local.md", map[string]string{"CLAUDE.local.md": "# Mine\n"}, "CLAUDE.local.md", "R3", "personal"},
		{"AGENTS.md", map[string]string{"AGENTS.md": ""}, "AGENTS.md", "R3", "another coding agent"},
		{"cursor rules", map[string]string{".cursor/rules/x.mdc": "x\n"}, ".cursor/rules/x.mdc", "R3", "another coding agent"},
		{"skill", map[string]string{".claude/skills/x/SKILL.md": "# x\n"}, ".claude/skills/x/SKILL.md", "R4", "only .claude/rules"},
		{
			"hooks in settings",
			map[string]string{".claude/settings.json": `{"permissions": {"deny": ["Bash(x *)"]}, "hooks": {}}`},
			".claude/settings.json", "R4", `key "hooks"`,
		},
		{
			"allow list in settings",
			map[string]string{".claude/settings.json": `{"permissions": {"deny": ["Bash(x *)"], "allow": ["Bash(y)"]}}`},
			".claude/settings.json", "R4", "permissions.allow",
		},
		{
			"settings without deny",
			map[string]string{".claude/settings.json": `{"permissions": {}}`},
			".claude/settings.json", "R4", "non-empty list",
		},
		{"settings not JSON", map[string]string{".claude/settings.json": `{`}, ".claude/settings.json", "R4", "invalid JSON"},
		{"rule without front matter", map[string]string{".claude/rules/go.md": "# Go\n"}, ".claude/rules/go.md", "R5", "no front matter"},
		{
			"rule with broken YAML",
			map[string]string{".claude/rules/go.md": "---\npaths: [\n---\n# Go\n"},
			".claude/rules/go.md", "R5", "invalid YAML",
		},
		{
			"rule with description",
			map[string]string{".claude/rules/go.md": "---\ndescription: Go\npaths: [\"dev/tools/*.go\"]\n---\n"},
			".claude/rules/go.md", "R5", `key "description"`,
		},
		{
			"rule with empty paths",
			map[string]string{".claude/rules/go.md": "---\npaths: []\n---\n"},
			".claude/rules/go.md", "R5", "non-empty list",
		},
		{
			"rule glob without a match",
			map[string]string{".claude/rules/go.md": "---\npaths: [\"nowhere/**\"]\n---\n"},
			".claude/rules/go.md", "R5", `"nowhere/**" matches no file`,
		},
		{"shell script", map[string]string{"dev/tools/x.sh": "echo\n"}, "dev/tools/x.sh", "R6", "shell script"},
		{"bash shebang", map[string]string{"dev/tools/x": "#!/bin/bash\necho\n"}, "dev/tools/x", "R6", "shell shebang"},
		{"env shebang", map[string]string{"dev/tools/y": "#!/usr/bin/env -S bash -e\n"}, "dev/tools/y", "R6", "shell shebang"},
		{
			"stale pins page",
			map[string]string{"dev/sandbox/config/settings.env": "# renovate: datasource=docker depName=kindest/node\nKIND_IMAGE=x\n"},
			pinsDoc, "R7", "stale: run make policy/pins",
		},
		{"missing pins page", map[string]string{pinsDoc: deleted, "docs/README.md": "# Index\n"}, pinsDoc, "R7", "missing"},
		{
			"renovate comment without a pin",
			map[string]string{"make/go.mk": "# renovate: datasource=docker depName=x\n\ngo/lint/%:\n"},
			"make/go.mk", "R7", "without a KEY=value line",
		},
		{
			"decision number gap",
			map[string]string{"docs/decisions/0003-later.md": "## Status\n## Context\n## Decision\n## Consequences\n"},
			"docs/decisions/0003-later.md", "R8", "the next free number is 0002",
		},
		{
			"decision without consequences",
			map[string]string{"docs/decisions/0001-record-decisions.md": "## Status\n## Context\n## Decision\n"},
			"docs/decisions/0001-record-decisions.md", "R8", "no Consequences section",
		},
		{"decision file name", map[string]string{"docs/decisions/template.md": "# Template\n"}, "docs/decisions/template.md", "R8", "NNNN-title.md"},
		{
			"duplicate decision number",
			map[string]string{"docs/decisions/0001-again.md": "## Status\n## Context\n## Decision\n## Consequences\n"},
			"docs/decisions/0001-record-decisions.md", "R8", "is taken by",
		},
		{
			"workflow file name",
			map[string]string{".github/workflows/go.yaml": "name: \"Go · tools\"\non: push\njobs: {}\n"},
			".github/workflows/go.yaml", "R10", "asks for the file name go-tools.yaml",
		},
		{
			"workflow without name",
			map[string]string{".github/workflows/x.yaml": "on: push\njobs: {}\n"},
			".github/workflows/x.yaml", "R10", "no name:",
		},
		{"workflow not YAML", map[string]string{".github/workflows/x.yaml": "name: [\n"}, ".github/workflows/x.yaml", "R10", "invalid YAML"},
		{
			"job without timeout-minutes",
			map[string]string{".github/workflows/go-tools.yaml": strings.Replace(goToolsWorkflow, "    timeout-minutes: 10\n", "", 1)},
			".github/workflows/go-tools.yaml", "R9", "job go has no timeout-minutes",
		},
		{
			"checkout keeps the credentials",
			map[string]string{".github/workflows/go-tools.yaml": strings.Replace(goToolsWorkflow, "persist-credentials: false", "fetch-depth: 0", 1)},
			".github/workflows/go-tools.yaml", "R9", "checkout in job go does not set persist-credentials: false",
		},
		{
			"checkout in a composite action keeps the credentials",
			map[string]string{".github/actions/setup/action.yaml": "runs:\n  steps:\n    - uses: actions/checkout@v7\n"},
			".github/actions/setup/action.yaml", "R9", "checkout in action setup does not set persist-credentials: false",
		},
		{
			"no top-level permissions",
			map[string]string{".github/workflows/go-tools.yaml": strings.Replace(goToolsWorkflow, "permissions:\n  contents: read\n", "", 1)},
			".github/workflows/go-tools.yaml", "R9", "no top-level permissions",
		},
		{
			"top-level write permission",
			map[string]string{".github/workflows/go-tools.yaml": strings.Replace(goToolsWorkflow, "contents: read", "contents: write", 1)},
			".github/workflows/go-tools.yaml", "R9", "top-level permissions grant contents: write",
		},
		{
			"top-level read-all",
			map[string]string{".github/workflows/go-tools.yaml": strings.Replace(goToolsWorkflow, "permissions:\n  contents: read\n", "permissions: read-all\n", 1)},
			".github/workflows/go-tools.yaml", "R9", "top-level permissions read-all",
		},
		{
			"pull_request_target",
			map[string]string{".github/workflows/go-tools.yaml": strings.Replace(goToolsWorkflow, "  pull_request:\n", "  pull_request_target:\n", 1)},
			".github/workflows/go-tools.yaml", "R9", "runs on pull_request_target",
		},
		{
			"pull_request without merge_group",
			map[string]string{".github/workflows/go-tools.yaml": strings.Replace(goToolsWorkflow, "  merge_group:\n", "", 1)},
			".github/workflows/go-tools.yaml", "R9", "not on merge_group",
		},
		{
			"pull_request as a list without merge_group",
			map[string]string{".github/workflows/go-tools.yaml": strings.Replace(goToolsWorkflow, "on:\n  pull_request:\n  merge_group:\n", "on: [pull_request, push]\n", 1)},
			".github/workflows/go-tools.yaml", "R9", "not on merge_group",
		},
		{
			"e2e scenario missing from the ignored list",
			map[string]string{".github/workflows/gatekeeper.yaml": strings.Replace(gatekeeperYAML, ",Sandbox e2e · a · workers 2", "", 1)},
			".github/workflows/gatekeeper.yaml", "R9", `ignored lacks "Sandbox e2e · a · workers 2"`,
		},
		{
			"renamed e2e job",
			map[string]string{".github/workflows/sandbox-e2e.yaml": strings.Replace(e2eWorkflowYAML, "Sandbox e2e plan", "Sandbox e2e decide", 1)},
			".github/workflows/gatekeeper.yaml", "R9", `ignored names "Sandbox e2e plan", which is no job name`,
		},
		{
			"e2e job name that does not resolve",
			map[string]string{".github/workflows/sandbox-e2e.yaml": strings.Replace(e2eWorkflowYAML, "${{ matrix.mode }}", "${{ github.ref }}", 1)},
			".github/workflows/sandbox-e2e.yaml", "R9", "does not resolve to a matrix value",
		},
		{
			"gatekeeper without its action",
			map[string]string{".github/workflows/gatekeeper.yaml": strings.Replace(gatekeeperYAML, "upsidr/merge-gatekeeper", "example/other", 1)},
			".github/workflows/gatekeeper.yaml", "R9", "no upsidr/merge-gatekeeper step",
		},
		{
			"module without a workflow",
			map[string]string{"test/mock-services/go.mod": "module example.test/mock-services\n"},
			"test/mock-services/go.mod", "R11", "no workflow runs ./.github/actions/go-module with module: test/mock-services",
		},
		{
			"workflow of a module removed",
			map[string]string{".github/workflows/go-tools.yaml": deleted},
			"dev/tools/go.mod", "R11", "no workflow runs",
		},
		{
			"module in two workflows",
			map[string]string{".github/workflows/mock-services.yaml": strings.Replace(goToolsWorkflow, "Go · tools", "Mock services", 1)},
			"dev/tools/go.mod", "R11", "more than one workflow: .github/workflows/go-tools.yaml, .github/workflows/mock-services.yaml",
		},
		{
			"Gateway reference outside the settings",
			map[string]string{"dev/sandbox/workloads/values-x.yaml": "gateway:\n  name: sandbox-gateway\n  ref: system/sandbox-gateway\n"},
			"dev/sandbox/workloads/values-x.yaml", "R12", "belongs to GATEWAY_REF",
		},
		{
			"helm chart without a repository key",
			map[string]string{"dev/sandbox/config/settings.env": strings.Replace(chartSettings, "CILIUM_CHART_REPO=https://helm.example.test\n", "", 1)},
			"dev/sandbox/config/settings.env", "R13", "CILIUM_CHART_VERSION: no CILIUM_CHART_REPO below it",
		},
		{
			"helm repository that differs from the Renovate comment",
			map[string]string{"dev/sandbox/config/settings.env": strings.Replace(chartSettings, "CILIUM_CHART_REPO=https://helm.example.test", "CILIUM_CHART_REPO=https://other.example.test", 1)},
			"dev/sandbox/config/settings.env", "R13", `registryUrl "https://helm.example.test" is not the value of CILIUM_CHART_REPO`,
		},
		{
			"OCI chart whose depName differs from its repository key",
			map[string]string{"dev/sandbox/config/settings.env": strings.Replace(chartSettings, "CERT_MANAGER_CHART_REPO=oci://quay.example.test/charts/cert-manager", "CERT_MANAGER_CHART_REPO=oci://quay.example.test/other/cert-manager", 1)},
			"dev/sandbox/config/settings.env", "R13", `depName "quay.example.test/charts/cert-manager" is not the value of CERT_MANAGER_CHART_REPO`,
		},
		{
			"application chart outside CHART_REGISTRY",
			map[string]string{"dev/sandbox/config/settings.env": strings.Replace(chartSettings, "CHART_REGISTRY=oci://ghcr.example.test/charts", "CHART_REGISTRY=oci://ghcr.example.test/moved", 1)},
			"dev/sandbox/config/settings.env", "R13", `WEB_APP_CHART_VERSION: depName "ghcr.example.test/charts/web-app" does not start with CHART_REGISTRY`,
		},
		{
			"application chart without CHART_REGISTRY",
			map[string]string{"dev/sandbox/config/settings.env": strings.Replace(chartSettings, "CHART_REGISTRY=oci://ghcr.example.test/charts\n", "", 1)},
			"dev/sandbox/config/settings.env", "R13", "WEB_APP_CHART_VERSION: an oci:// source needs WEB_APP_CHART_REPO or CHART_REGISTRY",
		},
		{
			"image platform written in a workflow",
			map[string]string{".github/workflows/go-tools.yaml": goToolsWorkflow + "env:\n  PLATFORMS: linux/amd64,linux/arm64\n"},
			".github/workflows/go-tools.yaml", "R14", "take the platforms from make image/meta",
		},
		{
			"company domain in a document",
			map[string]string{"docs/README.md": "# Index\n\nSee [pins](reference/pins.md) and [record](decisions/0001-record-decisions.md).\n\nhost: x." + "unique" + ".ai\n"},
			"docs/README.md", "R15", "company domain",
		},
		{
			"diagram that is not well-formed",
			map[string]string{"docs/img/flow.svg": "<svg viewBox=\"0 0 1 1\"><title>t</title>\n"},
			"docs/img/flow.svg", "R16", "not well-formed XML",
		},
		{
			"diagram without a viewBox",
			map[string]string{"docs/img/flow.svg": strings.Replace(validSVG, ` viewBox="0 0 10 10"`, "", 1)},
			"docs/img/flow.svg", "R16", "no viewBox",
		},
		{
			"diagram without a desc",
			map[string]string{"docs/img/flow.svg": strings.Replace(validSVG, "<desc>A box.</desc>", "", 1)},
			"docs/img/flow.svg", "R16", "no <desc> under <svg>",
		},
		{
			"diagram with a script",
			map[string]string{"docs/img/flow.svg": strings.Replace(validSVG, "</svg>", "<script>alert(1)</script></svg>", 1)},
			"docs/img/flow.svg", "R16", "<script> is not allowed",
		},
		{
			"diagram with an event handler",
			map[string]string{"docs/img/flow.svg": strings.Replace(validSVG, "<rect ", `<rect onclick="x()" `, 1)},
			"docs/img/flow.svg", "R16", "event handler onclick",
		},
		{
			"diagram with an external link",
			map[string]string{"docs/img/flow.svg": strings.Replace(validSVG, "</svg>", `<a href="https://example.test/">x</a></svg>`, 1)},
			"docs/img/flow.svg", "R16", "points outside the file",
		},
		{
			"diagram with an external font",
			map[string]string{"docs/img/flow.svg": strings.Replace(validSVG, "rect { fill: #fff; }", "@import url(https://fonts.example.test/a.css);", 1)},
			"docs/img/flow.svg", "R16", "a style refers to a resource outside the file",
		},
		{
			"diagram with an external fill",
			map[string]string{"docs/img/flow.svg": strings.Replace(validSVG, `marker-end="url(#a)"`, `fill="url('https://example.test/p.svg#g')"`, 1)},
			"docs/img/flow.svg", "R16", "attribute fill refers to a resource outside the file",
		},
		{
			"workflow of a module that does not exist",
			map[string]string{".github/workflows/go-gone.yaml": strings.ReplaceAll(goToolsWorkflow, "tools", "gone")},
			".github/workflows/go-gone.yaml", "R11", `module "dev/gone" of ./.github/actions/go-module is not a Go module`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			files := withPins(t, validRepo())
			for name, content := range tt.change {
				if content == deleted {
					delete(files, name)
					continue
				}
				files[name] = content
			}
			found, err := runChecks(fixture(t, files))
			if err != nil {
				t.Fatal(err)
			}
			if !slices.ContainsFunc(found, func(f finding) bool {
				return f.file == tt.file && f.rule == tt.rule && strings.Contains(f.msg, tt.msg)
			}) {
				t.Fatalf("no %s finding for %s containing %q; got %v", tt.rule, tt.file, tt.msg, found)
			}
		})
	}
}

func TestSlug(t *testing.T) {
	t.Parallel()
	tests := map[string]string{
		"Go · tools":                          "go--tools",
		"Running the `sandbox`":               "running-the-sandbox",
		"See [the docs](x.md) now!":           "see-the-docs-now",
		"Where the catalogue and T-02 differ": "where-the-catalogue-and-t-02-differ",
		"CI 🚀":                                "ci-",
	}
	for in, want := range tests {
		if got := slug(in); got != want {
			t.Errorf("slug(%q) = %q, want %q", in, got, want)
		}
	}
	d := parseMarkdown([]byte("# A\n\n## A\n\n```md\n# Not a heading\n```\n<a id=\"custom\"></a>\n"))
	got := d.slugs()
	for _, want := range []string{"a", "a-1", "custom"} {
		if !got[want] {
			t.Errorf("slugs() lacks %q: %v", want, got)
		}
	}
	if got["not-a-heading"] {
		t.Errorf("a heading inside a code block got an anchor")
	}
}

func TestMakeTargets(t *testing.T) {
	t.Parallel()
	tests := map[string][]string{
		"make sandbox/cluster && make sandbox/e2e && make test/e2e": {"sandbox/cluster", "sandbox/e2e", "test/e2e"},
		"make sandbox/up KONG_CHART_VERSION=1.2.3":                  {"sandbox/up"},
		`eval "$(make -s tools/env)"`:                               {"tools/env"},
		"make -C tools go/lint test/unit":                           {"go/lint", "test/unit"},
		"make sandbox/doctor    # check the tools":                  {"sandbox/doctor"},
		"make sandbox/cluster      Docker network + kind":           {"sandbox/cluster"},
		"# make sure the cluster exists":                            nil,
		"make sandbox/e2e-changed BASE=origin/main":                 {"sandbox/e2e-changed"},
		"make <target> ...":                                         nil,
		"cmake build":                                               nil,
	}
	for in, want := range tests {
		if got := makeTargets(in); !slices.Equal(got, want) {
			t.Errorf("makeTargets(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestParseMakefile(t *testing.T) {
	t.Parallel()
	mk := parseMakefile([]byte(".PHONY: sandbox/up sandbox/down\nX := 1\ngo/build: $(addprefix go/build/,a) ## Build\n" +
		"go/build/%:\n\tgo build\n$(addsuffix /x,a): export Y := 1\n"))
	for _, ok := range []string{"sandbox/up", "sandbox/down", "go/build", "go/build/dev/tools"} {
		if !mk.has(ok) {
			t.Errorf("has(%q) = false", ok)
		}
	}
	for _, no := range []string{"X", "go/build/", "export", "build", "up"} {
		if mk.has(no) {
			t.Errorf("has(%q) = true", no)
		}
	}
}

func TestWorkflowFileName(t *testing.T) {
	t.Parallel()
	tests := map[string]string{
		"Sandbox · Static checks":                     "sandbox-static-checks.yaml",
		"GitHub · Policies · Verify · Pinned Actions": "github-policies-verify-pinned-actions.yaml",
		"Repository · Policy":                         "repository-policy.yaml",
		"🚀 Release (v2.x)":                            "release-v2-x.yaml",
	}
	for in, want := range tests {
		if got := workflowFileName(in); got != want {
			t.Errorf("workflowFileName(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestMatrixCombos(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		matrix any
		want   []string
	}{
		{
			"product with exclude and include",
			map[string]any{
				"os":      []any{"linux", "mac"},
				"go":      []any{float64(1), float64(2)},
				"exclude": []any{map[string]any{"os": "mac", "go": float64(1)}},
				"include": []any{map[string]any{"os": "linux", "extra": "x"}, map[string]any{"os": "win", "go": float64(3)}},
			},
			[]string{"extra=x go=1 os=linux", "extra=x go=2 os=linux", "go=2 os=mac", "go=3 os=win"},
		},
		{
			"JSON literals in an expression",
			`${{ fromJSON(x && '{"include":[{"m":"a"}]}' || '{"include":[{"m":"b"}]}') }}`,
			[]string{"m=a", "m=b"},
		},
		{"unknown", "${{ fromJSON(needs.x.outputs.matrix) }}", nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var got []string
			for _, c := range matrixCombos(tt.matrix) {
				var parts []string
				for _, k := range sortedKeys(c) {
					parts = append(parts, k+"="+c[k])
				}
				got = append(got, strings.Join(parts, " "))
			}
			slices.Sort(got)
			if !slices.Equal(got, tt.want) {
				t.Fatalf("got %q, want %q", got, tt.want)
			}
		})
	}
}

func TestGoModules(t *testing.T) {
	t.Parallel()
	files := validRepo()
	for _, name := range []string{
		"go.mod", "test/e2e/go.mod", "a/b/c/go.mod", "a/b/c/d/go.mod", "vendor/x/go.mod", "test/vendor/go.mod",
		"web/node_modules/x/go.mod", ".tools/x/go.mod",
	} {
		files[name] = "module example.test/x\n"
	}
	got := goModules(fixture(t, files))
	if want := []string{"a/b/c", "dev/tools", "test/e2e"}; !slices.Equal(got, want) {
		t.Fatalf("goModules = %v, want %v", got, want)
	}
}

func TestGlobs(t *testing.T) {
	t.Parallel()
	files := []string{
		"dev/sandbox/gateways/kong/e2e.env", "dev/tools/go.mod", "dev/sandbox/Tiltfile", "test/e2e/jwt/jwt_test.go",
	}
	tests := map[string]bool{
		"dev/sandbox/{cni,gateways}/*/e2e.env": true,
		"**/go.mod":                            true,
		"dev/sandbox/Tiltfile":                 true,
		"/dev/sandbox/Tiltfile":                true,
		"test/e2e/**":                          true,
		"dev/{sandbox,tools}/*.mod":            true,
		"dev/{sandbox,tools}/*.sum":            false,
		"dev/{sandbox,tools}/go.{mod,sum}":     true,
		"*.go":                                 false,
		"test/e2e/*/*_test.go":                 true,
	}
	for glob, want := range tests {
		if got := globMatchesAny(glob, files); got != want {
			t.Errorf("globMatchesAny(%q) = %v, want %v", glob, got, want)
		}
	}
}

func TestWritePins(t *testing.T) {
	t.Parallel()
	r := fixture(t, validRepo())
	if err := writePins(r); err != nil {
		t.Fatal(err)
	}
	data, err := r.root.ReadFile(pinsDoc)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "| `KIND_NODE_IMAGE` | docker | `kindest/node` | `dev/sandbox/config/settings.env` |") {
		t.Fatalf("pins page lacks the pin:\n%s", data)
	}
}
