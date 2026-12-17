// Command chart-values writes the values reference page of each chart: every value of values.yaml with its key path,
// type, default and the description of values.schema.json, grouped by top-level section. It fails when a value has no
// description, and with -check it writes nothing and fails when a committed page differs from what it would write.
// Usage: go run ./chart-values [-root <repository root>] [-check]
package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"go.yaml.in/yaml/v3"
)

// chart says which chart a page documents and where it goes; folders and pages are relative to the repository root.
type chart struct {
	dir   string
	page  string
	title string
	// intro follows the notice that the page is generated.
	intro string
	// leaves are the key paths whose content is not listed key by key, with the sentence that says where it is.
	leaves map[string]string
}

var charts = []chart{
	{
		dir:   "charts/envoy-gateway-extensions",
		page:  "docs/reference/gateway-chart-values.md",
		title: "Gateway chart values",
		intro: "Every value of the [gateway chart](../../charts/envoy-gateway-extensions/README.md), by section. A duration is a Gateway " +
			"API duration such as `90s` or `1h30m`.",
		leaves: map[string]string{"extAuthz": "Its keys are listed in [service chart values](service-chart-values.md)."},
	},
	{
		dir:   "charts/envoy-gateway-ext-authz",
		page:  "docs/reference/service-chart-values.md",
		title: "Service chart values",
		intro: "Every value of the [service chart](../../charts/envoy-gateway-ext-authz/README.md), by section.",
		leaves: map[string]string{
			"config": "The [configuration reference](authorization-service-configuration.md) lists the keys.",
		},
	},
}

// generalTitle heads the section of the values that sit at the top of the file, outside any group.
const generalTitle = "General"

// maxDefault is the longest default, as JSON, that a table cell shows: JSON does not wrap, so a longer one would squeeze
// the description. It is left to the chart's values.yaml.
const maxDefault = 50

func main() {
	root := flag.String("root", "../..", "the repository root")
	check := flag.Bool("check", false, "fail when a page is out of date instead of writing it")
	flag.Parse()
	if err := run(*root, charts, *check, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "chart-values:", err)
		os.Exit(1)
	}
}

func run(root string, list []chart, check bool, out io.Writer) error {
	var stale []string
	for _, c := range list {
		page, err := render(root, c)
		if err != nil {
			return fmt.Errorf("%s: %w", c.dir, err)
		}
		path := filepath.Join(root, c.page)
		current, err := os.ReadFile(path) //nolint:gosec // G304: a file of the repository.
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("read %s: %w", c.page, err)
		}
		if bytes.Equal(current, page) {
			continue
		}
		if check {
			stale = append(stale, c.page)
			continue
		}
		if err := os.WriteFile(path, page, 0o644); err != nil { //nolint:gosec // G306: a file of the repository.
			return fmt.Errorf("write %s: %w", c.page, err)
		}
		fmt.Fprintf(out, "wrote %s\n", c.page)
	}
	if stale != nil {
		return fmt.Errorf("%s out of date with the chart's values: run make generate/chart-values", strings.Join(stale, ", "))
	}
	return nil
}

// render reads the chart's values and schema and returns its page.
func render(root string, c chart) ([]byte, error) {
	raw, err := os.ReadFile(filepath.Join(root, c.dir, "values.yaml")) //nolint:gosec // G304: a file of the repository.
	if err != nil {
		return nil, fmt.Errorf("read the values: %w", err)
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		return nil, fmt.Errorf("parse the values: %w", err)
	}
	if doc.Kind != yaml.DocumentNode || len(doc.Content) != 1 || doc.Content[0].Kind != yaml.MappingNode {
		return nil, errors.New("values.yaml is not a mapping")
	}
	rawSchema, err := os.ReadFile(filepath.Join(root, c.dir, "values.schema.json")) //nolint:gosec // G304: a file of the repository.
	if err != nil {
		return nil, fmt.Errorf("read the schema: %w", err)
	}
	var schema map[string]any
	if err := json.Unmarshal(rawSchema, &schema); err != nil {
		return nil, fmt.Errorf("parse the schema: %w", err)
	}
	w := &walker{schema: schema, leaves: c.leaves, chartDefaults: "../../" + c.dir + "/values.yaml"}
	if err := w.topLevel(doc.Content[0]); err != nil {
		return nil, err
	}
	return w.page(c), nil
}

// row is one value of the page.
type row struct{ key, typ, def, desc string }

// section is a heading with its sentence and the values below it.
type section struct {
	title, desc string
	rows        []row
}

// walker collects the sections of one chart.
type walker struct {
	schema        map[string]any
	leaves        map[string]string
	chartDefaults string
	general       section
	groups        []section
}

// topLevel lists every key of values.yaml: a group of values becomes a section, a value of its own goes to the general one.
func (w *walker) topLevel(values *yaml.Node) error {
	w.general = section{title: generalTitle, desc: "Values that belong to no group."}
	props := properties(w.schema)
	for i := 0; i+1 < len(values.Content); i += 2 {
		key, val := values.Content[i].Value, values.Content[i+1]
		prop, ok := props[key].(map[string]any)
		if !ok {
			return fmt.Errorf("values.schema.json has no entry for %s", key)
		}
		resolved := w.resolve(prop)
		if !w.isGroup(key, val, resolved) {
			r, err := w.row(key, prop, val)
			if err != nil {
				return err
			}
			w.general.rows = append(w.general.rows, r)
			continue
		}
		desc, _ := prop["description"].(string)
		if desc == "" {
			return fmt.Errorf("%s has no description in values.schema.json", key)
		}
		group := section{title: key, desc: desc}
		if err := w.group(&group, key, val, resolved); err != nil {
			return err
		}
		w.groups = append(w.groups, group)
	}
	return nil
}

// isGroup says whether a value is listed by its keys: a non-empty mapping whose schema declares its properties.
func (w *walker) isGroup(path string, val *yaml.Node, schema map[string]any) bool {
	_, leaf := w.leaves[path]
	return !leaf && val.Kind == yaml.MappingNode && len(val.Content) > 0 && properties(schema) != nil
}

// group adds the values below a mapping to the section.
func (w *walker) group(s *section, prefix string, values *yaml.Node, schema map[string]any) error {
	props := properties(schema)
	for i := 0; i+1 < len(values.Content); i += 2 {
		key, val := values.Content[i].Value, values.Content[i+1]
		path := prefix + "." + key
		prop, ok := props[key].(map[string]any)
		if !ok {
			return fmt.Errorf("values.schema.json has no entry for %s", path)
		}
		if resolved := w.resolve(prop); w.isGroup(path, val, resolved) {
			if err := w.group(s, path, val, resolved); err != nil {
				return err
			}
			continue
		}
		r, err := w.row(path, prop, val)
		if err != nil {
			return err
		}
		s.rows = append(s.rows, r)
	}
	return nil
}

// row describes one value; the description is the schema's own, since a shared definition cannot say what a key is for.
func (w *walker) row(path string, prop map[string]any, val *yaml.Node) (row, error) {
	desc, _ := prop["description"].(string)
	resolved := w.resolve(prop)
	if desc == "" {
		return row{}, fmt.Errorf("%s has no description in values.schema.json", path)
	}
	if strings.ContainsAny(desc, "|\n") {
		return row{}, fmt.Errorf("the description of %s holds a '|' or a line break, which breaks the table", path)
	}
	if values, ok := resolved["enum"].([]any); ok {
		desc += " One of " + joinCode(values) + "."
	}
	if note := w.leaves[path]; note != "" {
		desc += " " + note
	}
	typ := w.typeOf(resolved, val)
	def := "`" + defaultOf(val) + "`"
	if len(defaultOf(val)) > maxDefault {
		def = "long, see the [chart defaults](" + w.chartDefaults + ")"
	}
	return row{key: "`" + path + "`", typ: typ, def: def, desc: desc}, nil
}

// resolve follows a reference to a definition of the schema once.
func (w *walker) resolve(n map[string]any) map[string]any {
	ref, ok := n["$ref"].(string)
	if !ok {
		return n
	}
	name, ok := strings.CutPrefix(ref, "#/definitions/")
	if !ok {
		return n
	}
	defs, _ := w.schema["definitions"].(map[string]any)
	if def, ok := defs[name].(map[string]any); ok {
		return def
	}
	return n
}

func properties(n map[string]any) map[string]any {
	props, _ := n["properties"].(map[string]any)
	return props
}

// typeOf names a value's type in the words of the values file: from the schema, and from the default where the schema
// says nothing.
func (w *walker) typeOf(n map[string]any, val *yaml.Node) string {
	switch t := n["type"].(type) {
	case string:
		return w.detail(t, n)
	case []any:
		names := make([]string, len(t))
		for i, name := range t {
			names[i], _ = name.(string)
		}
		return joinOr(names)
	}
	for _, key := range []string{"enum", "const"} {
		switch v := n[key].(type) {
		case []any:
			if len(v) > 0 {
				return jsonType(v[0])
			}
		case nil:
		default:
			return jsonType(v)
		}
	}
	return yamlType(val)
}

// detail adds what an array holds or a map maps to.
func (w *walker) detail(t string, n map[string]any) string {
	switch t {
	case "array":
		if items, ok := n["items"].(map[string]any); ok {
			if it, ok := w.resolve(items)["type"].(string); ok {
				return "array of " + it + "s"
			}
		}
	case "object":
		if extra, ok := n["additionalProperties"].(map[string]any); ok {
			if et, ok := w.resolve(extra)["type"].(string); ok {
				return "map of " + et + "s"
			}
		}
	}
	return t
}

func jsonType(v any) string {
	switch v := v.(type) {
	case string:
		return "string"
	case bool:
		return "boolean"
	case float64:
		if v == float64(int64(v)) {
			return "integer"
		}
		return "number"
	}
	return "object"
}

func yamlType(n *yaml.Node) string {
	switch n.Kind {
	case yaml.MappingNode:
		return "object"
	case yaml.SequenceNode:
		return "array"
	case yaml.ScalarNode, yaml.DocumentNode, yaml.AliasNode:
		switch n.ShortTag() {
		case "!!int":
			return "integer"
		case "!!float":
			return "number"
		case "!!bool":
			return "boolean"
		case "!!null":
			return "null"
		}
	}
	return "string"
}

// joinOr writes "a", "a or b" or "a, b or c".
func joinOr(names []string) string {
	if len(names) < 2 {
		return strings.Join(names, "")
	}
	return strings.Join(names[:len(names)-1], ", ") + " or " + names[len(names)-1]
}

// joinCode writes the values as code, "`a`", "`a` or `b`" or "`a`, `b` or `c`".
func joinCode(values []any) string {
	names := make([]string, len(values))
	for i, v := range values {
		names[i] = fmt.Sprintf("`%v`", v)
	}
	return joinOr(names)
}

// defaultOf writes a default as compact JSON, in the order of the file.
func defaultOf(n *yaml.Node) string {
	var b strings.Builder
	writeJSON(&b, n)
	return strings.ReplaceAll(b.String(), "|", `\|`)
}

func writeJSON(b *strings.Builder, n *yaml.Node) {
	switch n.Kind {
	case yaml.MappingNode:
		b.WriteByte('{')
		for i := 0; i+1 < len(n.Content); i += 2 {
			if i > 0 {
				b.WriteByte(',')
			}
			b.WriteString(quote(n.Content[i].Value) + ":")
			writeJSON(b, n.Content[i+1])
		}
		b.WriteByte('}')
	case yaml.SequenceNode:
		b.WriteByte('[')
		for i, item := range n.Content {
			if i > 0 {
				b.WriteByte(',')
			}
			writeJSON(b, item)
		}
		b.WriteByte(']')
	case yaml.AliasNode:
		writeJSON(b, n.Alias)
	default:
		switch n.ShortTag() {
		case "!!int", "!!float", "!!bool":
			b.WriteString(n.Value)
		case "!!null":
			b.WriteString("null")
		default:
			b.WriteString(quote(n.Value))
		}
	}
}

func quote(s string) string {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(s) // a string always encodes
	return strings.TrimSuffix(b.String(), "\n")
}

// page writes the Markdown of the sections.
func (w *walker) page(c chart) []byte {
	var b strings.Builder
	fmt.Fprintf(&b, "# %s\n\n", c.title)
	fmt.Fprintf(&b, "This page is generated from the chart's values and schema; regenerate it with `make generate/chart-values`.\n\n")
	fmt.Fprintf(&b, "%s\n", c.intro)
	sections := w.groups
	if len(w.general.rows) > 0 {
		sections = append([]section{w.general}, sections...)
	}
	for _, s := range sections {
		fmt.Fprintf(&b, "\n## %s\n\n%s\n\n| Key | Type | Default | Description |\n| --- | --- | --- | --- |\n", s.title, s.desc)
		for _, r := range s.rows {
			fmt.Fprintf(&b, "| %s | %s | %s | %s |\n", r.key, r.typ, r.def, r.desc)
		}
	}
	return []byte(b.String())
}
