package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
)

// packageVersion is one version of a container package as the GitHub Packages API lists it: a manifest, with the
// tags that point to it.
type packageVersion struct {
	ID        int64     `json:"id"`
	Name      string    `json:"name"`
	CreatedAt time.Time `json:"created_at"`
	Metadata  struct {
		Container struct {
			Tags []string `json:"tags"`
		} `json:"container"`
	} `json:"metadata"`
}

func (v packageVersion) tags() []string { return v.Metadata.Container.Tags }

// packagesClient talks to the GitHub Packages API of the owner of the packages.
type packagesClient struct {
	api       string
	ownerType string
	token     string
	http      *http.Client
}

// packageRef is a GHCR repository split into the owner and the package name the API knows it by.
type packageRef struct {
	owner, name string
}

// parsePackage splits ghcr.io/<owner>/<package...>; a package name may hold slashes.
func parsePackage(repository string) (packageRef, error) {
	parts := strings.SplitN(strings.TrimPrefix(repository, "oci://"), "/", 3)
	if len(parts) != 3 || parts[0] != "ghcr.io" || parts[1] == "" || parts[2] == "" {
		return packageRef{}, fmt.Errorf("%s is no ghcr.io/<owner>/<package> repository", repository)
	}
	return packageRef{owner: parts[1], name: parts[2]}, nil
}

func (c *packagesClient) versionsURL(p packageRef) string {
	return fmt.Sprintf("%s/%s/%s/packages/container/%s/versions", strings.TrimSuffix(c.api, "/"), c.ownerType,
		url.PathEscape(p.owner), url.PathEscape(p.name))
}

// versions lists every version of a package, page by page; a package that does not exist has none.
func (c *packagesClient) versions(ctx context.Context, p packageRef) ([]packageVersion, error) {
	var all []packageVersion
	for page := 1; ; page++ {
		var batch []packageVersion
		status, err := c.do(ctx, http.MethodGet, c.versionsURL(p)+"?per_page=100&page="+strconv.Itoa(page), &batch)
		if status == http.StatusNotFound {
			return nil, nil
		}
		if err != nil {
			return nil, fmt.Errorf("list the versions of %s: %w", p.name, err)
		}
		all = append(all, batch...)
		if len(batch) < 100 {
			return all, nil
		}
	}
}

func (c *packagesClient) deleteVersion(ctx context.Context, p packageRef, id int64) error {
	if _, err := c.do(ctx, http.MethodDelete, c.versionsURL(p)+"/"+strconv.FormatInt(id, 10), nil); err != nil {
		return fmt.Errorf("delete version %d of %s: %w", id, p.name, err)
	}
	return nil
}

// do sends one API request and decodes a JSON answer into out when out is not nil.
func (c *packagesClient) do(ctx context.Context, method, target string, out any) (int, error) {
	req, err := http.NewRequestWithContext(ctx, method, target, http.NoBody)
	if err != nil {
		return 0, fmt.Errorf("build the request: %w", err)
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return 0, fmt.Errorf("%s %s: %w", method, target, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return resp.StatusCode, fmt.Errorf("%s %s: %s: %s", method, target, resp.Status, strings.TrimSpace(string(body)))
	}
	if out == nil {
		return resp.StatusCode, nil
	}
	if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
		return resp.StatusCode, fmt.Errorf("decode the answer to %s %s: %w", method, target, err)
	}
	return resp.StatusCode, nil
}

// stagingSelection says which versions of a staging package go: those with the tag of a run and the untagged ones it
// leaves (the platform manifests of an image index), and, as the safety net, every version older than olderThan.
type stagingSelection struct {
	tag       string
	untagged  bool
	olderThan time.Duration
}

func (s stagingSelection) pick(versions []packageVersion, now time.Time) []packageVersion {
	var out []packageVersion
	for _, v := range versions {
		switch {
		case s.tag != "" && slices.Contains(v.tags(), s.tag),
			s.untagged && len(v.tags()) == 0,
			s.olderThan > 0 && v.CreatedAt.Before(now.Add(-s.olderThan)):
			out = append(out, v)
		}
	}
	return out
}

// retention says which snapshots of a public package go: a version is a snapshot only when every tag it carries is a
// snapshot version, so a version that also carries a release tag, or no tag at all (a platform manifest of a release),
// always stays. The newest keep snapshots stay whatever their age.
type retention struct {
	keep   int
	maxAge time.Duration
}

func (r retention) pick(versions []packageVersion, now time.Time) []packageVersion {
	var snapshots []packageVersion
	for _, v := range versions {
		if len(v.tags()) > 0 && !slices.ContainsFunc(v.tags(), func(t string) bool { return !snapshotTag.MatchString(t) }) {
			snapshots = append(snapshots, v)
		}
	}
	slices.SortFunc(snapshots, func(a, b packageVersion) int { return b.CreatedAt.Compare(a.CreatedAt) })
	var out []packageVersion
	for i, v := range snapshots {
		if i >= r.keep && v.CreatedAt.Before(now.Add(-r.maxAge)) {
			out = append(out, v)
		}
	}
	return out
}

// selector picks the versions of one package to delete.
type selector func(versions []packageVersion, now time.Time) []packageVersion

// prune deletes what pick selects in every repository, or only lists it on a dry run. It goes on after a failed
// deletion and returns every failure at the end, so one stuck version does not keep the others.
func prune(ctx context.Context, c *packagesClient, repositories []string, pick selector, dryRun bool, now time.Time, w io.Writer) error {
	var errs []error
	for _, repo := range repositories {
		p, err := parsePackage(repo)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		versions, err := c.versions(ctx, p)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		for _, v := range pick(versions, now) {
			line := fmt.Sprintf("%s %s %v (created %s)", repo, v.Name, v.tags(), v.CreatedAt.Format(time.RFC3339))
			if dryRun {
				errs = append(errs, report(w, "would delete "+line))
				continue
			}
			if err := c.deleteVersion(ctx, p, v.ID); err != nil {
				errs = append(errs, err)
				continue
			}
			errs = append(errs, report(w, "deleted "+line))
		}
	}
	if err := errors.Join(errs...); err != nil {
		return fmt.Errorf("prune: %w", err)
	}
	return nil
}
