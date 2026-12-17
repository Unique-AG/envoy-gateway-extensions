package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// tree writes a repository root with the first chart's values and schema.
func tree(t *testing.T, values, schema string) string {
	t.Helper()
	root := t.TempDir()
	dir := filepath.Join(root, charts[0].dir)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string]string{"values.yaml": values, "values.schema.json": schema} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(filepath.Join(root, filepath.Dir(charts[0].page)), 0o750); err != nil {
		t.Fatal(err)
	}
	return root
}

const (
	// YAML cannot be indented with tabs, so the lines are joined from strings.
	values = "nameOverride: \"\"\n" +
		"mode: fast\n" +
		"replicas: 2\n" +
		"limits:\n" +
		"  cpu: 500m\n" +
		"  timeout: null\n" +
		"  pipe: \"a|b\"\n" +
		"labels: {}\n" +
		"extAuthz:\n" +
		"  nameOverride: service\n" +
		"group:\n" +
		"  enabled: true\n" +
		"  ports: [{port: 443}]\n" +
		"  affinity: {nodeAffinity: {required: {terms: [{matchExpressions: [{key: a, operator: In, values: [b]}]}]}}}\n"

	schema = `{
	"definitions": {
		"stringMap": {"type": "object", "additionalProperties": {"type": "string"}},
		"openObject": {"type": "object"}
	},
	"properties": {
		"nameOverride": {"description": "Replaces the chart name.", "type": "string"},
		"mode": {"description": "How fast.", "enum": ["fast", "slow"]},
		"replicas": {"description": "Number of pods.", "type": "integer", "minimum": 1},
		"limits": {
			"description": "Resource limits.",
			"type": "object",
			"properties": {
				"cpu": {"description": "CPU limit.", "type": "string"},
				"timeout": {"description": "Time limit.", "type": ["string", "null"]},
				"pipe": {"description": "A value with a bar.", "type": "string"}
			}
		},
		"labels": {"description": "Labels.", "$ref": "#/definitions/stringMap"},
		"extAuthz": {"description": "The service chart's values.", "type": "object"},
		"group": {
			"description": "A group.",
			"type": "object",
			"properties": {
				"enabled": {"description": "Switch.", "type": "boolean"},
				"ports": {"description": "Ports.", "type": "array", "items": {"type": "object"}},
				"affinity": {"description": "Affinity.", "$ref": "#/definitions/openObject"}
			}
		}
	}
}`
)

func TestRunWritesThenChecks(t *testing.T) {
	t.Parallel()
	root := tree(t, values, schema)
	var out bytes.Buffer
	list := charts[:1]
	if err := run(root, list, true, &out); err == nil || !strings.Contains(err.Error(), "run make generate/chart-values") {
		t.Fatalf("check before writing: %v, want a stale error", err)
	}
	if err := run(root, list, false, &out); err != nil {
		t.Fatal(err)
	}
	if err := run(root, list, true, &out); err != nil {
		t.Fatalf("check after writing: %v", err)
	}
	raw, err := os.ReadFile(filepath.Join(root, charts[0].page)) //nolint:gosec // G304: a file of the test's own tree.
	if err != nil {
		t.Fatal(err)
	}
	got := string(raw)
	for _, want := range []string{
		"# Gateway chart values\n",
		"regenerate it with `make generate/chart-values`.",
		"## General\n",
		"| `nameOverride` | string | `\"\"` | Replaces the chart name. |",
		"| `mode` | string | `\"fast\"` | How fast. One of `fast` or `slow`. |",
		"| `replicas` | integer | `2` | Number of pods. |",
		"| `labels` | map of strings | `{}` | Labels. |",
		"| `extAuthz` | object | `{\"nameOverride\":\"service\"}` | The service chart's values. Its keys are listed in [service chart values](service-chart-values.md). |",
		"## limits\n\nResource limits.\n",
		"| `limits.timeout` | string or null | `null` | Time limit. |",
		"| `limits.pipe` | string | `\"a\\|b\"` | A value with a bar. |",
		"| `group.ports` | array of objects | `[{\"port\":443}]` | Ports. |",
		"| `group.affinity` | object | long, see the [chart defaults](../../charts/envoy-gateway-extensions/values.yaml) | Affinity. |",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("page lacks %q:\n%s", want, got)
		}
	}
	// The sections follow values.yaml, with the general one first.
	if general, limits, group := strings.Index(got, "## General"), strings.Index(got, "## limits"),
		strings.Index(got, "## group"); general > limits || limits > group {
		t.Errorf("sections out of order:\n%s", got)
	}
}

func TestRunErrors(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ name, values, schema, want string }{
		{"value without schema entry", "extra: 1\n", `{"properties": {}}`, "no entry for extra"},
		{
			"nested value without schema entry", "group:\n  extra: 1\n",
			`{"properties": {"group": {"description": "g", "properties": {}}}}`, "no entry for group.extra",
		},
		{"value without description", "replicas: 2\n", `{"properties": {"replicas": {"type": "integer"}}}`, "replicas has no description"},
		{
			"group without description", "group:\n  a: 1\n",
			`{"properties": {"group": {"properties": {"a": {"description": "a"}}}}}`, "group has no description",
		},
		{"description with a bar", "a: 1\n", `{"properties": {"a": {"description": "x | y"}}}`, "breaks the table"},
		{"values not a mapping", "- a\n", `{}`, "not a mapping"},
		{"values not YAML", "a: [\n", `{}`, "parse the values"},
		{"schema not JSON", "a: 1\n", `{`, "parse the schema"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			_, err := render(tree(t, c.values, c.schema), charts[0])
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("error %v, want one containing %q", err, c.want)
			}
		})
	}
	if err := run(t.TempDir(), charts, false, &bytes.Buffer{}); err == nil {
		t.Error("a root without the files: want an error")
	}
}
