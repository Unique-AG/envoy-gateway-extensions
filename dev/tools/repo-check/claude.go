package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"path"
	"regexp"
	"sort"
	"strings"

	"sigs.k8s.io/yaml"

	"github.com/Unique-AG/envoy-gateway-extensions/dev/tools/internal/markdown"
)

const (
	entryPoint   = "CLAUDE.md"
	rulesDir     = ".claude/rules/"
	settingsFile = ".claude/settings.json"
	// Claude Code loads CLAUDE.md into every session; its docs advise staying well under 200 lines.
	maxEntryLines = 120
	maxEntryBytes = 8 << 10
	// A path-scoped rule loads with every file it matches, so it stays short as well.
	maxRuleLines = 60
)

var (
	ruleFile = regexp.MustCompile(`^\.claude/rules/[^/]+\.md$`)
	// An @path import of CLAUDE.md: expanded at launch, so it would dodge the size budget.
	importRef = regexp.MustCompile(`(?:^|\s)@([\w~./-]*[/.][\w./-]*)`)
	// File names of other coding agents; only the Claude Code files are kept in this repository.
	otherAgentFiles = map[string]bool{"AGENTS.md": true, "GEMINI.md": true, ".cursorrules": true}
	otherAgentDirs  = map[string]bool{".agents": true, ".cursor": true}
)

func isRuleFile(name string) bool {
	return ruleFile.MatchString(name)
}

// checkBudget is R2: CLAUDE.md at most 120 lines and 8 KiB, each rule file at most 60 lines.
func checkBudget(r *repo) ([]finding, error) {
	var found []finding
	for _, name := range r.files {
		limit := 0
		switch {
		case name == entryPoint:
			limit = maxEntryLines
		case isRuleFile(name):
			limit = maxRuleLines
		default:
			continue
		}
		data, err := r.read(name)
		if err != nil {
			return nil, err
		}
		if n := countLines(data); n > limit {
			found = append(found, finding{name, 0, "R2", fmt.Sprintf("%d lines, the budget is %d", n, limit)})
		}
		if name == entryPoint && len(data) > maxEntryBytes {
			found = append(found, finding{name, 0, "R2", fmt.Sprintf("%d bytes, the budget is %d", len(data), maxEntryBytes)})
		}
	}
	return found, nil
}

// checkEntryPoint is R3: one root CLAUDE.md without @ imports, no nested or personal CLAUDE files and no files of
// other coding agents.
func checkEntryPoint(r *repo) ([]finding, error) {
	var found []finding
	if !r.file[entryPoint] {
		found = append(found, finding{entryPoint, 0, "R3", "missing: the root CLAUDE.md is the entry point for Claude Code"})
	}
	for _, name := range r.files {
		base := path.Base(name)
		switch {
		case base == "CLAUDE.local.md":
			found = append(found, finding{name, 0, "R3", "personal file: keep it local (it is in .gitignore)"})
		case base == entryPoint && name != entryPoint:
			found = append(found, finding{name, 0, "R3", "nested CLAUDE.md: put area rules in .claude/rules with paths:"})
		case otherAgentFiles[base] || inDir(name, otherAgentDirs):
			found = append(found, finding{name, 0, "R3", "file of another coding agent: only Claude Code files are kept"})
		}
		if name != entryPoint && !isRuleFile(name) {
			continue
		}
		data, err := r.read(name)
		if err != nil {
			return nil, err
		}
		for _, s := range markdown.Parse(data).Prose {
			for _, m := range importRef.FindAllStringSubmatch(s.Text, -1) {
				found = append(found, finding{
					name, s.Line, "R3",
					fmt.Sprintf("@%s imports a file into every session; link it instead", m[1]),
				})
			}
		}
	}
	return found, nil
}

func inDir(name string, dirs map[string]bool) bool {
	for _, seg := range strings.Split(path.Dir(name), "/") {
		if dirs[seg] {
			return true
		}
	}
	return false
}

// checkClaudeTree is R4: the .claude tree holds only rules/*.md and a settings.json with permissions.deny.
func checkClaudeTree(r *repo) ([]finding, error) {
	var found []finding
	for _, name := range r.files {
		if !strings.HasPrefix(name, ".claude/") || isRuleFile(name) {
			continue
		}
		if name != settingsFile {
			found = append(found, finding{
				name, 0, "R4",
				"only .claude/rules/*.md and .claude/settings.json are shared (no skills, agents, hooks or local files)",
			})
			continue
		}
		data, err := r.read(name)
		if err != nil {
			return nil, err
		}
		for _, msg := range settingsProblems(data) {
			found = append(found, finding{name, 0, "R4", msg})
		}
	}
	return found, nil
}

// settingsProblems allows $schema and permissions.deny (a list of strings) and nothing else: allow lists and hooks
// stay personal.
func settingsProblems(data []byte) []string {
	var top map[string]json.RawMessage
	if err := json.Unmarshal(data, &top); err != nil {
		return []string{fmt.Sprintf("invalid JSON: %v", err)}
	}
	var problems []string
	for _, k := range sortedKeys(top) {
		if k != "$schema" && k != "permissions" {
			problems = append(problems, fmt.Sprintf("key %q: only $schema and permissions.deny are shared", k))
		}
	}
	raw, ok := top["permissions"]
	if !ok {
		return append(problems, "no permissions.deny")
	}
	var perms map[string]json.RawMessage
	if err := json.Unmarshal(raw, &perms); err != nil {
		return append(problems, fmt.Sprintf("permissions: %v", err))
	}
	for _, k := range sortedKeys(perms) {
		if k != "deny" {
			problems = append(problems, fmt.Sprintf("key permissions.%s: only permissions.deny is shared", k))
		}
	}
	var deny []string
	if err := json.Unmarshal(perms["deny"], &deny); err != nil || len(deny) == 0 {
		problems = append(problems, "permissions.deny must be a non-empty list of rules")
	}
	return problems
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// checkRuleFiles is R5: every rule starts with valid YAML front matter whose only key is a non-empty paths: list, and
// every glob matches a file. Claude Code loads a rule without paths (or with invalid YAML) into every session, silently.
func checkRuleFiles(r *repo) ([]finding, error) {
	var found []finding
	for _, name := range r.files {
		if !isRuleFile(name) {
			continue
		}
		data, err := r.read(name)
		if err != nil {
			return nil, err
		}
		for _, msg := range ruleProblems(r, data) {
			found = append(found, finding{name, 1, "R5", msg})
		}
	}
	return found, nil
}

func ruleProblems(r *repo, data []byte) []string {
	front, ok := frontMatter(data)
	if !ok {
		return []string{"no front matter: start with ---, paths: [globs], ---"}
	}
	var fields map[string]any
	if err := yaml.Unmarshal(front, &fields); err != nil {
		return []string{fmt.Sprintf("invalid YAML front matter: %v", err)}
	}
	var problems []string
	for _, k := range sortedKeys(fields) {
		if k != "paths" {
			problems = append(problems, fmt.Sprintf("front matter key %q: paths is the only field Claude Code reads", k))
		}
	}
	list, ok := fields["paths"].([]any)
	if !ok || len(list) == 0 {
		return append(problems, "paths: must be a non-empty list of globs")
	}
	for _, item := range list {
		glob, ok := item.(string)
		if !ok || glob == "" {
			problems = append(problems, fmt.Sprintf("paths: %v is not a glob", item))
			continue
		}
		if !globMatchesAny(glob, r.files) {
			problems = append(problems, fmt.Sprintf("paths: %q matches no file", glob))
		}
	}
	return problems
}

// frontMatter returns the YAML between a leading --- line and the next --- line.
func frontMatter(data []byte) ([]byte, bool) {
	rest, ok := bytes.CutPrefix(data, []byte("---\n"))
	if !ok {
		return nil, false
	}
	if bytes.HasPrefix(rest, []byte("---\n")) {
		return nil, true
	}
	front, _, ok := bytes.Cut(rest, []byte("\n---\n"))
	return front, ok
}

func globMatchesAny(glob string, files []string) bool {
	for _, g := range expandBraces(strings.TrimPrefix(glob, "/")) {
		re := globRegexp(g)
		for _, f := range files {
			if re.MatchString(f) {
				return true
			}
		}
	}
	return false
}

// expandBraces turns a{b,c}d into abd and acd, recursively.
func expandBraces(glob string) []string {
	open := strings.Index(glob, "{")
	if open < 0 {
		return []string{glob}
	}
	depth := 0
	for i := open; i < len(glob); i++ {
		switch glob[i] {
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				var out []string
				for _, alt := range splitTopLevel(glob[open+1 : i]) {
					out = append(out, expandBraces(glob[:open]+alt+glob[i+1:])...)
				}
				return out
			}
		}
	}
	return []string{glob}
}

func splitTopLevel(s string) []string {
	var parts []string
	depth, start := 0, 0
	for i, c := range s {
		switch {
		case c == '{':
			depth++
		case c == '}':
			depth--
		case c == ',' && depth == 0:
			parts = append(parts, s[start:i])
			start = i + 1
		}
	}
	return append(parts, s[start:])
}

// globRegexp compiles a glob: ** spans directories, * and ? stay within one path segment.
func globRegexp(glob string) *regexp.Regexp {
	var b strings.Builder
	b.WriteString("^")
	for i := 0; i < len(glob); i++ {
		switch {
		case strings.HasPrefix(glob[i:], "**/"):
			b.WriteString("(?:.*/)?")
			i += 2
		case strings.HasPrefix(glob[i:], "**"):
			b.WriteString(".*")
			i++
		case glob[i] == '*':
			b.WriteString("[^/]*")
		case glob[i] == '?':
			b.WriteString("[^/]")
		default:
			b.WriteString(regexp.QuoteMeta(glob[i : i+1]))
		}
	}
	b.WriteString("$")
	return regexp.MustCompile(b.String())
}
