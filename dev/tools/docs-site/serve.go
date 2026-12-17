package main

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// watchInterval is how often the sources are looked at for a change; Hugo does the live reload of the browser.
const watchInterval = time.Second

// runServe stages the site, runs hugo server on it and stages again whenever a source file changes, so an edit of a
// page, the manifest or the Hugo overlay shows up in the browser. Everything after the flags is passed to hugo.
func runServe(ctx context.Context, o stageOptions, hugo string, hugoArgs []string, out, errOut io.Writer) error {
	if o.Site == "" {
		return errors.New("-site is required")
	}
	if err := o.fillDefaults(ctx); err != nil {
		return err
	}
	if _, _, err := stage(o); err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, hugo, append([]string{"server"}, hugoArgs...)...) //nolint:gosec // G204: the make recipe names hugo and its flags.
	cmd.Dir, cmd.Stdout, cmd.Stderr = o.Site, out, errOut
	cmd.Cancel = func() error { return cmd.Process.Signal(os.Interrupt) }
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start %s: %w", hugo, err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()

	last := fingerprint(o.Root)
	tick := time.NewTicker(watchInterval)
	defer tick.Stop()
	for {
		select {
		case err := <-done:
			if ctx.Err() != nil {
				return nil
			}
			return fmt.Errorf("hugo stopped: %w", err)
		case <-tick.C:
			now := fingerprint(o.Root)
			if now == last {
				continue
			}
			last = now
			if _, _, err := stage(o); err != nil {
				// The server keeps showing the last good site while the source is broken.
				fmt.Fprintln(errOut, "docs-site: staging failed, serving the previous site:", err)
				continue
			}
			fmt.Fprintln(out, "docs-site: restaged after a change")
		}
	}
}

// fingerprint summarises the names, sizes and times of the files the staging reads: the Markdown and images of the
// repository outside the folders that are never published, the manifest and the Hugo overlay.
func fingerprint(root string) [sha256.Size]byte {
	h := sha256.New()
	var names []string
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil //nolint:nilerr // a file that vanishes between the walk and the stat is a change the next tick sees.
		}
		rel, _ := filepath.Rel(root, p)
		if d.IsDir() {
			if skipWatch(rel) {
				return filepath.SkipDir
			}
			return nil
		}
		if ext := path.Ext(rel); ext == ".md" || ext == ".yaml" || ext == ".html" || ext == ".scss" || imageExts[ext] ||
			strings.HasSuffix(rel, "go.mod") || strings.HasSuffix(rel, "go.sum") {
			names = append(names, p)
		}
		return nil
	})
	sort.Strings(names)
	for _, p := range names {
		if info, err := os.Stat(p); err == nil {
			fmt.Fprintf(h, "%s %d %d\n", p, info.Size(), info.ModTime().UnixNano())
		}
	}
	var sum [sha256.Size]byte
	copy(sum[:], h.Sum(nil))
	return sum
}

func skipWatch(rel string) bool {
	switch rel {
	case ".git", ".tools", "node_modules":
		return true
	}
	return false
}
