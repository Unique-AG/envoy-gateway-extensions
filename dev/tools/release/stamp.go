package main

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"
)

// digestPattern is an image digest as the registries print it.
var digestPattern = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)

// stampInput says what the packaged copies of the charts carry.
type stampInput struct {
	src, out   string
	version    string
	imageChart string
	repository string
	digest     string
}

// stamp copies every chart folder of in.src (a folder with a Chart.yaml) to in.out and writes the version into the
// copies: version and appVersion of every chart, the version of every dependency on a sibling chart (file://../name),
// and the image tag, digest and optionally repository of in.imageChart. The committed charts stay as they are. The
// packed dependencies and the lock file of a copy are dropped, so the copy resolves its dependencies anew.
func stamp(in stampInput) ([]string, error) {
	if err := validVersion(in.version); err != nil {
		return nil, err
	}
	if !digestPattern.MatchString(in.digest) {
		return nil, fmt.Errorf("image digest %q is not sha256:<64 hex digits>", in.digest)
	}
	entries, err := os.ReadDir(in.src)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", in.src, err)
	}
	var charts []string
	for _, e := range entries {
		if _, err := os.Stat(filepath.Join(in.src, e.Name(), "Chart.yaml")); e.IsDir() && err == nil {
			charts = append(charts, e.Name())
		}
	}
	if len(charts) == 0 {
		return nil, fmt.Errorf("%s holds no chart", in.src)
	}
	if err := os.RemoveAll(in.out); err != nil {
		return nil, fmt.Errorf("clear %s: %w", in.out, err)
	}
	imageStamped := false
	for _, name := range charts {
		dst := filepath.Join(in.out, name)
		if err := os.CopyFS(dst, os.DirFS(filepath.Join(in.src, name))); err != nil {
			return nil, fmt.Errorf("copy the chart %s: %w", name, err)
		}
		for _, generated := range []string{"charts", "Chart.lock"} {
			if err := os.RemoveAll(filepath.Join(dst, generated)); err != nil {
				return nil, fmt.Errorf("drop %s of the chart %s: %w", generated, name, err)
			}
		}
		if err := editYAML(filepath.Join(dst, "Chart.yaml"), func(doc *yaml.Node) error {
			return stampChart(doc, in.version, charts)
		}); err != nil {
			return nil, err
		}
		if name == in.imageChart {
			imageStamped = true
			if err := editYAML(filepath.Join(dst, "values.yaml"), func(doc *yaml.Node) error {
				return stampImage(doc, in)
			}); err != nil {
				return nil, err
			}
		}
	}
	if !imageStamped {
		return nil, fmt.Errorf("no chart %s in %s to carry the image", in.imageChart, in.src)
	}
	return charts, nil
}

// stampChart sets version and appVersion, and the version of every dependency on one of the sibling charts.
func stampChart(doc *yaml.Node, version string, siblings []string) error {
	for _, key := range []string{"version", "appVersion"} {
		if err := setScalar(doc, version, key); err != nil {
			return err
		}
	}
	deps := lookup(doc, "dependencies")
	if deps == nil {
		return nil
	}
	for _, dep := range deps.Content {
		repo := lookup(dep, "repository")
		name := lookup(dep, "name")
		if repo == nil || name == nil || !strings.HasPrefix(repo.Value, "file://") {
			continue
		}
		if filepath.Base(strings.TrimPrefix(repo.Value, "file://")) != name.Value || !slices.Contains(siblings, name.Value) {
			continue
		}
		if err := setScalar(dep, version, "version"); err != nil {
			return fmt.Errorf("dependency %s: %w", name.Value, err)
		}
	}
	return nil
}

// stampImage pins the image by digest and keeps the tag as the version for readers.
func stampImage(doc *yaml.Node, in stampInput) error {
	if err := setScalar(doc, in.version, "image", "tag"); err != nil {
		return err
	}
	if err := setScalar(doc, in.digest, "image", "digest"); err != nil {
		return err
	}
	if in.repository != "" {
		return setScalar(doc, in.repository, "image", "repository")
	}
	return nil
}

// editYAML rewrites a YAML file through its node tree, which keeps the comments.
func editYAML(path string, edit func(doc *yaml.Node) error) error {
	data, err := os.ReadFile(path) //nolint:gosec // G304: a file of the stamped copy, which stamp wrote itself.
	if err != nil {
		return fmt.Errorf("read %s: %w", path, err)
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return fmt.Errorf("parse %s: %w", path, err)
	}
	if len(doc.Content) != 1 {
		return fmt.Errorf("%s holds no YAML document", path)
	}
	if err := edit(doc.Content[0]); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	var b bytes.Buffer
	enc := yaml.NewEncoder(&b)
	enc.SetIndent(2)
	if err := enc.Encode(&doc); err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	if err := enc.Close(); err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	if err := os.WriteFile(path, b.Bytes(), 0o644); err != nil { //nolint:gosec // G306: chart files are not secret.
		return fmt.Errorf("write %s: %w", path, err)
	}
	return nil
}

// setScalar sets the string value at a path of mapping keys, which must exist.
func setScalar(node *yaml.Node, value string, keys ...string) error {
	for _, k := range keys {
		next := lookup(node, k)
		if next == nil {
			return fmt.Errorf("no key %s", strings.Join(keys, "."))
		}
		node = next
	}
	if node.Kind != yaml.ScalarNode {
		return fmt.Errorf("%s is no scalar", strings.Join(keys, "."))
	}
	node.Value, node.Tag, node.Style = value, "!!str", 0
	return nil
}

// lookup returns the value of key in a mapping node, or nil.
func lookup(node *yaml.Node, key string) *yaml.Node {
	if node == nil || node.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(node.Content); i += 2 {
		if node.Content[i].Value == key {
			return node.Content[i+1]
		}
	}
	return nil
}
