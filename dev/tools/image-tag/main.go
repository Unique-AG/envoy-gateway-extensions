// Command image-tag adds a tag to an image in a registry once and never moves it: it creates the tag from a source
// image only when the registry answers that the tag is missing, keeps a tag that exists, and stops on any other lookup
// failure, so an outage or a denied lookup cannot move a published tag. It works through docker buildx imagetools and
// the registry login of the docker CLI. Usage: go run ./image-tag -tag <image:tag> -source <image:tag>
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
	"regexp"
	"strings"
	"syscall"
	"time"
)

// The last line of docker buildx imagetools inspect for a reference the registry does not have; a failed request
// prints a sentence there instead of one reference.
var notFound = regexp.MustCompile(`^ERROR: \S+: not found$`)

// imagetools runs docker buildx imagetools with args and returns its combined output.
type imagetools func(ctx context.Context, args ...string) (string, error)

// missing reports whether a failed lookup's output says that the registry has no such reference.
func missing(out string) bool {
	lines := strings.Split(strings.TrimSpace(out), "\n")
	return notFound.MatchString(strings.TrimSpace(lines[len(lines)-1]))
}

// tagOnce creates tag from source when the registry has no tag, and leaves an existing tag as it is.
func tagOnce(ctx context.Context, run imagetools, tag, source string, w io.Writer) error {
	out, err := run(ctx, "inspect", tag)
	switch {
	case err == nil:
		return report(w, tag+" exists and stays as it is")
	case !missing(out):
		return fmt.Errorf("look up %s (left untouched): %w: %s", tag, err, strings.TrimSpace(out))
	}
	if out, err := run(ctx, "create", "--tag", tag, source); err != nil {
		return fmt.Errorf("create %s from %s: %w: %s", tag, source, err, strings.TrimSpace(out))
	}
	return report(w, tag+" created from "+source)
}

func report(w io.Writer, line string) error {
	if _, err := fmt.Fprintln(w, line); err != nil {
		return fmt.Errorf("write the outcome: %w", err)
	}
	return nil
}

// dockerImagetools runs the docker CLI, which reads the registry login of the job.
func dockerImagetools(ctx context.Context, args ...string) (string, error) {
	//nolint:gosec // G204: fixed docker subcommand; the references are single arguments from make, no shell runs.
	out, err := exec.CommandContext(ctx, "docker", append([]string{"buildx", "imagetools"}, args...)...).CombinedOutput()
	return string(out), err
}

func main() {
	tag := flag.String("tag", "", "the image reference to create once, such as registry/name:1.2.3")
	source := flag.String("source", "", "the pushed image reference the tag points to, such as registry/name:sha-<commit>")
	timeout := flag.Duration("timeout", 5*time.Minute, "how long the lookup and the creation may take together")
	flag.Parse()
	if *tag == "" || *source == "" || flag.NArg() != 0 {
		fmt.Fprintln(os.Stderr, "usage: image-tag -tag <image:tag> -source <image:tag> [-timeout 5m]")
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	ctx, cancel := context.WithTimeout(ctx, *timeout)
	err := tagOnce(ctx, dockerImagetools, *tag, *source, os.Stdout)
	if err != nil && errors.Is(ctx.Err(), context.DeadlineExceeded) {
		err = fmt.Errorf("%w (timed out after %s)", err, *timeout)
	}
	cancel()
	stop()
	if err != nil {
		fmt.Fprintln(os.Stderr, "image-tag:", err)
		os.Exit(1)
	}
}
