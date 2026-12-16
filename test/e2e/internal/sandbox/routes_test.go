package sandbox

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"sigs.k8s.io/yaml"
)

func TestTestRouteObject(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		route   TestRoute
		want    string // the expected YAML in testdata/
		wantErr string
	}{
		{
			name: "backend with an annotation",
			route: TestRoute{
				Namespace: "apps", Name: "t1", Host: "t1.wild.example.test", Parent: "system/gw",
				Annotations: map[string]string{"example.com/auth": "public"}, Backend: "echo", BackendPort: 80,
			},
			want: "route-backend.yaml",
		},
		{
			name:  "redirect without annotations",
			route: TestRoute{Namespace: "default", Name: "t2", Host: "t2.wild.example.test", Parent: "system/gw", RedirectHost: "docs.example.com"},
			want:  "route-redirect.yaml",
		},
		{name: "neither backend nor redirect", route: TestRoute{Namespace: "apps", Name: "t3", Parent: "system/gw"}, wantErr: "either a backend or a redirect"},
		{
			name:    "both backend and redirect",
			route:   TestRoute{Namespace: "apps", Name: "t4", Parent: "system/gw", Backend: "echo", RedirectHost: "x"},
			wantErr: "either a backend or a redirect",
		},
		{
			name:  "gRPC backend",
			route: TestRoute{Namespace: "apps", Name: "t6", Host: "t6.wild.example.test", Parent: "system/gw", Backend: "echo", BackendPort: 80, GRPC: true},
			want:  "route-grpc.yaml",
		},
		{
			name:    "gRPC redirect",
			route:   TestRoute{Namespace: "apps", Name: "t7", Parent: "system/gw", Backend: "echo", RedirectHost: "x", GRPC: true},
			wantErr: "needs a backend and no redirect host",
		},
		{name: "parent without namespace", route: TestRoute{Namespace: "apps", Name: "t5", Parent: "gw", Backend: "echo"}, wantErr: "parent"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			obj, err := c.route.Object()
			if c.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), c.wantErr) {
					t.Fatalf("err %v, want %q", err, c.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			got, err := json.Marshal(obj.Object)
			if err != nil {
				t.Fatal(err)
			}
			raw, err := os.ReadFile(filepath.Join("testdata", c.want))
			if err != nil {
				t.Fatal(err)
			}
			// Compared as JSON, so the expected YAML keeps the repository's indentation style.
			want, err := yaml.YAMLToJSON(raw)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(got, want) {
				t.Errorf("got\n%s\nwant\n%s", got, want)
			}
		})
	}
}

func TestAnnotationPatch(t *testing.T) {
	t.Parallel()
	value := "public"
	cases := []struct {
		name, key, want, wantErr string
		value                    *string
	}{
		{name: "set", key: "example.com/auth", value: &value, want: `{"metadata":{"annotations":{"example.com/auth":"public"}}}`},
		{name: "remove", key: "example.com/auth", want: `{"metadata":{"annotations":{"example.com/auth":null}}}`},
		{name: "empty key", wantErr: "empty key"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			got, err := AnnotationPatch(c.key, c.value)
			if c.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), c.wantErr) {
					t.Fatalf("err %v, want %q", err, c.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != c.want {
				t.Errorf("got %s, want %s", got, c.want)
			}
		})
	}
}

func TestWildcardHost(t *testing.T) {
	t.Parallel()
	if got := WildcardHost("example.test", "t50"); got != "t50.wild.example.test" {
		t.Fatalf("got %q", got)
	}
}
