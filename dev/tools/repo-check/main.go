// Command repo-check fails on the repository rules that a tool can decide and no other linter covers: references in
// the Markdown (make targets, repository paths, links and anchors), the size and shape of the Claude Code files, shell
// scripts, the generated pins reference, the decision records, the shape of the workflows (timeouts, checkout
// credentials, permissions, triggers, the gatekeeper's ignored list), the workflow file names and the workflow of each
// Go module. It reads the files git would commit (tracked, and untracked unless ignored) and reports every finding with
// its file and line.
// Usage: go run ./repo-check [-write] <repository root>; -write regenerates docs/reference/pins.md instead.
package main

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"sort"
	"strings"
)

// finding is one rule violation. Line 0 means the whole file.
type finding struct {
	file string
	line int
	rule string
	msg  string
}

func (f finding) String() string {
	if f.line > 0 {
		return fmt.Sprintf("%s:%d: %s %s", f.file, f.line, f.rule, f.msg)
	}
	return fmt.Sprintf("%s: %s %s", f.file, f.rule, f.msg)
}

// repo is the set of files git would commit, read through an os.Root so reads stay inside the repository.
type repo struct {
	root  *os.Root
	files []string
	file  map[string]bool
	dir   map[string]bool
}

func newRepo(root *os.Root, names []string) (*repo, error) {
	r := &repo{root: root, file: map[string]bool{}, dir: map[string]bool{".": true}}
	for _, n := range names {
		if n == "" || r.file[n] {
			continue
		}
		info, err := root.Lstat(n)
		if errors.Is(err, fs.ErrNotExist) {
			continue // deleted in the working tree, not yet in the index
		}
		if err != nil {
			return nil, fmt.Errorf("stat %s: %w", n, err)
		}
		if info.IsDir() {
			continue // a nested repository or submodule
		}
		r.files = append(r.files, n)
		r.file[n] = true
		for d := path.Dir(n); d != "."; d = path.Dir(d) {
			r.dir[d] = true
		}
	}
	sort.Strings(r.files)
	return r, nil
}

func (r *repo) exists(name string) bool {
	return r.file[name] || r.dir[name]
}

// makeFiles returns the root Makefile and the files it includes from make/, where the targets and some pins live.
func (r *repo) makeFiles() []string {
	var names []string
	for _, n := range r.files {
		if n == "Makefile" || (path.Dir(n) == "make" && path.Ext(n) == ".mk") {
			names = append(names, n)
		}
	}
	return names
}

func (r *repo) read(name string) ([]byte, error) {
	data, err := r.root.ReadFile(name)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", name, err)
	}
	return data, nil
}

// lineOf returns the 1-based line of a byte offset.
func lineOf(data []byte, offset int) int {
	return bytes.Count(data[:offset], []byte("\n")) + 1
}

// countLines counts lines as wc -l does, plus a last line without a newline.
func countLines(data []byte) int {
	n := bytes.Count(data, []byte("\n"))
	if len(data) > 0 && data[len(data)-1] != '\n' {
		n++
	}
	return n
}

func gitFiles(ctx context.Context, root string) ([]string, error) {
	//nolint:gosec // G204: fixed git subcommand; root is one argument given by the caller, no shell runs.
	out, err := exec.CommandContext(ctx, "git", "-C", root, "ls-files", "-z", "--cached", "--others",
		"--exclude-standard").Output()
	if err != nil {
		return nil, fmt.Errorf("git ls-files: %w", err)
	}
	return strings.Split(strings.TrimSuffix(string(out), "\x00"), "\x00"), nil
}

// check is one rule (or a group of rules that share their parsing).
type check func(r *repo) ([]finding, error)

var checks = []check{
	checkReferences,      // R1
	checkBudget,          // R2
	checkEntryPoint,      // R3
	checkClaudeTree,      // R4
	checkRuleFiles,       // R5
	checkShellScripts,    // R6
	checkPins,            // R7
	checkDecisions,       // R8
	checkWorkflowShape,   // R9
	checkWorkflowNames,   // R10
	checkModuleWorkflows, // R11
}

func runChecks(r *repo) ([]finding, error) {
	var all []finding
	for _, c := range checks {
		f, err := c(r)
		if err != nil {
			return nil, err
		}
		all = append(all, f...)
	}
	sort.SliceStable(all, func(i, j int) bool {
		if all[i].file != all[j].file {
			return all[i].file < all[j].file
		}
		return all[i].line < all[j].line
	})
	return all, nil
}

func run(ctx context.Context, rootDir string, write bool) error {
	names, err := gitFiles(ctx, rootDir)
	if err != nil {
		return err
	}
	root, err := os.OpenRoot(rootDir)
	if err != nil {
		return fmt.Errorf("open %s: %w", rootDir, err)
	}
	defer root.Close()
	r, err := newRepo(root, names)
	if err != nil {
		return err
	}
	if write {
		return writePins(r)
	}
	found, err := runChecks(r)
	if err != nil {
		return err
	}
	for _, f := range found {
		fmt.Println(f)
	}
	if len(found) > 0 {
		return fmt.Errorf("%d findings", len(found))
	}
	fmt.Printf("repo-check: %d files, every rule passes\n", len(r.files))
	return nil
}

func main() {
	write := flag.Bool("write", false, "regenerate "+pinsDoc+" instead of checking")
	flag.Parse()
	if flag.NArg() != 1 {
		fmt.Fprintln(os.Stderr, "usage: repo-check [-write] <repository root>")
		os.Exit(2)
	}
	if err := run(context.Background(), flag.Arg(0), *write); err != nil {
		fmt.Fprintln(os.Stderr, "repo-check:", err)
		os.Exit(1)
	}
}
