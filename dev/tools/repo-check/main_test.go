package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const goToolsWorkflow = "name: \"Go · tools\"\non:\n  pull_request:\njobs:\n  go:\n    steps:\n" +
	"      - uses: ./.github/actions/go-module\n        with:\n          module: dev/tools\n"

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
		"dev/tools/go.mod":                "module example.test/tools\n",
		".github/workflows/go-tools.yaml": goToolsWorkflow,
		"dev/tools/run":                   "#!/usr/bin/env python3\n",
	}
}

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
