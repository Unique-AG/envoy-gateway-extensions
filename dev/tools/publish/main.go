// Command publish holds the steps of a publication that are more than a make line: deciding between a release and a
// snapshot, stamping the version and the image digest into packaged copies of the charts, promoting staged artifacts
// by digest, deleting staging and old snapshot versions from GHCR, and checking that the merge queue tested the commit
// being published. Each subcommand prints its usage with -h.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"
)

// repeated is a flag given more than once.
type repeated []string

func (r *repeated) String() string     { return fmt.Sprint(*r) }
func (r *repeated) Set(v string) error { *r = append(*r, v); return nil }

const usage = "usage: publish <command> [flags]\n\ncommands:\n" +
	"\tplan             print kind, version and tag of this commit's publication as key=value lines\n" +
	"\tstamp            copy the charts and write version, appVersion, dependency versions and the image digest\n" +
	"\tdigest           print the digest a reference points to\n" +
	"\tpromote          copy staged artifacts by digest to their public tags, never moving an existing tag\n" +
	"\tprune-staging    delete staging versions of GHCR packages\n" +
	"\tprune-snapshots  delete old snapshot versions of GHCR packages\n" +
	"\tverify-tested    check that every merge queue workflow passed on the commit being published"

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	err := run(ctx, os.Args[1:], os.Stdout)
	stop()
	if errors.Is(err, flag.ErrHelp) {
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "publish:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, w io.Writer) error {
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, usage)
		return flag.ErrHelp
	}
	fs := flag.NewFlagSet("publish "+args[0], flag.ContinueOnError)
	limit := 10 * time.Minute
	if args[0] == "verify-tested" {
		limit = time.Hour // the queue's end-to-end run may still be going when the push arrives
	}
	timeout := fs.Duration("timeout", limit, "how long the command may take")
	switch args[0] {
	case "plan":
		return runPlan(ctx, fs, timeout, args[1:], w)
	case "stamp":
		return runStamp(fs, args[1:], w)
	case "digest":
		ref := fs.String("ref", "", "the reference to resolve, such as registry/name:tag")
		if err := parse(fs, args[1:], func() bool { return *ref != "" }); err != nil {
			return err
		}
		ctx, cancel := context.WithTimeout(ctx, *timeout)
		defer cancel()
		return resolveDigest(*ref, registryOptions(ctx), w)
	case "promote":
		var artifacts repeated
		fs.Var(&artifacts, "artifact", "a staged artifact by digest and its public tag, such as "+
			"registry/staging/name@sha256:...=registry/name:1.2.3 (repeat for more, in the order they are copied)")
		dryRun := fs.Bool("dry-run", false, "check the targets and report, write nothing")
		if err := parse(fs, args[1:], func() bool { return len(artifacts) > 0 }); err != nil {
			return err
		}
		ps := make([]promotion, 0, len(artifacts))
		for _, a := range artifacts {
			p, err := parsePromotion(a)
			if err != nil {
				return err
			}
			ps = append(ps, p)
		}
		ctx, cancel := context.WithTimeout(ctx, *timeout)
		defer cancel()
		return promote(ps, *dryRun, registryOptions(ctx), w)
	case "prune-staging", "prune-snapshots":
		return runPrune(ctx, fs, timeout, args, w)
	case "verify-tested":
		return runVerifyTested(ctx, fs, timeout, args[1:], w)
	default:
		fmt.Fprintln(os.Stderr, usage)
		return fmt.Errorf("unknown command %q", args[0])
	}
}

func runPlan(ctx context.Context, fs *flag.FlagSet, timeout *time.Duration, args []string, w io.Writer) error {
	in := planInput{}
	fs.StringVar(&in.manifest, "manifest", ".release-please-manifest.json", "the release-please manifest")
	fs.StringVar(&in.config, "config", "release-please-config.json", "the release-please configuration")
	fs.StringVar(&in.remote, "remote", "origin", "the git remote whose tags count")
	fs.IntVar(&in.run, "run", 0, "the run number of the publishing workflow, which a snapshot version carries")
	fs.StringVar(&in.kind, "kind", kindSnapshot, "release (fails unless this commit is a release) or snapshot")
	date := fs.String("date", "", "the UTC date of a snapshot as YYYYMMDD (default today)")
	if err := parse(fs, args, func() bool { return true }); err != nil {
		return err
	}
	in.at = time.Now()
	if *date != "" {
		at, err := time.Parse("20060102", *date)
		if err != nil {
			return fmt.Errorf("-date %q: %w", *date, err)
		}
		in.at = at
	}
	ctx, cancel := context.WithTimeout(ctx, *timeout)
	defer cancel()
	p, err := decide(ctx, execGit, in)
	if err != nil {
		return err
	}
	return p.write(w)
}

func runStamp(fs *flag.FlagSet, args []string, w io.Writer) error {
	in := stampInput{}
	fs.StringVar(&in.src, "charts", "charts", "the folder of the chart folders")
	fs.StringVar(&in.out, "out", "", "the folder the stamped copies are written to (replaced)")
	fs.StringVar(&in.version, "version", "", "the version every chart, its appVersion and the image tag get")
	fs.StringVar(&in.imageChart, "image-chart", "", "the chart whose values hold image.tag and image.digest")
	fs.StringVar(&in.repository, "image-repository", "", "the image repository to write (default: keep the chart's)")
	fs.StringVar(&in.digest, "image-digest", "", "the digest of the image index")
	if err := parse(fs, args, func() bool {
		return in.out != "" && in.version != "" && in.imageChart != "" && in.digest != ""
	}); err != nil {
		return err
	}
	charts, err := stamp(in)
	if err != nil {
		return err
	}
	for _, c := range charts {
		if err := report(w, c); err != nil {
			return err
		}
	}
	return nil
}

func runPrune(ctx context.Context, fs *flag.FlagSet, timeout *time.Duration, args []string, w io.Writer) error {
	var repos repeated
	fs.Var(&repos, "repository", "a GHCR repository, such as ghcr.io/<owner>/<package> (repeat for more)")
	api := fs.String("api", "https://api.github.com", "the GitHub API")
	ownerType := fs.String("owner-type", "orgs", "orgs or users: what owns the packages")
	dryRun := fs.Bool("dry-run", false, "list what would be deleted, delete nothing")
	grace := fs.Duration("grace", time.Hour, "how old an unreferenced untagged version must be before it goes")
	var pick selector
	if args[0] == "prune-staging" {
		var s stagingSelection
		fs.StringVar(&s.tag, "tag", "", "delete the version with this tag")
		fs.DurationVar(&s.olderThan, "older-than", 0, "delete every tagged version older than this")
		if err := parse(fs, args[1:], func() bool {
			return len(repos) > 0 && (s.tag != "" || s.olderThan > 0)
		}); err != nil {
			return err
		}
		pick = s.pick
	} else {
		var r retention
		fs.IntVar(&r.keep, "keep", 10, "the newest snapshots that stay whatever their age")
		fs.DurationVar(&r.maxAge, "max-age", 30*24*time.Hour, "how long a snapshot beyond the newest stays")
		if err := parse(fs, args[1:], func() bool { return len(repos) > 0 && r.keep >= 0 && r.maxAge > 0 }); err != nil {
			return err
		}
		pick = r.pick
	}
	if *ownerType != "orgs" && *ownerType != "users" {
		return fmt.Errorf("-owner-type %q: want orgs or users", *ownerType)
	}
	token := os.Getenv("GITHUB_TOKEN")
	if token == "" && !*dryRun {
		return errors.New("GITHUB_TOKEN is empty: deleting package versions needs a token with packages: write")
	}
	ctx, cancel := context.WithTimeout(ctx, *timeout)
	defer cancel()
	p := pruner{
		client: &packagesClient{api: *api, ownerType: *ownerType, token: token, http: &http.Client{Timeout: time.Minute}},
		pick:   pick,
		links:  manifestLinks(registryOptions(ctx)),
		grace:  *grace,
		dryRun: *dryRun,
		now:    time.Now(),
		out:    w,
	}
	return p.prune(ctx, repos)
}

func runVerifyTested(ctx context.Context, fs *flag.FlagSet, timeout *time.Duration, args []string, w io.Writer) error {
	in := verifyInput{}
	fs.StringVar(&in.repository, "repository", "", "the repository as owner/name")
	fs.StringVar(&in.sha, "sha", "", "the full sha of the commit being published, which must be checked out")
	fs.StringVar(&in.workflows, "workflows", workflowDir, "the checkout's workflow folder: each workflow in it with a "+
		queueEvent+" trigger must have passed")
	fs.Var(&in.require, "require", "a workflow file that must be among those (repeat for more)")
	fs.DurationVar(&in.interval, "interval", time.Minute, "the pause between two looks at runs still going")
	fs.StringVar(&in.summary, "summary", "", "a Markdown file the verdict is appended to, such as the job summary")
	api := fs.String("api", "https://api.github.com", "the GitHub API")
	if err := parse(fs, args, func() bool { return in.repository != "" && in.sha != "" && in.interval > 0 }); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, *timeout)
	defer cancel()
	// GITHUB_TOKEN needs actions: read; a public repository answers without one, at a low rate limit.
	c := &runsClient{
		api: *api, repository: in.repository, sha: in.sha, token: os.Getenv("GITHUB_TOKEN"),
		http: &http.Client{Timeout: time.Minute},
	}
	return verifyTested(ctx, in, execGit, c.queueRuns, w)
}

// parse reads the flags and fails with the usage when an argument is left over or complete, asked after parsing,
// says that a required flag is missing.
func parse(fs *flag.FlagSet, args []string, complete func() bool) error {
	if err := fs.Parse(args); err != nil {
		return fmt.Errorf("%s: %w", fs.Name(), err)
	}
	if fs.NArg() != 0 {
		fs.Usage()
		return fmt.Errorf("%s: unexpected arguments %q", fs.Name(), fs.Args())
	}
	if !complete() {
		fs.Usage()
		return fmt.Errorf("%s: a required flag is missing", fs.Name())
	}
	return nil
}
