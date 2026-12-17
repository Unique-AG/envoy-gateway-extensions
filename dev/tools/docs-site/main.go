// Command docs-site prepares and checks the documentation site. The pages stay plain GitHub Markdown in the
// repository; stage turns the pages listed in docs/site.yaml into the content of a Hugo project, vendor installs the
// front-end packages the theme and the site serve themselves, serve restages while Hugo serves, and check
// scans a built site for broken links and for requests to other hosts, and assemble builds every version of the
// site into the one tree that is deployed.
//
// Usage: docs-site stage|vendor|serve|check|assemble [flags]; each command lists its flags with -h.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"strings"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	err := run(ctx, os.Args[1:], os.Stdout, os.Stderr)
	stop()
	if errors.Is(err, flag.ErrHelp) {
		return
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "docs-site:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, out, errOut io.Writer) error {
	if len(args) == 0 {
		return errors.New("usage: docs-site stage|vendor|serve|check|assemble [flags]")
	}
	cmd, args := args[0], args[1:]
	fs := flag.NewFlagSet("docs-site "+cmd, flag.ContinueOnError)
	fs.SetOutput(errOut)
	switch cmd {
	case "stage":
		o := stageFlags(fs)
		if err := fs.Parse(args); err != nil {
			return fmt.Errorf("parse flags: %w", err)
		}
		return runStage(ctx, *o, out)
	case "vendor":
		site := fs.String("site", "", "the Hugo project folder")
		var pkgs multiFlag
		fs.Var(&pkgs, "pkg", "npm package to install, name@version (repeatable)")
		if err := fs.Parse(args); err != nil {
			return fmt.Errorf("parse flags: %w", err)
		}
		return runVendor(ctx, *site, pkgs, out)
	case "serve":
		o := stageFlags(fs)
		hugo := fs.String("hugo", "hugo", "the Hugo binary")
		if err := fs.Parse(args); err != nil {
			return fmt.Errorf("parse flags: %w", err)
		}
		return runServe(ctx, *o, *hugo, fs.Args(), out, errOut)
	case "check":
		public := fs.String("public", "", "the built site")
		base := fs.String("base", "/", "path prefix the site is served under")
		siteRoot := fs.String("site-root", "", "path prefix of all versions of the site; links below it are not checked (default: none)")
		if err := fs.Parse(args); err != nil {
			return fmt.Errorf("parse flags: %w", err)
		}
		return runCheck(*public, *base, normalizeSiteRoot(*siteRoot), out)
	case "assemble":
		o := assembleFlags(fs)
		if err := fs.Parse(args); err != nil {
			return fmt.Errorf("parse flags: %w", err)
		}
		return runAssemble(ctx, *o, out, errOut)
	}
	return fmt.Errorf("unknown command %q", cmd)
}

type multiFlag []string

func (m *multiFlag) String() string     { return strings.Join(*m, ",") }
func (m *multiFlag) Set(v string) error { *m = append(*m, v); return nil }

func stageFlags(fs *flag.FlagSet) *stageOptions {
	o := &stageOptions{}
	fs.StringVar(&o.Root, "root", ".", "the repository root")
	fs.StringVar(&o.Site, "site", "", "the Hugo project folder that receives the staged site")
	fs.StringVar(&o.BasePath, "base", "/", "path prefix the site is served under")
	fs.StringVar(&o.RepoURL, "repo-url", "", "the repository URL (default: GITHUB_REPOSITORY, else the origin remote)")
	fs.StringVar(&o.Commit, "commit", "", "what links to unpublished files point at (default: GITHUB_SHA, else main)")
	fs.StringVar(&o.Theme, "theme", "", "the Hugo module of the theme with its version, module@vX.Y.Z")
	return o
}

func runStage(ctx context.Context, o stageOptions, out io.Writer) error {
	if o.Site == "" {
		return errors.New("-site is required")
	}
	if err := o.fillDefaults(ctx); err != nil {
		return err
	}
	pages, images, err := stage(o)
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "staged %d pages and %d images into %s\n", pages, images, o.Site)
	return nil
}

// fillDefaults names the repository and the commit from the CI environment, or from git and main on a workstation.
func (o *stageOptions) fillDefaults(ctx context.Context) error {
	if o.Commit == "" {
		if o.Commit = os.Getenv("GITHUB_SHA"); o.Commit == "" {
			o.Commit = "main"
		}
	}
	if o.RepoURL != "" {
		return nil
	}
	if repo := os.Getenv("GITHUB_REPOSITORY"); repo != "" {
		o.RepoURL = "https://github.com/" + repo
		return nil
	}
	cmd := exec.CommandContext(ctx, "git", "-C", o.Root, "remote", "get-url", "origin") //nolint:gosec // G204: fixed git subcommand, the root is the -root flag.
	out, err := cmd.Output()
	if err != nil {
		return errors.New("the repository URL is unknown: pass -repo-url or set up an origin remote")
	}
	url, err := githubURL(strings.TrimSpace(string(out)))
	if err != nil {
		return err
	}
	o.RepoURL = url
	return nil
}

// githubURL turns the ssh or https remote of a GitHub repository into its web URL.
func githubURL(remote string) (string, error) {
	remote = strings.TrimSuffix(remote, ".git")
	for _, prefix := range []string{"git@github.com:", "ssh://git@github.com/", "https://github.com/"} {
		if rest, ok := strings.CutPrefix(remote, prefix); ok && strings.Count(rest, "/") == 1 {
			return "https://github.com/" + rest, nil
		}
	}
	return "", fmt.Errorf("the origin remote %q is not a GitHub repository: pass -repo-url", remote)
}
