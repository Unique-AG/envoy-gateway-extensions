package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// tree writes a repository root with the base schema and the configuration reference the generator reads.
func tree(t *testing.T, base, doc string) string {
	t.Helper()
	root := t.TempDir()
	for name, content := range map[string]string{chartBase: base, reference: doc} {
		path := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

const (
	base = `{"$schema": "http://json-schema.org/draft-07/schema#", "type": "object", "properties": {"replicaCount": {"type": "integer"}}}`
	doc  = "# Service\n\n" + sectionBegin + "\nstale\n" + sectionEnd + "\n\n## Next\n"
)

func TestRunWritesThenChecks(t *testing.T) {
	t.Parallel()
	root := tree(t, base, doc)
	var out bytes.Buffer
	if err := run(root, true, &out); err == nil || !strings.Contains(err.Error(), "run make generate/config") {
		t.Fatalf("check before writing: %v, want a stale error", err)
	}
	if err := run(root, false, &out); err != nil {
		t.Fatal(err)
	}
	if err := run(root, true, &out); err != nil {
		t.Fatalf("check after writing: %v", err)
	}
	raw, err := os.ReadFile(filepath.Join(root, chartSchema)) //nolint:gosec // G304: a file of the test's own tree.
	if err != nil {
		t.Fatal(err)
	}
	var s struct {
		Required   []string                   `json:"required"`
		Properties map[string]json.RawMessage `json:"properties"`
	}
	if err := json.Unmarshal(raw, &s); err != nil {
		t.Fatal(err)
	}
	if _, ok := s.Properties["config"]; !ok || s.Properties["replicaCount"] == nil || len(s.Required) != 1 || s.Required[0] != "config" {
		t.Errorf("composed schema %s", raw)
	}
	pageOut, err := os.ReadFile(filepath.Join(root, reference)) //nolint:gosec // G304: a file of the test's own tree.
	if err != nil {
		t.Fatal(err)
	}
	if got := string(pageOut); strings.Contains(got, "stale") || !strings.Contains(got, "| `jwt.issuer` | required |") ||
		!strings.HasSuffix(got, sectionEnd+"\n\n## Next\n") {
		t.Errorf("reference page:\n%s", got)
	}
}

func TestRunErrors(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ name, base, doc, want string }{
		{"base declares config", `{"properties": {"config": {}}}`, doc, "which is generated"},
		{"base without properties", `{}`, doc, "has no properties"},
		{"base not JSON", `{`, doc, "parse"},
		{"page without markers", base, "# Service\n", "no line"},
		{"page without end marker", base, sectionBegin + "\n", "no line"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			err := run(tree(t, c.base, c.doc), false, &bytes.Buffer{})
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("error %v, want one containing %q", err, c.want)
			}
		})
	}
	if err := run(t.TempDir(), false, &bytes.Buffer{}); err == nil {
		t.Error("a root without the files: want an error")
	}
}
