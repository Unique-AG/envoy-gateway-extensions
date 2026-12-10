// Command render-plan renders every Helm release the sandbox Tiltfile installs, with the values Tilt passes, into one
// YAML file per release. It evaluates the Tiltfile offline (tilt alpha tiltfile-result in render-plan mode, where
// release() writes its releases to a plan file) for every combination of CNI module, gateway module, identity provider module and ingress mode,
// so the static checks cover what the sandbox installs and no second list of releases exists. The plan is checked
// against the releases Tilt itself reports: a release that Tilt installs and the plan lacks fails the run.
// Usage: go run ./render-plan -tilt <tilt> -helm <helm> -tiltfile <Tiltfile> -out <dir> -cni <a,b> -gateway <a,b>
// -idp <a,b> -modes <a,b> [-api-versions <a,b>]; the paths are absolute or relative to the working directory.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
)

// release is one entry of the plan file; the keys are those of release() in dev/sandbox/lib/resources.star.
type release struct {
	Name      string   `json:"name"`
	Namespace string   `json:"namespace"`
	Chart     string   `json:"chart"`
	Repo      string   `json:"repo"`
	Local     bool     `json:"local"`
	Image     string   `json:"image"`
	Args      []string `json:"args"`
}

// combo is one evaluation of the Tiltfile.
type combo struct {
	cni, gateway, idp, mode string
}

// variant is one distinct release content, and the first combination that produced it.
type variant struct {
	release release
	first   combo
}

type config struct {
	tilt, helm, tiltfile, out   string
	cnis, gateways, idps, modes []string
	apiVersions                 []string
}

// tiltResult is the part of the output of tilt alpha tiltfile-result that names the Helm releases: the helm_resource
// extension passes them to its apply command as the environment variables RELEASE_NAME and NAMESPACE.
type tiltResult struct {
	Manifests []struct {
		DeployTarget struct {
			ApplyCmd struct {
				Env []string `json:"env"`
			} `json:"applyCmd"`
		} `json:"DeployTarget"`
	} `json:"Manifests"`
}

// tiltReleases returns the namespace/name of every Helm release Tilt reports, sorted.
func tiltReleases(raw []byte) ([]string, error) {
	var result tiltResult
	if err := json.Unmarshal(raw, &result); err != nil {
		return nil, fmt.Errorf("parse the Tiltfile result: %w", err)
	}
	var keys []string
	for _, m := range result.Manifests {
		var name, namespace string
		for _, e := range m.DeployTarget.ApplyCmd.Env {
			if v, ok := strings.CutPrefix(e, "RELEASE_NAME="); ok {
				name = v
			}
			if v, ok := strings.CutPrefix(e, "NAMESPACE="); ok {
				namespace = v
			}
		}
		if name != "" {
			keys = append(keys, namespace+"/"+name)
		}
	}
	slices.Sort(keys)
	return keys, nil
}

// checkPlan fails unless the plan holds exactly the releases Tilt reports, so a release installed without release()
// (or a stale plan) cannot slip past the static checks.
func checkPlan(plan []release, tilt []string) error {
	have := make([]string, 0, len(plan))
	for _, r := range plan {
		have = append(have, r.Namespace+"/"+r.Name)
	}
	slices.Sort(have)
	var problems []string
	for _, k := range tilt {
		if !slices.Contains(have, k) {
			problems = append(problems, k+" is installed by Tilt but missing from the render plan")
		}
	}
	for _, k := range have {
		if !slices.Contains(tilt, k) {
			problems = append(problems, k+" is in the render plan but Tilt does not install it")
		}
	}
	if len(plan) == 0 {
		problems = append(problems, "the render plan is empty")
	}
	if len(problems) > 0 {
		return errors.New(strings.Join(problems, "; "))
	}
	return nil
}

// helmArgs is the helm template command line of a release, run from the directory of the Tiltfile (the paths of the
// plan are relative to it). The image of a release that Tilt builds is rendered untagged, as the chart defaults.
func helmArgs(r release, apiVersions []string) []string {
	args := []string{"template", r.Name, r.Chart}
	if r.Repo != "" {
		args = append(args, "--repo", r.Repo)
	}
	args = append(args, "--namespace", r.Namespace)
	args = append(args, r.Args...)
	if r.Image != "" {
		args = append(args, "--set=image.repository="+r.Image)
	}
	for _, v := range apiVersions {
		args = append(args, "--api-versions", v)
	}
	return args
}

// planFor evaluates the Tiltfile for one combination and returns its plan, checked against Tilt's own releases.
func planFor(ctx context.Context, cfg config, c combo, dir string) ([]release, error) {
	planFile := filepath.Join(dir, fmt.Sprintf("%s-%s-%s-%s.json", c.cni, c.gateway, c.idp, c.mode))
	//nolint:gosec // G204: the tool paths and flags are the arguments of this program, no shell runs.
	cmd := exec.CommandContext(ctx, cfg.tilt, "alpha", "tiltfile-result", "--file", cfg.tiltfile, "--",
		"--cni="+c.cni, "--gateway="+c.gateway, "--idp="+c.idp, "--depth=off", "--render-plan="+planFile)
	cmd.Env = append(os.Environ(), "INGRESS_MODE="+c.mode)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("evaluate the Tiltfile for %s: %w\n%s", c, err, stderr.String())
	}
	//nolint:gosec // G304: planFile is in a temporary directory this program created.
	raw, err := os.ReadFile(planFile)
	if err != nil {
		return nil, fmt.Errorf("read the render plan of %s: %w", c, err)
	}
	var plan []release
	if err := json.Unmarshal(raw, &plan); err != nil {
		return nil, fmt.Errorf("parse the render plan of %s: %w", c, err)
	}
	tilt, err := tiltReleases(stdout.Bytes())
	if err != nil {
		return nil, err
	}
	if err := checkPlan(plan, tilt); err != nil {
		return nil, fmt.Errorf("%s: %w", c, err)
	}
	return plan, nil
}

func (c combo) String() string {
	return fmt.Sprintf("cni %s, gateway %s, idp %s, mode %s", c.cni, c.gateway, c.idp, c.mode)
}

// variants groups the releases of every combination by name; a release that is the same in two combinations is one
// variant, rendered once.
func variants(plans map[combo][]release, order []combo) map[string][]variant {
	byName := map[string][]variant{}
	for _, c := range order {
		for _, r := range plans[c] {
			seen := slices.ContainsFunc(byName[r.Name], func(v variant) bool { return sameRelease(v.release, r) })
			if !seen {
				byName[r.Name] = append(byName[r.Name], variant{r, c})
			}
		}
	}
	return byName
}

func sameRelease(a, b release) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return bytes.Equal(x, y)
}

// fileName is the output of a variant: local-<name>.yaml for a chart of the repository, upstream-<name>.yaml for any
// other. When a name has several variants, the label names what differs between their first combinations, so the
// files of kong are upstream-kong-nodeport.yaml and upstream-kong-cilium-l2.yaml.
func fileName(v variant, all []variant) string {
	prefix := "upstream"
	if v.release.Local {
		prefix = "local"
	}
	name := prefix + "-" + v.release.Name
	if len(all) > 1 {
		var parts []string
		differs := func(get func(combo) string) bool {
			return slices.ContainsFunc(all, func(o variant) bool { return get(o.first) != get(all[0].first) })
		}
		if differs(func(c combo) string { return c.cni }) {
			parts = append(parts, v.first.cni)
		}
		if differs(func(c combo) string { return c.gateway }) {
			parts = append(parts, v.first.gateway)
		}
		if differs(func(c combo) string { return c.idp }) {
			parts = append(parts, v.first.idp)
		}
		if differs(func(c combo) string { return c.mode }) {
			parts = append(parts, v.first.mode)
		}
		name += "-" + strings.Join(parts, "-")
	}
	return name + ".yaml"
}

// render runs helm template for the variant in dir (the directory of the Tiltfile) and writes the manifests to out.
func render(ctx context.Context, cfg config, dir, out string, r release) error {
	//nolint:gosec // G204: the helm path and flags are the arguments of this program, no shell runs.
	cmd := exec.CommandContext(ctx, cfg.helm, helmArgs(r, cfg.apiVersions)...)
	cmd.Dir = dir
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("render release %s: %w\n%s", r.Name, err, stderr.String())
	}
	if err := os.WriteFile(out, stdout.Bytes(), 0o600); err != nil {
		return fmt.Errorf("write %s: %w", out, err)
	}
	return nil
}

func run(ctx context.Context, cfg config) error {
	tiltfile, err := filepath.Abs(cfg.tiltfile)
	if err != nil {
		return fmt.Errorf("resolve %s: %w", cfg.tiltfile, err)
	}
	cfg.tiltfile = tiltfile
	tmp, err := os.MkdirTemp("", "render-plan-")
	if err != nil {
		return fmt.Errorf("create a temporary directory: %w", err)
	}
	defer os.RemoveAll(tmp)
	if err := os.MkdirAll(cfg.out, 0o750); err != nil {
		return fmt.Errorf("create %s: %w", cfg.out, err)
	}

	plans := map[combo][]release{}
	order := combos(cfg)
	for _, c := range order {
		plan, err := planFor(ctx, cfg, c, tmp)
		if err != nil {
			return err
		}
		plans[c] = plan
	}
	byName := variants(plans, order)
	names := make([]string, 0, len(byName))
	for name := range byName {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		for _, v := range byName[name] {
			if err := render(ctx, cfg, filepath.Dir(cfg.tiltfile), filepath.Join(cfg.out, fileName(v, byName[name])), v.release); err != nil {
				return err
			}
		}
	}
	return nil
}

// combos lists every combination of the modules and modes of cfg, in a fixed order.
func combos(cfg config) []combo {
	out := make([]combo, 0, len(cfg.cnis)*len(cfg.gateways)*len(cfg.idps)*len(cfg.modes))
	for _, cni := range cfg.cnis {
		for _, gateway := range cfg.gateways {
			for _, idp := range cfg.idps {
				for _, mode := range cfg.modes {
					out = append(out, combo{cni, gateway, idp, mode})
				}
			}
		}
	}
	return out
}

func splitList(s string) []string {
	var out []string
	for _, item := range strings.Split(s, ",") {
		if item = strings.TrimSpace(item); item != "" {
			out = append(out, item)
		}
	}
	return out
}

func main() {
	cfg := config{}
	var cnis, gateways, idps, modes, apis string
	flag.StringVar(&cfg.tilt, "tilt", "tilt", "the tilt binary")
	flag.StringVar(&cfg.helm, "helm", "helm", "the helm binary")
	flag.StringVar(&cfg.tiltfile, "tiltfile", "", "the sandbox Tiltfile")
	flag.StringVar(&cfg.out, "out", "", "the directory the rendered manifests go to")
	flag.StringVar(&cnis, "cni", "", "CNI modules, comma-separated")
	flag.StringVar(&gateways, "gateway", "", "gateway modules, comma-separated")
	flag.StringVar(&idps, "idp", "", "identity provider modules, comma-separated")
	flag.StringVar(&modes, "modes", "", "ingress modes, comma-separated")
	flag.StringVar(&apis, "api-versions", "", "API versions the cluster serves when the charts are installed, comma-separated")
	flag.Parse()
	cfg.cnis, cfg.gateways, cfg.idps, cfg.modes = splitList(cnis), splitList(gateways), splitList(idps), splitList(modes)
	cfg.apiVersions = splitList(apis)
	if cfg.tiltfile == "" || cfg.out == "" || len(cfg.cnis) == 0 || len(cfg.gateways) == 0 || len(cfg.idps) == 0 || len(cfg.modes) == 0 {
		fmt.Fprintln(os.Stderr, "usage: render-plan -tilt <tilt> -helm <helm> -tiltfile <Tiltfile> -out <dir> -cni <a,b> -gateway <a,b> -idp <a,b> -modes <a,b> [-api-versions <a,b>]")
		os.Exit(2)
	}
	if err := run(context.Background(), cfg); err != nil {
		fmt.Fprintln(os.Stderr, "render-plan:", err)
		os.Exit(1)
	}
}
