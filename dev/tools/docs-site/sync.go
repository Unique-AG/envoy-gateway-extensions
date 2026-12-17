package main

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
)

// managed are the parts of the Hugo project the staging owns: it writes what it wants there and removes the rest.
// Everything else in the folder (the Go module files, the vendored packages, the build output) is left alone.
var managed = []string{"content", "static", "assets", "layouts", "i18n", "data", "archetypes", "hugo.yaml", "go.mod"}

// kept are paths below a managed folder that the vendoring step owns.
var kept = []string{"static/vendor"}

// syncSite makes the managed parts of the folder equal want (paths relative to the folder). A file whose content is
// unchanged is not touched, so a running Hugo server rebuilds only what changed.
func syncSite(site string, want map[string][]byte) error {
	if err := os.MkdirAll(site, 0o750); err != nil {
		return fmt.Errorf("create %s: %w", site, err)
	}
	root, err := os.OpenRoot(site)
	if err != nil {
		return fmt.Errorf("open %s: %w", site, err)
	}
	defer root.Close()
	for _, top := range managed {
		err := fs.WalkDir(root.FS(), top, func(name string, d fs.DirEntry, err error) error {
			if errors.Is(err, fs.ErrNotExist) {
				return fs.SkipAll
			}
			if err != nil || d.IsDir() || isKept(name) {
				return err
			}
			if _, ok := want[name]; !ok {
				if err := root.Remove(name); err != nil {
					return fmt.Errorf("remove %s: %w", name, err)
				}
			}
			return nil
		})
		if err != nil {
			return fmt.Errorf("clean %s: %w", top, err)
		}
	}
	names := make([]string, 0, len(want))
	for name := range want {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		if err := writeIfChanged(root, name, want[name]); err != nil {
			return err
		}
	}
	return removeEmptyDirs(site)
}

func isKept(name string) bool {
	for _, k := range kept {
		if name == k || strings.HasPrefix(name, k+"/") {
			return true
		}
	}
	return false
}

func writeIfChanged(root *os.Root, name string, data []byte) error {
	if old, err := root.ReadFile(name); err == nil && bytes.Equal(old, data) {
		return nil
	}
	if dir := path.Dir(name); dir != "." {
		if err := root.MkdirAll(dir, 0o750); err != nil {
			return fmt.Errorf("create %s: %w", dir, err)
		}
	}
	if err := root.WriteFile(name, data, 0o600); err != nil {
		return fmt.Errorf("write %s: %w", name, err)
	}
	return nil
}

// removeEmptyDirs removes the folders the cleaning left empty inside the managed parts.
func removeEmptyDirs(site string) error {
	for _, top := range managed {
		var dirs []string
		_ = filepath.WalkDir(filepath.Join(site, top), func(p string, d fs.DirEntry, err error) error {
			if err == nil && d.IsDir() {
				dirs = append(dirs, p)
			}
			return nil
		})
		for i := len(dirs) - 1; i >= 0; i-- {
			if dirs[i] == filepath.Join(site, top) && top != "content" && top != "static" {
				// The top folder of an overlay part goes too when nothing is left; content and static stay.
				_ = os.Remove(dirs[i])
				continue
			}
			if dirs[i] != filepath.Join(site, top) && !isKept(filepath.ToSlash(strings.TrimPrefix(dirs[i], site+string(filepath.Separator)))) {
				_ = os.Remove(dirs[i]) // fails, and is skipped, while the folder holds anything
			}
		}
	}
	return nil
}
