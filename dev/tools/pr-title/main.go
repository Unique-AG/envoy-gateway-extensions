// Command pr-title fails on a pull request title, or a commit subject, that release-please cannot read: the
// Conventional Commits header with a type and scopes from the lists below and a subject that starts in lower case and
// ends without a period. main merges by squash with the title as the commit subject, so the title is what decides the
// next version. CONTRIBUTING.md lists the same types and scopes; a test keeps the two in step.
// Usage: PR_TITLE=<title> go run ./pr-title, or PR_RANGE=<base>..<head> go run ./pr-title [-repo <dir>]. Both come from
// the environment, so a title never passes through make or the shell as code.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strings"
	"time"
)

// commitType is a Conventional Commits type; release says whether release-please starts a release for it (a visible
// section of release-please-config.json).
type commitType struct {
	name    string
	release bool
}

// types are in the order of the table in CONTRIBUTING.md.
var types = []commitType{
	{"feat", true},
	{"fix", true},
	{"perf", true},
	{"revert", true},
	{"refactor", false},
	{"docs", false},
	{"test", false},
	{"build", false},
	{"ci", false},
	{"chore", false},
	{"style", false},
}

// scopes are the areas a title names, in the order of the table in CONTRIBUTING.md. A title names one or more, comma
// separated (Renovate writes deps,go and deps,actions).
var scopes = []string{
	"ext-authz", "charts", "sandbox", "e2e", "mock-services", "tools", "ci", "docs", "release", "publish", "repo", "deps",
	"go", "actions",
}

var header = regexp.MustCompile(`^([a-z]+)\(([^()]+)\)(!?): (.*)$`)

// check returns why title is not a valid header, or nil.
func check(title string) error {
	m := header.FindStringSubmatch(title)
	if m == nil {
		return errors.New("not <type>(<scope>): <subject>, or <type>(<scope>)!: <subject> for a breaking change")
	}
	typ, scope, subject := m[1], m[2], m[4]
	if !slices.ContainsFunc(types, func(t commitType) bool { return t.name == typ }) {
		return fmt.Errorf("type %q is none of %s", typ, strings.Join(typeNames(), ", "))
	}
	for s := range strings.SplitSeq(scope, ",") {
		if !slices.Contains(scopes, s) {
			return fmt.Errorf("scope %q is none of %s", s, strings.Join(scopes, ", "))
		}
	}
	switch {
	case strings.TrimSpace(subject) != subject || subject == "":
		return errors.New("the subject is empty or starts or ends with a space")
	case strings.ToLower(subject[:1]) != subject[:1]:
		return errors.New("the subject starts with an upper-case letter")
	case strings.HasSuffix(subject, "."):
		return errors.New("the subject ends with a period")
	}
	return nil
}

func typeNames() []string {
	names := make([]string, 0, len(types))
	for _, t := range types {
		names = append(names, t.name)
	}
	return names
}

// logFunc returns the subjects of the commits in a range (base..head) of the repository in a directory, oldest first.
type logFunc func(ctx context.Context, dir, rng string) ([]string, error)

func gitSubjects(ctx context.Context, dir, rng string) ([]string, error) {
	//nolint:gosec // G204: fixed git subcommand; the range is one argument, no shell runs.
	out, err := exec.CommandContext(ctx, "git", "-C", dir, "log", "--reverse", "--no-merges", "--format=%s", rng).Output()
	if err != nil {
		return nil, fmt.Errorf("git log %s: %w", rng, err)
	}
	if len(out) == 0 {
		return nil, nil
	}
	return strings.Split(strings.TrimSuffix(string(out), "\n"), "\n"), nil
}

func run(ctx context.Context, args []string, getenv func(string) string, w io.Writer, subjects logFunc) error {
	fs := flag.NewFlagSet("pr-title", flag.ContinueOnError)
	dir := fs.String("repo", ".", "the repository of PR_RANGE")
	if err := fs.Parse(args); err != nil {
		return fmt.Errorf("parse flags: %w", err)
	}
	title, rng := getenv("PR_TITLE"), getenv("PR_RANGE")
	if (title == "") == (rng == "") {
		return errors.New("set exactly one of PR_TITLE and PR_RANGE")
	}
	titles := []string{title}
	if rng != "" {
		var err error
		if titles, err = subjects(ctx, *dir, rng); err != nil {
			return err
		}
		// An empty range means the base is wrong, not that every subject is fine.
		if len(titles) == 0 {
			return fmt.Errorf("no commits in %s", rng)
		}
	}
	failed := 0
	for _, t := range titles {
		if err := check(t); err != nil {
			fmt.Fprintf(w, "%q: %v\n", t, err)
			failed++
		}
	}
	if failed > 0 {
		return fmt.Errorf("%d of %d titles break the convention in CONTRIBUTING.md#title-convention", failed, len(titles))
	}
	fmt.Fprintf(w, "pr-title: every title follows the convention (%d checked)\n", len(titles))
	return nil
}

func main() {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	err := run(ctx, os.Args[1:], os.Getenv, os.Stdout, gitSubjects)
	cancel()
	if err != nil {
		fmt.Fprintln(os.Stderr, "pr-title:", err)
		os.Exit(1)
	}
}
