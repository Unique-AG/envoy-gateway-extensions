// Command route-parents is a Helm post-renderer: it gives every HTTPRoute that names one Gateway (the primary) as a parent
// the same parent reference to a second Gateway (the secondary), so the routes of every release are served by both
// gateways of a combined gateway module while they stay in the releases that own them. A route that only one gateway
// understands says so with the annotation onlyAnnotation: primary keeps it as it is, secondary moves its parent
// references to the secondary. -annotate sets an annotation on one route whose chart offers no way to set it, such as
// the auth mode one gateway reads and the other ignores. Every other document passes through unchanged. Helm runs it as
// the postrenderer plugin of plugin.yaml in this folder (make sandbox/route-parents installs it under .tools/).
// Usage: route-parents -gateway <namespace/name> -add <namespace/name> -namespace <release namespace>
// [-annotate <namespace>/<name>:<key>=<value> ...] < manifests
package main

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"sigs.k8s.io/yaml"
)

const (
	gatewayGroup = "gateway.networking.k8s.io"
	gatewayKind  = "Gateway"
	// onlyAnnotation names the one gateway of a route meant for one of them: primary or secondary.
	onlyAnnotation = "sandbox.unique.test/only-gateway"
)

// ref is a Gateway as namespace and name.
type ref struct {
	namespace, name string
}

// annotations are the annotations -annotate sets, by route.
type annotations map[ref]map[string]string

// String implements flag.Value.
func (a annotations) String() string { return fmt.Sprint(map[ref]map[string]string(a)) }

// Set implements flag.Value for one <namespace>/<name>:<key>=<value>.
func (a annotations) Set(value string) error {
	route, annotation, ok := strings.Cut(value, ":")
	key, val, hasValue := strings.Cut(annotation, "=")
	if !ok || !hasValue || key == "" {
		return fmt.Errorf("-annotate %q must be <namespace>/<name>:<key>=<value>", value)
	}
	r, err := parseRef("annotate", route)
	if err != nil {
		return err
	}
	if a[r] == nil {
		a[r] = map[string]string{}
	}
	if old, set := a[r][key]; set && old != val {
		return fmt.Errorf("-annotate sets %s on %s/%s twice: %q and %q", key, r.namespace, r.name, old, val)
	}
	a[r][key] = val
	return nil
}

func parseRef(flagName, value string) (ref, error) {
	ns, name, ok := strings.Cut(value, "/")
	if !ok || ns == "" || name == "" || strings.Contains(name, "/") {
		return ref{}, fmt.Errorf("-%s %q must be <namespace>/<name>", flagName, value)
	}
	return ref{ns, name}, nil
}

// splitDocuments splits a YAML stream at its "---" separator lines; the separators are dropped.
func splitDocuments(stream []byte) [][]byte {
	var docs [][]byte
	var current bytes.Buffer
	for _, line := range bytes.SplitAfter(stream, []byte("\n")) {
		if strings.TrimRight(string(line), " \t\r\n") == "---" {
			docs = append(docs, bytes.Clone(current.Bytes()))
			current.Reset()
			continue
		}
		current.Write(line)
	}
	return append(docs, current.Bytes())
}

// pointsTo reports whether a parent reference names the Gateway target; a reference without a namespace is in the
// route's namespace.
func pointsTo(parent map[string]any, target ref, routeNamespace string) bool {
	group, _ := parent["group"].(string)
	kind, _ := parent["kind"].(string)
	name, _ := parent["name"].(string)
	namespace, _ := parent["namespace"].(string)
	if namespace == "" {
		namespace = routeNamespace
	}
	return (group == "" || group == gatewayGroup) && (kind == "" || kind == gatewayKind) &&
		name == target.name && namespace == target.namespace
}

// sameParent reports whether two parent references name the same Gateway listener; a reference without a namespace is
// in the route's namespace.
func sameParent(a, b map[string]any, routeNamespace string) bool {
	key := func(p map[string]any) string {
		namespace, _ := p["namespace"].(string)
		if namespace == "" {
			namespace = routeNamespace
		}
		return fmt.Sprint(p["name"], namespace, p["sectionName"], p["port"])
	}
	return key(a) == key(b)
}

// addParents returns the parent references of a route with a copy of every reference to from that points to add
// instead, or with each of them pointing to add in place of from when move is set; changed is false when nothing changed.
// A reference already in the list is not added again: the Gateway API rejects a route with two identical parents.
func addParents(parents []any, from, add ref, routeNamespace string, move bool) (out []any, changed bool, err error) {
	if !move {
		out = append(out, parents...)
	}
	appendNew := func(parent map[string]any) bool {
		for _, o := range out {
			if m, ok := o.(map[string]any); ok && sameParent(m, parent, routeNamespace) {
				return false
			}
		}
		out = append(out, parent)
		return true
	}
	for i, p := range parents {
		parent, ok := p.(map[string]any)
		if !ok {
			return nil, false, fmt.Errorf("parentRefs[%d] is not a mapping", i)
		}
		if !pointsTo(parent, from, routeNamespace) {
			if move && !appendNew(parent) {
				changed = true
			}
			continue
		}
		extra := map[string]any{}
		for k, v := range parent {
			extra[k] = v
		}
		extra["name"], extra["namespace"] = add.name, add.namespace
		// Moving drops the reference to from, so the route changes even when the reference to add is already there.
		if appendNew(extra) || move {
			changed = true
		}
	}
	return out, changed, nil
}

// annotate sets the annotations of set on the metadata meta; changed is false when every one was there already. A route
// that carries one of them with another value is an error, so the chart and the flag never disagree unnoticed.
func annotate(meta map[string]any, set map[string]string) (changed bool, err error) {
	if len(set) == 0 {
		return false, nil
	}
	current, _ := meta["annotations"].(map[string]any)
	if current == nil {
		current = map[string]any{}
		meta["annotations"] = current
	}
	for key, value := range set {
		old, present := current[key]
		if !present {
			current[key] = value
			changed = true
			continue
		}
		if old != value {
			return false, fmt.Errorf("carries %s=%v, -annotate sets %q", key, old, value)
		}
	}
	return changed, nil
}

// rewrite returns the document with the second parent and the annotations of extra added, or the document unchanged
// when it is no HTTPRoute that names from and extra has nothing for it.
func rewrite(doc []byte, from, add ref, releaseNamespace string, extra annotations) ([]byte, error) {
	var obj map[string]any
	if err := yaml.Unmarshal(doc, &obj); err != nil {
		return nil, fmt.Errorf("parse document: %w", err)
	}
	apiVersion, _ := obj["apiVersion"].(string)
	if obj["kind"] != "HTTPRoute" || !strings.HasPrefix(apiVersion, gatewayGroup+"/") {
		return doc, nil
	}
	meta, _ := obj["metadata"].(map[string]any)
	namespace, _ := meta["namespace"].(string)
	if namespace == "" {
		namespace = releaseNamespace
	}
	current, _ := meta["annotations"].(map[string]any)
	only, _ := current[onlyAnnotation].(string)
	switch only {
	case "", "primary", "secondary":
	default:
		return nil, fmt.Errorf("HTTPRoute %s/%s: %s is %q, want primary or secondary", namespace, meta["name"], onlyAnnotation, only)
	}
	name, _ := meta["name"].(string)
	annotated, err := annotate(meta, extra[ref{namespace, name}])
	if err != nil {
		return nil, fmt.Errorf("HTTPRoute %s/%s: %w", namespace, name, err)
	}
	moved := false
	if only != "primary" {
		spec, _ := obj["spec"].(map[string]any)
		parents, _ := spec["parentRefs"].([]any)
		updated, changed, err := addParents(parents, from, add, namespace, only == "secondary")
		if err != nil {
			return nil, fmt.Errorf("HTTPRoute %s/%s: %w", namespace, name, err)
		}
		if changed {
			spec["parentRefs"] = updated
			moved = true
		}
	}
	if !annotated && !moved {
		return doc, nil
	}
	out, err := yaml.Marshal(obj)
	if err != nil {
		return nil, fmt.Errorf("encode HTTPRoute %s/%s: %w", namespace, meta["name"], err)
	}
	return out, nil
}

// run post-renders the manifests of in to out.
func run(in io.Reader, out io.Writer, from, add ref, releaseNamespace string, extra annotations) error {
	stream, err := io.ReadAll(in)
	if err != nil {
		return fmt.Errorf("read the manifests: %w", err)
	}
	docs := splitDocuments(stream)
	for i, doc := range docs {
		if docs[i], err = rewrite(doc, from, add, releaseNamespace, extra); err != nil {
			return fmt.Errorf("document %d: %w", i+1, err)
		}
	}
	var buf bytes.Buffer
	for i, doc := range docs {
		if i > 0 {
			buf.WriteString("---\n")
		}
		buf.Write(doc)
		if len(doc) > 0 && !bytes.HasSuffix(doc, []byte("\n")) {
			buf.WriteString("\n")
		}
	}
	if _, err := out.Write(buf.Bytes()); err != nil {
		return fmt.Errorf("write the manifests: %w", err)
	}
	return nil
}

func main() {
	gateway := flag.String("gateway", "", "the Gateway whose routes get the second parent, <namespace>/<name>")
	add := flag.String("add", "", "the second Gateway, <namespace>/<name>")
	namespace := flag.String("namespace", "", "the release namespace, for a route without one")
	extra := annotations{}
	flag.Var(extra, "annotate", "an annotation for one HTTPRoute, <namespace>/<name>:<key>=<value>; repeatable")
	flag.Parse()
	from, errFrom := parseRef("gateway", *gateway)
	to, errTo := parseRef("add", *add)
	if err := errors.Join(errFrom, errTo); err != nil {
		fmt.Fprintln(os.Stderr, "route-parents:", err)
		os.Exit(2)
	}
	if err := run(os.Stdin, os.Stdout, from, to, *namespace, extra); err != nil {
		fmt.Fprintln(os.Stderr, "route-parents:", err)
		os.Exit(1)
	}
}
