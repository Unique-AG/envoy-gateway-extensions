package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// The tests run this binary as the fake tilt and helm (the first argument tells them apart), so run is tested end to
// end without either tool.
const fakeTools = "RENDER_PLAN_FAKE"

func TestMain(m *testing.M) {
	if os.Getenv(fakeTools) != "" {
		if len(os.Args) > 1 && os.Args[1] == "alpha" {
			fakeTilt()
		} else {
			os.Stdout.WriteString("helm " + strings.Join(os.Args[1:], " ") + "\n")
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// fakeTilt writes a plan of two releases to --render-plan and reports them on stdout as tilt does: "a" is the same in
// every mode, "b" differs by mode. FAKE_DROP leaves "a" out of the plan.
func fakeTilt() {
	var planFile string
	for _, a := range os.Args {
		if v, ok := strings.CutPrefix(a, "--render-plan="); ok {
			planFile = v
		}
	}
	mode := os.Getenv("INGRESS_MODE")
	plan := []release{
		{Name: "a", Namespace: "ns", Chart: "chart-a", Repo: "https://repo.example.test", Args: []string{"--version=1"}},
		{Name: "b", Namespace: "ns", Chart: "dir/b", Local: true, Image: "img", Args: []string{"--set=mode=" + mode}},
	}
	if os.Getenv("FAKE_DROP") != "" {
		plan = plan[1:]
	}
	data, _ := json.Marshal(plan)
	//nolint:gosec // G703: planFile is the path tilt is asked to write, in the test's temporary directory.
	_ = os.WriteFile(planFile, data, 0o600)
	os.Stdout.WriteString(`{"Manifests":[` +
		`{"DeployTarget":{"applyCmd":{"env":["CHART=x","NAMESPACE=ns","RELEASE_NAME=a"]}}},` +
		`{"DeployTarget":{"applyCmd":{"env":["NAMESPACE=ns","RELEASE_NAME=b"]}}},` +
		`{"DeployTarget":{"applyCmd":{"env":["TILT_IMAGE_COUNT=0"]}}}]}`)
}

func TestTiltReleases(t *testing.T) {
	t.Parallel()
	raw := `{"Manifests":[{"DeployTarget":{"applyCmd":{"env":["NAMESPACE=system","RELEASE_NAME=kong"]}}},` +
		`{"DeployTarget":{"applyCmd":{"env":["NAMESPACE=apps","RELEASE_NAME=web"]}}},{"DeployTarget":{}}]}`
	got, err := tiltReleases([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"apps/web", "system/kong"}; !slices.Equal(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	if _, err := tiltReleases([]byte("not json")); err == nil {
		t.Fatal("want an error for output that is not JSON")
	}
}

func TestCheckPlan(t *testing.T) {
	t.Parallel()
	kong := release{Name: "kong", Namespace: "system"}
	tests := []struct {
		name string
		plan []release
		tilt []string
		want string
	}{
		{"same releases", []release{kong}, []string{"system/kong"}, ""},
		{"release missing from the plan", []release{kong}, []string{"system/kong", "apps/web"}, "apps/web is installed by Tilt but missing"},
		{"release Tilt does not install", []release{kong}, []string{}, "system/kong is in the render plan but Tilt does not install it"},
		{"empty plan", nil, nil, "the render plan is empty"},
		{"same name in another namespace", []release{kong}, []string{"other/kong"}, "other/kong is installed by Tilt but missing"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			err := checkPlan(tt.plan, tt.tilt)
			switch {
			case tt.want == "" && err != nil:
				t.Fatalf("unexpected error: %v", err)
			case tt.want != "" && (err == nil || !strings.Contains(err.Error(), tt.want)):
				t.Fatalf("got %v, want an error containing %q", err, tt.want)
			}
		})
	}
}

func TestHelmArgs(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		r    release
		want string
	}{
		{
			"repository chart",
			release{Name: "kong", Namespace: "system", Chart: "ingress", Repo: "https://charts.example.test", Args: []string{"--version=1", "--set=a=b"}},
			"template kong ingress --repo https://charts.example.test --namespace system --version=1 --set=a=b --api-versions x/v1 --api-versions y/v2",
		},
		{
			"local chart with an image",
			release{Name: "mock", Namespace: "apps", Chart: "workloads/mock", Image: "mock-services", Args: []string{"--set=domain=d"}},
			"template mock workloads/mock --namespace apps --set=domain=d --set=image.repository=mock-services --api-versions x/v1 --api-versions y/v2",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := strings.Join(helmArgs(tt.r, []string{"x/v1", "y/v2"}), " "); got != tt.want {
				t.Fatalf("got %q, want %q", got, tt.want)
			}
		})
	}
}

func TestFileName(t *testing.T) {
	t.Parallel()
	local := release{Name: "base", Local: true}
	remote := release{Name: "kong"}
	one := []variant{{local, combo{"cilium", "kong", "mock", "nodeport"}}}
	if got := fileName(one[0], one); got != "local-base.yaml" {
		t.Fatalf("got %q", got)
	}
	byMode := []variant{{remote, combo{"cilium", "kong", "mock", "nodeport"}}, {remote, combo{"cilium", "kong", "mock", "cilium-l2"}}}
	if got := fileName(byMode[1], byMode); got != "upstream-kong-cilium-l2.yaml" {
		t.Fatalf("got %q", got)
	}
	byGateway := []variant{{remote, combo{"cilium", "kong", "mock", "nodeport"}}, {remote, combo{"cilium", "other", "mock", "cilium-l2"}}}
	if got := fileName(byGateway[1], byGateway); got != "upstream-kong-other-cilium-l2.yaml" {
		t.Fatalf("got %q", got)
	}
	byIdP := []variant{{local, combo{"cilium", "kong", "mock", "nodeport"}}, {local, combo{"cilium", "kong", "zitadel", "nodeport"}}}
	if got := fileName(byIdP[1], byIdP); got != "local-base-zitadel.yaml" {
		t.Fatalf("got %q", got)
	}
}

func TestVariants(t *testing.T) {
	t.Parallel()
	a := release{Name: "a", Args: []string{"1"}}
	b1 := release{Name: "b", Args: []string{"nodeport"}}
	b2 := release{Name: "b", Args: []string{"cilium-l2"}}
	c1, c2 := combo{"c", "g", "i", "nodeport"}, combo{"c", "g", "i", "cilium-l2"}
	got := variants(map[combo][]release{c1: {a, b1}, c2: {a, b2}}, []combo{c1, c2})
	if len(got["a"]) != 1 || len(got["b"]) != 2 {
		t.Fatalf("got %d variants of a and %d of b, want 1 and 2", len(got["a"]), len(got["b"]))
	}
	if got["b"][1].first != c2 {
		t.Fatalf("the second variant of b first appears in %v, want %v", got["b"][1].first, c2)
	}
}

func fakeConfig(t *testing.T) config {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return config{
		tilt: exe, helm: exe, tiltfile: "Tiltfile", out: filepath.Join(t.TempDir(), "out"),
		cnis: []string{"c"}, gateways: []string{"g"}, idps: []string{"i"}, modes: []string{"nodeport", "cilium-l2"}, apiVersions: []string{"x/v1"},
	}
}

func TestRunRendersEveryVariantOnce(t *testing.T) {
	t.Setenv(fakeTools, "1")
	cfg := fakeConfig(t)
	if err := run(context.Background(), cfg); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(cfg.out)
	if err != nil {
		t.Fatal(err)
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		names = append(names, e.Name())
	}
	want := []string{"local-b-cilium-l2.yaml", "local-b-nodeport.yaml", "upstream-a.yaml"}
	if !slices.Equal(names, want) {
		t.Fatalf("got %v, want %v", names, want)
	}
	data, err := os.ReadFile(filepath.Join(cfg.out, "upstream-a.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if want := "template a chart-a --repo https://repo.example.test --namespace ns --version=1 --api-versions x/v1"; !strings.Contains(string(data), want) {
		t.Fatalf("got %q, want it to contain %q", data, want)
	}
}

func TestRunFailsOnAReleaseMissingFromThePlan(t *testing.T) {
	t.Setenv(fakeTools, "1")
	t.Setenv("FAKE_DROP", "1")
	cfg := fakeConfig(t)
	err := run(context.Background(), cfg)
	if err == nil || !strings.Contains(err.Error(), "ns/a is installed by Tilt but missing from the render plan") {
		t.Fatalf("got %v, want the missing release named", err)
	}
}
