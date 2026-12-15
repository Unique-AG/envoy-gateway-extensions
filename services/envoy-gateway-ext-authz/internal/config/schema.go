package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"github.com/santhosh-tekuri/jsonschema/v6/kind"
	"sigs.k8s.io/yaml"
)

// durationPattern matches what time.ParseDuration reads, without a negative sign.
const durationPattern = `^\+?(0|(([0-9]+(\.[0-9]*)?|\.[0-9]+)(ns|us|µs|μs|ms|s|m|h))+)$`

// field is one declared key of the file.
type field struct {
	path  string // section.key
	index []int
	typ   reflect.Type
	tag   reflect.StructTag
}

// rulesOf is a section with rules that join its keys.
type rulesOf interface{ schemaRules() []map[string]any }

// compiled is the schema of the declarations, compiled once like a regular expression.
var compiled = sync.OnceValues(compileSchema)

// jsonKey returns the key of a struct field; false for fields the file does not hold.
func jsonKey(f reflect.StructField) (string, bool) {
	key, _, _ := strings.Cut(f.Tag.Get("json"), ",")
	return key, f.IsExported() && key != "" && key != "-"
}

// isSection reports whether t is a section of keys rather than a value.
func isSection(t reflect.Type) bool { return t.Kind() == reflect.Struct }

// fields returns every key below t in declaration order, sections first by section.
func fields(t reflect.Type, prefix string, index []int) []field {
	var out []field
	for i := range t.NumField() {
		f := t.Field(i)
		key, ok := jsonKey(f)
		if !ok {
			continue
		}
		idx := append(append([]int{}, index...), i)
		if isSection(f.Type) {
			out = append(out, fields(f.Type, prefix+key+".", idx)...)
			continue
		}
		out = append(out, field{path: prefix + key, index: idx, typ: f.Type, tag: f.Tag})
	}
	return out
}

// Schema returns the JSON schema (draft-07) of the configuration file.
func Schema() map[string]any { return objectSchema(reflect.TypeFor[Config]()) }

// objectSchema is the closed schema of a section; a section holding a required key is required itself.
func objectSchema(t reflect.Type) map[string]any {
	props := map[string]any{}
	var required []string
	for i := range t.NumField() {
		f := t.Field(i)
		key, ok := jsonKey(f)
		if !ok {
			continue
		}
		props[key] = valueSchema(f)
		if f.Tag.Get("required") != "" || (isSection(f.Type) && objectSchema(f.Type)["required"] != nil) {
			required = append(required, key)
		}
	}
	s := map[string]any{"type": "object", "additionalProperties": false, "properties": props}
	if required != nil {
		s["required"] = required
	}
	if r, ok := reflect.Zero(t).Interface().(rulesOf); ok {
		rules := r.schemaRules()
		all := make([]any, 0, len(rules))
		for _, rule := range rules {
			all = append(all, rule)
		}
		s["allOf"] = all
	}
	return s
}

// valueSchema is the schema of one key, from its type and tags.
func valueSchema(f reflect.StructField) map[string]any {
	s := map[string]any{}
	switch {
	case f.Type == reflect.TypeFor[Duration]():
		s = map[string]any{"type": "string", "pattern": durationPattern}
	case isSection(f.Type):
		s = objectSchema(f.Type)
	case f.Type.Kind() == reflect.String:
		s["type"] = "string"
		formatSchema(s, f.Tag.Get("format"))
		if f.Tag.Get("required") == "true" {
			s["minLength"] = 1
		}
	case f.Type.Kind() == reflect.Bool:
		s["type"] = "boolean"
	case f.Type.Kind() == reflect.Int:
		s["type"] = "integer"
	case f.Type.Kind() == reflect.Slice:
		s = listSchema(f.Tag)
	case f.Type.Kind() == reflect.Map:
		names := map[string]any{}
		formatSchema(names, f.Tag.Get("keyFormat"))
		s = map[string]any{"type": "object", "propertyNames": names, "additionalProperties": listSchema(f.Tag)}
	}
	if doc := f.Tag.Get("doc"); doc != "" {
		s["description"] = doc
	}
	if enum := f.Tag.Get("enum"); enum != "" && f.Type.Kind() != reflect.Slice && f.Type.Kind() != reflect.Map {
		s["enum"] = strings.Fields(enum)
	}
	if v, err := strconv.Atoi(f.Tag.Get("minimum")); err == nil {
		s["minimum"] = v
	}
	if def, ok := f.Tag.Lookup("default"); ok && !strings.HasPrefix(def, "=") {
		s["default"] = typedDefault(f.Type, def)
	}
	return s
}

// listSchema is the schema of a list of strings, the value of a list key or of each key of a map.
func listSchema(tag reflect.StructTag) map[string]any {
	items := map[string]any{"type": "string", "minLength": 1}
	formatSchema(items, tag.Get("format"))
	if enum := tag.Get("enum"); enum != "" {
		items["enum"] = strings.Fields(enum)
	}
	s := map[string]any{"type": "array", "items": items}
	if n, err := strconv.Atoi(tag.Get("minItems")); err == nil {
		s["minItems"] = n
	}
	if tag.Get("uniqueItems") == "true" {
		s["uniqueItems"] = true
	}
	return s
}

// formatSchema adds the pattern of a declared format to a string schema.
func formatSchema(s map[string]any, format string) {
	switch format {
	case "url":
		s["pattern"] = `^https?://[^/?#\s]+`
	case "hostPort":
		s["pattern"] = `^([^:/\s]+:[0-9]{1,5})?$`
	case "path":
		s["pattern"] = "^/"
	case "namespace":
		s["pattern"] = `^[a-z0-9]([-a-z0-9]{0,61}[a-z0-9])?$`
	}
}

// typedDefault returns a literal default as the JSON value of its type.
func typedDefault(t reflect.Type, def string) any {
	switch t.Kind() {
	case reflect.Bool:
		b, _ := strconv.ParseBool(def)
		return b
	case reflect.Int:
		n, _ := strconv.Atoi(def)
		return n
	case reflect.Slice:
		return strings.Fields(def)
	default:
		return def
	}
}

// applyDefaults sets every zero key that declares a default: the literal ones first, then those that take another
// key's value. A bool is the one kind whose zero value is a setting of its own, so a bool the file sets (in set) to
// false stays false when its default is true.
func applyDefaults(c *Config, set map[string]bool) error {
	v := reflect.ValueOf(c).Elem()
	all := fields(reflect.TypeFor[Config](), "", nil)
	byPath := map[string]field{}
	for _, f := range all {
		byPath[f.path] = f
	}
	for _, references := range []bool{false, true} {
		for _, f := range all {
			def, ok := f.tag.Lookup("default")
			fv := v.FieldByIndex(f.index)
			if !ok || strings.HasPrefix(def, "=") != references || !fv.IsZero() || (fv.Kind() == reflect.Bool && set[f.path]) {
				continue
			}
			if references {
				src, ok := byPath[def[1:]]
				if !ok {
					return fmt.Errorf("%s: the default names the unknown key %s", f.path, def[1:])
				}
				fv.Set(v.FieldByIndex(src.index))
				continue
			}
			if err := setLiteral(fv, def); err != nil {
				return fmt.Errorf("%s: %w", f.path, err)
			}
		}
	}
	return nil
}

// keysSet returns the dotted path of every key the document sets, sections included.
func keysSet(data []byte) (map[string]bool, error) {
	var doc map[string]any
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return nil, fmt.Errorf("parse the YAML: %w", err)
	}
	set := map[string]bool{}
	var walk func(prefix string, section map[string]any)
	walk = func(prefix string, section map[string]any) {
		for key, value := range section {
			set[prefix+key] = true
			if child, ok := value.(map[string]any); ok {
				walk(prefix+key+".", child)
			}
		}
	}
	walk("", doc)
	return set, nil
}

// setLiteral parses a literal default into a field.
func setLiteral(fv reflect.Value, def string) error {
	switch {
	case fv.Type() == reflect.TypeFor[Duration]():
		d, err := time.ParseDuration(def)
		if err != nil {
			return fmt.Errorf("parse the default %q: %w", def, err)
		}
		fv.SetInt(int64(d))
	case fv.Kind() == reflect.String:
		fv.SetString(def)
	case fv.Kind() == reflect.Int:
		n, err := strconv.Atoi(def)
		if err != nil {
			return fmt.Errorf("parse the default %q: %w", def, err)
		}
		fv.SetInt(int64(n))
	case fv.Kind() == reflect.Bool:
		b, err := strconv.ParseBool(def)
		if err != nil {
			return fmt.Errorf("parse the default %q: %w", def, err)
		}
		fv.SetBool(b)
	case fv.Kind() == reflect.Slice:
		fv.Set(reflect.ValueOf(strings.Fields(def)))
	}
	return nil
}

// Key is one key of the file as --help and the README show it.
type Key struct {
	Path, Doc string
	// Required is "true" (set and not empty), "present" (set, empty is a choice) or empty.
	Required string
	// Default is the literal default, DefaultKey the key whose value is taken instead; both empty: none.
	Default, DefaultKey string
	HasDefault          bool
}

// Keys lists every key of the file in declaration order.
func Keys() []Key {
	all := fields(reflect.TypeFor[Config](), "", nil)
	out := make([]Key, 0, len(all))
	for _, f := range all {
		k := Key{Path: f.path, Doc: f.tag.Get("doc"), Required: f.tag.Get("required")}
		def, ok := f.tag.Lookup("default")
		if ref, isRef := strings.CutPrefix(def, "="); isRef {
			k.DefaultKey = ref
		} else if ok {
			k.Default, k.HasDefault = def, true
		}
		out = append(out, k)
	}
	return out
}

// Summary says whether the key is required or what it defaults to, with format quoting each value or key.
func (k Key) Summary(format func(string) string) string {
	switch {
	case k.Required == "true":
		return "required"
	case k.Required == "present":
		return "required, may be empty"
	case k.DefaultKey != "":
		return "the value of " + format(k.DefaultKey)
	case k.HasDefault:
		return format(k.Default)
	default:
		return "none"
	}
}

// Reference documents every key of the file and every environment variable; --help prints it.
func Reference() string {
	var b strings.Builder
	b.WriteString("Configuration file (YAML, lowerCamelCase keys, an unknown key is an error; key, default, meaning):\n\n")
	for _, k := range Keys() {
		fmt.Fprintf(&b, "\t%-28s %-33s %s\n", k.Path, k.Summary(func(s string) string { return s }), k.Doc)
	}
	b.WriteString("\nDurations are Go durations such as 2s or 500ms.\n\nEnvironment:\n\n")
	for _, e := range Environment() {
		fmt.Fprintf(&b, "\t%-32s %s\n", e.Name, e.Doc)
	}
	return b.String()
}

func compileSchema() (*jsonschema.Schema, error) {
	raw, err := json.Marshal(Schema())
	if err != nil {
		return nil, fmt.Errorf("encode the schema: %w", err)
	}
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
	if err != nil {
		return nil, fmt.Errorf("decode the schema: %w", err)
	}
	c := jsonschema.NewCompiler()
	c.DefaultDraft(jsonschema.Draft7)
	if err := c.AddResource("config.json", doc); err != nil {
		return nil, fmt.Errorf("add the schema: %w", err)
	}
	s, err := c.Compile("config.json")
	if err != nil {
		return nil, fmt.Errorf("compile the schema: %w", err)
	}
	return s, nil
}

// validateDocument checks the YAML file against the schema of the declarations, naming each key that fails.
func validateDocument(data []byte) error {
	raw, err := yaml.YAMLToJSON(data)
	if err != nil {
		return fmt.Errorf("parse the YAML: %w", err)
	}
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
	if err != nil {
		return fmt.Errorf("decode the YAML: %w", err)
	}
	s, err := compiled()
	if err != nil {
		return err
	}
	var ve *jsonschema.ValidationError
	if err := s.Validate(doc); errors.As(err, &ve) {
		return describe(ve)
	} else if err != nil {
		return fmt.Errorf("validate the configuration: %w", err)
	}
	return nil
}

// describe turns the schema's findings into one error per finding, each led by the key it concerns.
func describe(ve *jsonschema.ValidationError) error {
	var errs []error
	seen := map[string]bool{}
	for _, u := range ve.BasicOutput().Errors {
		// The check of a key name reports the name as if it were the whole document; its parent names the key.
		if u.Error == nil || isGroup(u.Error.Kind) || isKeyNameDetail(u.KeywordLocation, u.Error.Kind) {
			continue
		}
		where := strings.ReplaceAll(strings.TrimPrefix(u.InstanceLocation, "/"), "/", ".")
		if _, ok := u.Error.Kind.(*kind.PropertyNames); ok {
			where = keyNameLocation(u.KeywordLocation)
		}
		if where == "" {
			where = "the file"
		}
		msg := where + ": " + u.Error.String()
		switch k := u.Error.Kind.(type) {
		case *kind.AdditionalProperties:
			msg += keyStyleHint(k.Properties)
		case *kind.Enum:
			if got, err := json.Marshal(k.Got); err == nil {
				msg += ", got " + string(got)
			}
		}
		if !seen[msg] {
			seen[msg] = true
			errs = append(errs, errors.New(msg))
		}
	}
	return errors.Join(errs...)
}

// keyNameLocation is the key whose names a finding of propertyNames checks, read from the schema location: the
// validator can give such a finding the instance location of another finding.
func keyNameLocation(keyword string) string {
	var keys []string
	parts := strings.Split(strings.TrimPrefix(keyword, "/"), "/")
	for i := 0; i+1 < len(parts); i++ {
		if parts[i] == "properties" {
			keys = append(keys, parts[i+1])
			i++
		}
	}
	return strings.Join(keys, ".")
}

// isKeyNameDetail reports a finding below the check of a key name, which the check itself already names.
func isKeyNameDetail(keyword string, k jsonschema.ErrorKind) bool {
	_, isName := k.(*kind.PropertyNames)
	return !isName && strings.Contains(keyword, "/propertyNames/")
}

// isGroup reports a finding that only says its parts failed, which are listed on their own.
func isGroup(k jsonschema.ErrorKind) bool {
	switch k.(type) {
	case *kind.Group, *kind.AllOf, *kind.Reference:
		return true
	}
	return false
}

// keyStyleHint names the lowerCamelCase key of each unknown key written in kebab case, the style of earlier versions.
func keyStyleHint(keys []string) string {
	var hints []string
	for _, k := range keys {
		parts := strings.Split(k, "-")
		if len(parts) == 1 {
			continue
		}
		for i := 1; i < len(parts); i++ {
			if parts[i] != "" {
				parts[i] = strings.ToUpper(parts[i][:1]) + parts[i][1:]
			}
		}
		hints = append(hints, fmt.Sprintf("write %s instead of %s", strings.Join(parts, ""), k))
	}
	if hints == nil {
		return ""
	}
	return " (keys are lowerCamelCase: " + strings.Join(hints, ", ") + ")"
}
