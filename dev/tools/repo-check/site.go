package main

import (
	"bytes"
	"fmt"
	"os"
	"path"
	"strings"

	"github.com/Unique-AG/envoy-gateway-extensions/dev/tools/internal/markdown"
	"github.com/Unique-AG/envoy-gateway-extensions/dev/tools/internal/sitemanifest"
)

// siteFiles lets the manifest ask the repository what exists. The Markdown of the Hugo overlay is template text of
// the site, not documentation.
type siteFiles struct{ r *repo }

func (s siteFiles) Exists(name string) bool { return s.r.exists(name) }

func (s siteFiles) DocsMarkdown() []string {
	var out []string
	for _, n := range s.r.files {
		if strings.HasPrefix(n, "docs/") && path.Ext(n) == ".md" && !strings.HasPrefix(n, "docs/hugo/") {
			out = append(out, n)
		}
	}
	return out
}

// loadSite reads the manifest, or reports that the repository has none.
func loadSite(r *repo) (m sitemanifest.Manifest, found []finding, ok bool, err error) {
	if !r.file[sitemanifest.File] {
		return m, nil, false, nil
	}
	data, err := r.read(sitemanifest.File)
	if err != nil {
		return m, nil, false, err
	}
	if m, err = sitemanifest.Parse(data); err != nil {
		return m, []finding{{sitemanifest.File, 0, "R17", err.Error()}}, false, nil //nolint:nilerr // reported as a finding.
	}
	for _, p := range m.Validate(siteFiles{r}) {
		found = append(found, finding{sitemanifest.File, 0, "R17", p})
	}
	return m, found, len(found) == 0, nil
}

// renderSiteIndex returns docs/README.md with the tables of the manifest between its markers.
func renderSiteIndex(r *repo, m sitemanifest.Manifest) ([]byte, error) {
	title := func(page string) (string, error) {
		data, err := r.read(page)
		if err != nil {
			return "", err
		}
		t, _, ok := markdown.Title(data)
		if !ok {
			return "", fmt.Errorf("%s has no level-1 heading, which is its title on the site", page)
		}
		return t, nil
	}
	tables, err := m.RenderIndex(title)
	if err != nil {
		return nil, fmt.Errorf("render the site index: %w", err)
	}
	doc, err := r.read(sitemanifest.Index)
	if err != nil {
		return nil, err
	}
	out, err := sitemanifest.ReplaceIndex(doc, tables)
	if err != nil {
		return nil, fmt.Errorf("update the site index: %w", err)
	}
	return out, nil
}

// checkSiteManifest is R17: docs/site.yaml lists every page of the documentation site, the files exist, every page
// has an audience, a kind and a heading for its title, and the tables of docs/README.md between the site-index
// markers equal what the manifest renders (make policy/pins writes them).
func checkSiteManifest(r *repo) ([]finding, error) {
	m, found, ok, err := loadSite(r)
	if err != nil || !ok {
		return found, err
	}
	want, err := renderSiteIndex(r, m)
	if err != nil {
		return append(found, finding{sitemanifest.Index, 0, "R17", err.Error()}), nil //nolint:nilerr // reported as a finding.
	}
	have, err := r.read(sitemanifest.Index)
	if err != nil {
		return nil, err
	}
	if !bytes.Equal(have, want) {
		found = append(found, finding{sitemanifest.Index, 0, "R17", "the site index is stale: run make policy/pins"})
	}
	return found, nil
}

func writeSiteIndex(r *repo) error {
	m, found, ok, err := loadSite(r)
	if err != nil {
		return err
	}
	if !r.file[sitemanifest.File] {
		return nil
	}
	if !ok {
		return fmt.Errorf("%s", found[0])
	}
	out, err := renderSiteIndex(r, m)
	if err != nil {
		return err
	}
	if err := r.root.WriteFile(sitemanifest.Index, out, 0o644); err != nil {
		return fmt.Errorf("write %s: %w", sitemanifest.Index, err)
	}
	fmt.Fprintln(os.Stdout, "repo-check: wrote", sitemanifest.Index)
	return nil
}
