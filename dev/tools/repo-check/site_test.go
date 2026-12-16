package main

import (
	"strings"
	"testing"

	"github.com/Unique-AG/envoy-gateway-extensions/dev/tools/internal/sitemanifest"
)

func siteRepo() map[string]string {
	return map[string]string{
		sitemanifest.File: "version: 1\nnavigation:\n  - {key: start, title: Get started, page: docs/README.md}\npages:\n" +
			"  - {path: docs/README.md, nav: start, audience: contributors, kind: reference, order: 1, summary: Landing}\n" +
			"  - {path: docs/guide.md, nav: start, audience: contributors, kind: how-to, order: 2, summary: Do it}\n",
		sitemanifest.Index: "# Documentation index\n\n" + sitemanifest.IndexBegin + "\n" + sitemanifest.IndexEnd + "\n",
		"docs/README.md":   "# Documentation\n",
		"docs/guide.md":    "# The guide\n\nText.\n",
	}
}

func TestSiteManifestRule(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		change map[string]string
		want   string // a substring of a finding, empty for none
	}{
		{"no manifest, no rule", map[string]string{sitemanifest.File: "\x00"}, ""},
		{"a stale index", nil, "the site index is stale"},
		{"an unlisted page", map[string]string{"docs/forgotten.md": "# Forgotten\n"}, "docs/forgotten.md: not in the manifest"},
		{"a page without a title", map[string]string{"docs/guide.md": "No heading\n"}, "docs/guide.md has no level-1 heading"},
		{"unknown keys", map[string]string{sitemanifest.File: "version: 1\nunknown: true\n"}, "unknown field"},
		{"missing markers", map[string]string{sitemanifest.Index: "# Documentation index\n"}, "are missing or out of order"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			files := siteRepo()
			for name, content := range tt.change {
				if content == "\x00" {
					delete(files, name)
					continue
				}
				files[name] = content
			}
			found, err := checkSiteManifest(fixture(t, files))
			if err != nil {
				t.Fatal(err)
			}
			if tt.want == "" && len(found) > 0 {
				t.Fatalf("findings: %v", found)
			}
			if tt.want != "" && !strings.Contains(joinFindings(found), tt.want) {
				t.Fatalf("no finding containing %q; got %v", tt.want, found)
			}
		})
	}
}

func joinFindings(found []finding) string {
	parts := make([]string, len(found))
	for i, f := range found {
		parts[i] = f.String()
	}
	return strings.Join(parts, "\n")
}

func TestWriteSiteIndexMakesTheRulePass(t *testing.T) {
	t.Parallel()
	r := fixture(t, siteRepo())
	if err := writeSiteIndex(r); err != nil {
		t.Fatal(err)
	}
	data, err := r.root.ReadFile(sitemanifest.Index)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "[The guide](guide.md) | how-to | Do it") {
		t.Fatalf("index lacks the page:\n%s", data)
	}
	found, err := checkSiteManifest(r)
	if err != nil || len(found) > 0 {
		t.Fatalf("checkSiteManifest() after writing = %v, %v", found, err)
	}
}

func TestWriteSiteIndexWithoutOrWithABrokenManifest(t *testing.T) {
	t.Parallel()
	files := siteRepo()
	delete(files, sitemanifest.File)
	if err := writeSiteIndex(fixture(t, files)); err != nil {
		t.Errorf("writeSiteIndex() without a manifest = %v, want nothing to do", err)
	}
	files = siteRepo()
	files["docs/forgotten.md"] = "# Forgotten\n"
	if err := writeSiteIndex(fixture(t, files)); err == nil {
		t.Error("writeSiteIndex() with an invalid manifest = nil, want an error")
	}
}
