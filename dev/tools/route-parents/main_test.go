package main

import (
	"bytes"
	_ "embed"
	"strings"
	"testing"

	"sigs.k8s.io/yaml"
)

var (
	primary   = ref{"system", "old-gateway"}
	secondary = ref{"system", "new-gateway"}
)

// Fixtures live in testdata so their YAML indentation follows the YAML style, not the Go one.
var (
	//go:embed testdata/route.yaml
	routeWithPrimary string
	//go:embed testdata/configmap.yaml
	configMap string
	//go:embed testdata/route-no-namespace.yaml
	routeNoNamespace string
	//go:embed testdata/route-no-namespace-elsewhere.yaml
	routeNoNamespaceElsewhere string
	//go:embed testdata/route-two-listeners.yaml
	routeTwoListeners string
)

// parents returns the name/namespace of every parent of the HTTPRoute documents of out, in order.
func parents(t *testing.T, out string) [][]string {
	t.Helper()
	var all [][]string
	for _, doc := range splitDocuments([]byte(out)) {
		var obj struct {
			Kind string `json:"kind"`
			Spec struct {
				ParentRefs []map[string]any `json:"parentRefs"`
			} `json:"spec"`
		}
		if err := yaml.Unmarshal(doc, &obj); err != nil {
			t.Fatalf("output is no YAML: %v\n%s", err, out)
		}
		if obj.Kind != "HTTPRoute" {
			continue
		}
		names := make([]string, 0, len(obj.Spec.ParentRefs))
		for _, p := range obj.Spec.ParentRefs {
			ns, _ := p["namespace"].(string)
			name, _ := p["name"].(string)
			names = append(names, ns+"/"+name)
		}
		all = append(all, names)
	}
	return all
}

func TestRun(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name         string
		in           string
		namespace    string
		wantParents  [][]string
		wantVerbatim []string
	}{
		{
			name:        "route of the first gateway gets the second",
			in:          routeWithPrimary,
			wantParents: [][]string{{"system/old-gateway", "system/new-gateway"}},
		},
		{
			name:         "other documents pass through byte for byte",
			in:           configMap + "---\n" + routeWithPrimary,
			wantParents:  [][]string{{"system/old-gateway", "system/new-gateway"}},
			wantVerbatim: []string{"# a comment that must survive"},
		},
		{
			name:         "route of another gateway is unchanged",
			in:           strings.ReplaceAll(routeWithPrimary, "name: old-gateway", "name: other"),
			wantParents:  [][]string{{"system/other"}},
			wantVerbatim: []string{"postrenderer.helm.sh/postrender-filename: 'chart/templates/routes.yaml'"},
		},
		{
			name: "a route for the primary only stays as it is",
			in: strings.Replace(routeWithPrimary, "  annotations:\n",
				"  annotations:\n    sandbox.unique.test/only-gateway: primary\n", 1),
			wantParents:  [][]string{{"system/old-gateway"}},
			wantVerbatim: []string{"postrenderer.helm.sh/postrender-filename: 'chart/templates/routes.yaml'"},
		},
		{
			name: "a route for the secondary only moves to it",
			in: strings.Replace(routeWithPrimary, "  annotations:\n",
				"  annotations:\n    sandbox.unique.test/only-gateway: secondary\n", 1),
			wantParents: [][]string{{"system/new-gateway"}},
		},
		{
			name: "a route for the secondary only keeps its other parents",
			in: strings.Replace(strings.Replace(routeWithPrimary, "  annotations:\n",
				"  annotations:\n    sandbox.unique.test/only-gateway: secondary\n", 1),
				"  rules:", "    - name: other\n      namespace: system\n  rules:", 1),
			wantParents: [][]string{{"system/new-gateway", "system/other"}},
		},
		{
			name: "a route for the secondary only that names both keeps one reference to it",
			in: strings.Replace(strings.Replace(routeWithPrimary, "  annotations:\n",
				"  annotations:\n    sandbox.unique.test/only-gateway: secondary\n", 1),
				"  rules:", "    - name: new-gateway\n      namespace: system\n  rules:", 1),
			wantParents: [][]string{{"system/new-gateway"}},
		},
		{
			name: "a route for the secondary only that names it first keeps one reference to it",
			in: strings.Replace(strings.Replace(routeWithPrimary, "  annotations:\n",
				"  annotations:\n    sandbox.unique.test/only-gateway: secondary\n", 1),
				"  parentRefs:\n", "  parentRefs:\n    - name: new-gateway\n      namespace: system\n", 1),
			wantParents: [][]string{{"system/new-gateway"}},
		},
		{
			name:        "already a parent of both is unchanged",
			in:          strings.Replace(routeWithPrimary, "  rules:", "    - name: new-gateway\n      namespace: system\n  rules:", 1),
			wantParents: [][]string{{"system/old-gateway", "system/new-gateway"}},
		},
		{
			name:        "a reference without namespace is in the release namespace",
			in:          routeNoNamespace,
			namespace:   "system",
			wantParents: [][]string{{"/old-gateway", "system/new-gateway"}},
		},
		{
			name:        "a reference without namespace elsewhere is another gateway",
			in:          routeNoNamespaceElsewhere,
			namespace:   "idp",
			wantParents: [][]string{{"/old-gateway"}},
		},
		{
			name:        "every listener of the first gateway is copied",
			in:          routeTwoListeners,
			wantParents: [][]string{{"system/old-gateway", "system/old-gateway", "system/new-gateway", "system/new-gateway"}},
		},
		{
			name:        "a GRPCRoute is not touched",
			in:          strings.Replace(routeWithPrimary, "kind: HTTPRoute", "kind: GRPCRoute", 1),
			wantParents: nil,
		},
		{
			name:        "empty input",
			in:          "",
			wantParents: nil,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var out bytes.Buffer
			if err := run(strings.NewReader(tt.in), &out, primary, secondary, tt.namespace, nil); err != nil {
				t.Fatalf("run: %v", err)
			}
			got := parents(t, out.String())
			if len(got) != len(tt.wantParents) {
				t.Fatalf("parents = %v, want %v\n%s", got, tt.wantParents, out.String())
			}
			for i := range got {
				if strings.Join(got[i], ",") != strings.Join(tt.wantParents[i], ",") {
					t.Errorf("route %d parents = %v, want %v", i, got[i], tt.wantParents[i])
				}
			}
			for _, v := range tt.wantVerbatim {
				if !strings.Contains(out.String(), v) {
					t.Errorf("output lost %q:\n%s", v, out.String())
				}
			}
		})
	}
}

func TestRunKeepsTheAddedReferenceFields(t *testing.T) {
	t.Parallel()
	in := strings.Replace(routeWithPrimary, "      namespace: system\n", "      namespace: system\n      sectionName: https-services\n", 1)
	var out bytes.Buffer
	if err := run(strings.NewReader(in), &out, primary, secondary, "", nil); err != nil {
		t.Fatalf("run: %v", err)
	}
	if got := strings.Count(out.String(), "sectionName: https-services"); got != 2 {
		t.Errorf("sectionName appears %d times, want 2 (original and copy):\n%s", got, out.String())
	}
	if !strings.Contains(out.String(), "postrenderer.helm.sh/postrender-filename") {
		t.Errorf("the rewritten route lost Helm's file annotation:\n%s", out.String())
	}
}

func TestRunRejectsBadInput(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name, in, want string
	}{
		{name: "no YAML", in: "kind: [unclosed", want: "document 1"},
		{
			name: "unknown gateway in the annotation",
			in:   strings.Replace(routeWithPrimary, "  annotations:\n", "  annotations:\n    sandbox.unique.test/only-gateway: both\n", 1),
			want: `sandbox.unique.test/only-gateway is "both"`,
		},
		{name: "parent no mapping", in: "apiVersion: gateway.networking.k8s.io/v1\nkind: HTTPRoute\nmetadata: {name: x}\nspec:\n  parentRefs: [plain]\n", want: "parentRefs[0] is not a mapping"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			err := run(strings.NewReader(tt.in), &bytes.Buffer{}, primary, secondary, "apps", nil)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("run = %v, want an error containing %q", err, tt.want)
			}
		})
	}
}

func TestParseRef(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name, value string
		ok          bool
	}{
		{name: "namespaced", value: "system/old-gateway", ok: true},
		{name: "no namespace", value: "old-gateway"},
		{name: "empty name", value: "system/"},
		{name: "two slashes", value: "a/b/c"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if _, err := parseRef("gateway", tt.value); (err == nil) != tt.ok {
				t.Fatalf("parseRef(%q) = %v, want ok %v", tt.value, err, tt.ok)
			}
		})
	}
}

func TestRunAnnotates(t *testing.T) {
	t.Parallel()
	mode := "gateway.envoyproxy.io/unique-auth"
	tests := []struct {
		name, in, want string
		extra          annotations
		wantVerbatim   bool
	}{
		{
			name:  "sets the annotation of the named route next to its own",
			in:    routeWithPrimary,
			extra: annotations{{"apps", "echo"}: {mode: "blocked"}},
			want:  mode + ": blocked",
		},
		{
			name:  "annotates a route for the primary only, whose parents stay",
			in:    strings.Replace(routeWithPrimary, "  annotations:\n", "  annotations:\n    sandbox.unique.test/only-gateway: primary\n", 1),
			extra: annotations{{"apps", "echo"}: {mode: "public"}},
			want:  mode + ": public",
		},
		{
			name:  "annotates a route without annotations",
			in:    strings.Replace(routeWithPrimary, "  annotations:\n    postrenderer.helm.sh/postrender-filename: 'chart/templates/routes.yaml'\n", "", 1),
			extra: annotations{{"apps", "echo"}: {mode: "public"}},
			want:  mode + ": public",
		},
		{
			name:         "leaves a route of another name alone",
			in:           strings.ReplaceAll(routeWithPrimary, "name: old-gateway", "name: other"),
			extra:        annotations{{"apps", "other"}: {mode: "public"}},
			wantVerbatim: true,
		},
		{
			name:         "leaves a route that carries the value already as it is",
			in:           strings.Replace(strings.ReplaceAll(routeWithPrimary, "name: old-gateway", "name: other"), "  annotations:\n", "  annotations:\n    "+mode+": public\n", 1),
			extra:        annotations{{"apps", "echo"}: {mode: "public"}},
			wantVerbatim: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var out bytes.Buffer
			if err := run(strings.NewReader(tt.in), &out, primary, secondary, "", tt.extra); err != nil {
				t.Fatalf("run: %v", err)
			}
			if tt.wantVerbatim {
				if out.String() != tt.in {
					t.Errorf("output changed:\n%s", out.String())
				}
				return
			}
			if !strings.Contains(out.String(), tt.want) || !strings.Contains(out.String(), "postrenderer.helm.sh/postrender-filename") && strings.Contains(tt.in, "postrender-filename") {
				t.Errorf("output lacks %q or the route's own annotation:\n%s", tt.want, out.String())
			}
		})
	}
}

func TestRunRefusesAConflictingAnnotation(t *testing.T) {
	t.Parallel()
	mode := "gateway.envoyproxy.io/unique-auth"
	in := strings.Replace(routeWithPrimary, "  annotations:\n", "  annotations:\n    "+mode+": public\n", 1)
	err := run(strings.NewReader(in), &bytes.Buffer{}, primary, secondary, "", annotations{{"apps", "echo"}: {mode: "blocked"}})
	if err == nil || !strings.Contains(err.Error(), "HTTPRoute apps/echo: carries "+mode+"=public") {
		t.Fatalf("run = %v, want the conflict named", err)
	}
}

func TestAnnotationsSet(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		values []string
		ok     bool
	}{
		{name: "one", values: []string{"apps/echo:gateway.envoyproxy.io/unique-auth=public"}, ok: true},
		{name: "empty value", values: []string{"apps/echo:example.com/key="}, ok: true},
		{name: "same twice", values: []string{"apps/echo:k=v", "apps/echo:k=v"}, ok: true},
		{name: "two values for one key", values: []string{"apps/echo:k=v", "apps/echo:k=w"}},
		{name: "no route", values: []string{"k=v"}},
		{name: "no namespace", values: []string{"echo:k=v"}},
		{name: "no value", values: []string{"apps/echo:k"}},
		{name: "no key", values: []string{"apps/echo:=v"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			a := annotations{}
			var err error
			for _, v := range tt.values {
				if err = a.Set(v); err != nil {
					break
				}
			}
			if (err == nil) != tt.ok {
				t.Fatalf("Set(%v) = %v, want ok %v", tt.values, err, tt.ok)
			}
		})
	}
}
