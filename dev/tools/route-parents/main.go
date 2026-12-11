// Command route-parents is a Helm post-renderer: it gives every HTTPRoute that names one Gateway (the primary) as a parent
// the same parent reference to a second Gateway (the secondary), so the routes of every release are served by both
// gateways of a combined gateway module while they stay in the releases that own them. A route that only one gateway
// understands says so with the annotation onlyAnnotation: primary keeps it as it is, secondary moves its parent
// references to the secondary. Every other document passes through unchanged. Helm runs it as the postrenderer plugin of
// plugin.yaml in this folder (make sandbox/route-parents installs it under .tools/).
// Usage: route-parents -gateway <namespace/name> -add <namespace/name> -namespace <release namespace> < manifests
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

// rewrite returns the document with the second parent added, or the document unchanged when it is no HTTPRoute that
// names from.
func rewrite(doc []byte, from, add ref, releaseNamespace string) ([]byte, error) {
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
	annotations, _ := meta["annotations"].(map[string]any)
	only, _ := annotations[onlyAnnotation].(string)
	switch only {
	case "":
	case "primary":
		return doc, nil
	case "secondary":
	default:
		return nil, fmt.Errorf("HTTPRoute %s/%s: %s is %q, want primary or secondary", namespace, meta["name"], onlyAnnotation, only)
	}
	spec, _ := obj["spec"].(map[string]any)
	parents, _ := spec["parentRefs"].([]any)
	updated, changed, err := addParents(parents, from, add, namespace, only == "secondary")
	if err != nil {
		return nil, fmt.Errorf("HTTPRoute %s/%s: %w", namespace, meta["name"], err)
	}
	if !changed {
		return doc, nil
	}
	spec["parentRefs"] = updated
	out, err := yaml.Marshal(obj)
	if err != nil {
		return nil, fmt.Errorf("encode HTTPRoute %s/%s: %w", namespace, meta["name"], err)
	}
	return out, nil
}

// run post-renders the manifests of in to out.
func run(in io.Reader, out io.Writer, from, add ref, releaseNamespace string) error {
	stream, err := io.ReadAll(in)
	if err != nil {
		return fmt.Errorf("read the manifests: %w", err)
	}
	docs := splitDocuments(stream)
	for i, doc := range docs {
		if docs[i], err = rewrite(doc, from, add, releaseNamespace); err != nil {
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
	flag.Parse()
	from, errFrom := parseRef("gateway", *gateway)
	to, errTo := parseRef("add", *add)
	if err := errors.Join(errFrom, errTo); err != nil {
		fmt.Fprintln(os.Stderr, "route-parents:", err)
		os.Exit(2)
	}
	if err := run(os.Stdin, os.Stdout, from, to, *namespace); err != nil {
		fmt.Fprintln(os.Stderr, "route-parents:", err)
		os.Exit(1)
	}
}
