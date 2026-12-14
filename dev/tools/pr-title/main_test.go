package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

func TestCheck(t *testing.T) {
	t.Parallel()
	tests := []struct {
		title string
		want  string // a part of the error, "" for a valid title
	}{
		{"feat(ext-authz): add token validation", ""},
		{"fix(charts)!: rename the image values", ""},
		{"chore(deps,go): update module golang.org/x/net → v0.30.0", ""},
		{"chore(deps,actions): update github-actions", ""},
		{"chore(release): release 0.2.0", ""},
		{"ci(publish): scan the staged image before promotion", ""},
		{"docs(repo): describe `make check` in the README", ""},
		{"feat: add token validation", "not <type>(<scope>)"},
		{"Feat(ext-authz): add token validation", "not <type>(<scope>)"},
		{"feat(ext-authz) : add token validation", "not <type>(<scope>)"},
		{"feat(ext-authz):add token validation", "not <type>(<scope>)"},
		{`Revert "feat(ext-authz): add token validation"`, "not <type>(<scope>)"},
		{"feature(ext-authz): add token validation", `type "feature"`},
		{"feat(authz): add token validation", `scope "authz"`},
		{"chore(deps,npm): update x", `scope "npm"`},
		{"feat(ext-authz): Add token validation", "upper-case"},
		{"feat(ext-authz): add token validation.", "period"},
		{"feat(ext-authz):  add token validation", "space"},
	}
	for _, tt := range tests {
		err := check(tt.title)
		switch {
		case tt.want == "" && err != nil:
			t.Errorf("%q: unexpected error %v", tt.title, err)
		case tt.want != "" && (err == nil || !strings.Contains(err.Error(), tt.want)):
			t.Errorf("%q: error %v, want one containing %q", tt.title, err, tt.want)
		}
	}
}

func releasing() []string {
	var names []string
	for _, ct := range types {
		if ct.release {
			names = append(names, ct.name)
		}
	}
	return names
}

// TestContributingTables keeps the type and scope tables of CONTRIBUTING.md equal to the lists here.
func TestContributingTables(t *testing.T) {
	t.Parallel()
	data, err := os.ReadFile(filepath.Join("..", "..", "..", "CONTRIBUTING.md"))
	if err != nil {
		t.Fatal(err)
	}
	row := regexp.MustCompile("^\\| `([a-z0-9-]+)` \\| ([^|]*)\\|")
	var gotTypes, gotScopes, gotReleasing []string
	table := ""
	for line := range strings.SplitSeq(string(data), "\n") {
		switch {
		case strings.HasPrefix(line, "| Type |"):
			table = "types"
		case strings.HasPrefix(line, "| Scope |"):
			table = "scopes"
		case !strings.HasPrefix(line, "|"):
			table = ""
		}
		m := row.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		switch table {
		case "types":
			gotTypes = append(gotTypes, m[1])
			if strings.TrimSpace(m[2]) == "yes" {
				gotReleasing = append(gotReleasing, m[1])
			}
		case "scopes":
			gotScopes = append(gotScopes, m[1])
		}
	}
	if !slices.Equal(gotTypes, typeNames()) {
		t.Errorf("CONTRIBUTING.md lists the types %v, the check %v", gotTypes, typeNames())
	}
	if !slices.Equal(gotReleasing, releasing()) {
		t.Errorf("CONTRIBUTING.md says %v start a release, the check %v", gotReleasing, releasing())
	}
	if !slices.Equal(gotScopes, scopes) {
		t.Errorf("CONTRIBUTING.md lists the scopes %v, the check %v", gotScopes, scopes)
	}
}

// TestReleaseSections keeps the types that start a release equal to the changelog sections release-please shows.
func TestReleaseSections(t *testing.T) {
	t.Parallel()
	data, err := os.ReadFile(filepath.Join("..", "..", "..", "release-please-config.json"))
	if err != nil {
		t.Fatal(err)
	}
	section := regexp.MustCompile(`\{ "type": "([a-z]+)", "section": "[^"]+"(, "hidden": true)? \}`)
	matches := section.FindAllStringSubmatch(string(data), -1)
	visible, all := make([]string, 0, len(matches)), make([]string, 0, len(matches))
	for _, m := range matches {
		all = append(all, m[1])
		if m[2] == "" {
			visible = append(visible, m[1])
		}
	}
	want, names := releasing(), typeNames()
	for _, s := range [][]string{visible, all, want, names} {
		slices.Sort(s)
	}
	if !slices.Equal(visible, want) {
		t.Errorf("release-please shows %v in the release notes, the check says %v start a release", visible, want)
	}
	if !slices.Equal(all, names) {
		t.Errorf("release-please knows the types %v, the check %v", all, names)
	}
}

// TestGeneratedTitles checks the titles that tools write: Renovate's prefixes and the release pull request.
func TestGeneratedTitles(t *testing.T) {
	t.Parallel()
	var titles []string
	for file, pattern := range map[string]string{
		filepath.Join("..", "..", "..", ".github", "renovate.json5"):  `commitMessagePrefix: "([^"]+)"`,
		filepath.Join("..", "..", "..", "release-please-config.json"): `"pull-request-title-pattern": "([^"]+)"`,
	} {
		data, err := os.ReadFile(filepath.Clean(file))
		if err != nil {
			t.Fatal(err)
		}
		matches := regexp.MustCompile(pattern).FindAllStringSubmatch(string(data), -1)
		if len(matches) == 0 {
			t.Fatalf("%s: no match for %s", file, pattern)
		}
		for _, m := range matches {
			titles = append(titles, strings.ReplaceAll(m[1], "${version}", "0.2.0"))
		}
	}
	for _, title := range titles {
		if !strings.Contains(title, " ") {
			title += " update module example.com/x → v1.2.3"
		}
		if err := check(title); err != nil {
			t.Errorf("%q: %v", title, err)
		}
	}
}

func env(vars ...string) func(string) string {
	return func(key string) string {
		for i := 0; i+1 < len(vars); i += 2 {
			if vars[i] == key {
				return vars[i+1]
			}
		}
		return ""
	}
}

func TestRun(t *testing.T) {
	t.Parallel()
	log := func(_ context.Context, dir, rng string) ([]string, error) {
		if dir != "repo" || rng != "base..head" {
			return nil, errors.New("unexpected " + dir + " " + rng)
		}
		return []string{"feat(charts): add a value", "Update README.md"}, nil
	}
	ctx := context.Background()
	var out bytes.Buffer
	err := run(ctx, []string{"-repo", "repo"}, env("PR_RANGE", "base..head"), &out, log)
	if err == nil || !strings.Contains(err.Error(), "1 of 2 titles") || !strings.Contains(out.String(), `"Update README.md"`) {
		t.Fatalf("range: got %v, output %q", err, out.String())
	}
	out.Reset()
	if err := run(ctx, nil, env("PR_TITLE", "fix(e2e): wait for the route"), &out, log); err != nil {
		t.Fatalf("valid title: %v", err)
	}
	if err := run(ctx, nil, env("PR_TITLE", "x", "PR_RANGE", "a..b"), &out, log); err == nil {
		t.Fatal("both PR_TITLE and PR_RANGE: want an error")
	}
	if err := run(ctx, nil, env(), &out, log); err == nil {
		t.Fatal("neither PR_TITLE nor PR_RANGE: want an error")
	}
	empty := func(context.Context, string, string) ([]string, error) { return nil, nil }
	if err := run(ctx, nil, env("PR_RANGE", "a..a"), &out, empty); err == nil {
		t.Fatal("empty range: want an error")
	}
	if err := run(ctx, []string{"-unknown"}, env("PR_TITLE", "x"), &out, log); err == nil {
		t.Fatal("unknown flag: want an error")
	}
}
