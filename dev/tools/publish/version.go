package main

import (
	"fmt"
	"regexp"
	"strconv"
	"time"
)

// semver is a SemVer 2.0.0 version without build metadata, which an OCI tag cannot carry.
var semver = regexp.MustCompile(`^(0|[1-9]\d*)\.(0|[1-9]\d*)\.(0|[1-9]\d*)` +
	`(?:-((?:0|[1-9]\d*|\d*[A-Za-z-][0-9A-Za-z-]*)(?:\.(?:0|[1-9]\d*|\d*[A-Za-z-][0-9A-Za-z-]*))*))?$`)

// snapshotTag matches the versions snapshotVersion writes, and nothing a release carries.
var snapshotTag = regexp.MustCompile(`^\d+\.\d+\.\d+-dev\.\d{8}\.\d+\.g[0-9a-f]{7}$`)

// shortSHA is how many hex digits of the commit a snapshot version carries.
const shortSHA = 7

// validVersion fails on a version that is no SemVer 2.0.0 version without build metadata.
func validVersion(v string) error {
	if !semver.MatchString(v) {
		return fmt.Errorf("version %q is not a SemVer version without build metadata", v)
	}
	return nil
}

// releaseVersion fails on a version with a pre-release part: releases are X.Y.Z.
func releaseVersion(v string) (major, minor, patch int, err error) {
	m := semver.FindStringSubmatch(v)
	if len(m) != 5 || m[4] != "" {
		return 0, 0, 0, fmt.Errorf("version %q is not a release version X.Y.Z", v)
	}
	// The pattern guarantees digits; Atoi fails only on numbers beyond int, which a version never reaches.
	major, _ = strconv.Atoi(m[1])
	minor, _ = strconv.Atoi(m[2])
	patch, _ = strconv.Atoi(m[3])
	return major, minor, patch, nil
}

// snapshotVersion is the pre-release of the next version that a merge to main publishes: the patch after the last
// release (or the initial version before the first one), then the UTC date, the run number and the short commit, so
// a later run always sorts higher, every snapshot sorts below the next release, and the tag needs no '+'. The g keeps
// the last identifier alphanumeric, as SemVer forbids a leading zero in a numeric one and a commit can start with 0.
func snapshotVersion(released, initial string, at time.Time, run int, commit string) (string, error) {
	if run < 0 {
		return "", fmt.Errorf("run number %d is negative", run)
	}
	if !fullSHA.MatchString(commit) {
		return "", fmt.Errorf("commit %q is no full lower-case sha", commit)
	}
	base := initial
	if released != "" {
		major, minor, patch, err := releaseVersion(released)
		if err != nil {
			return "", fmt.Errorf("released version: %w", err)
		}
		base = fmt.Sprintf("%d.%d.%d", major, minor, patch+1)
	} else if _, _, _, err := releaseVersion(initial); err != nil {
		return "", fmt.Errorf("initial version: %w", err)
	}
	return fmt.Sprintf("%s-dev.%s.%d.g%s", base, at.UTC().Format("20060102"), run, commit[:shortSHA]), nil
}
