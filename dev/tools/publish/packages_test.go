package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

var testNow = time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)

func version(id int64, age time.Duration, tags ...string) packageVersion {
	v := packageVersion{ID: id, Name: fmt.Sprintf("sha256:%064d", id), CreatedAt: testNow.Add(-age)}
	v.Metadata.Container.Tags = tags
	return v
}

func ids(versions []packageVersion) []int64 {
	out := make([]int64, 0, len(versions))
	for _, v := range versions {
		out = append(out, v.ID)
	}
	slices.Sort(out)
	return out
}

func TestStagingSelection(t *testing.T) {
	t.Parallel()
	day := 24 * time.Hour
	versions := []packageVersion{
		version(1, time.Hour, "0.2.0"),
		version(2, time.Hour),
		version(3, time.Hour, "0.2.1-dev.20261212.4.g0a1b2c3"),
		version(4, 5*day, "0.1.9"),
		version(5, 5*day), // untagged: the collection in prune decides
	}
	tests := []struct {
		name string
		sel  stagingSelection
		want []int64
	}{
		{name: "the run's tag", sel: stagingSelection{tag: "0.2.0"}, want: []int64{1}},
		{name: "the safety net, tagged versions only", sel: stagingSelection{olderThan: 3 * day}, want: []int64{4}},
		{name: "nothing selected", sel: stagingSelection{tag: "9.9.9"}, want: []int64{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := ids(tt.sel.pick(versions, testNow)); !slices.Equal(got, tt.want) {
				t.Errorf("pick() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestRetention(t *testing.T) {
	t.Parallel()
	day := 24 * time.Hour
	versions := []packageVersion{
		version(1, 40*day, "0.1.1-dev.20261101.1.g0a1b2c3"),
		version(2, 39*day, "0.1.1-dev.20261102.2.g0a1b2c3"),
		version(3, 38*day, "0.1.1-dev.20261103.3.g0a1b2c3", "0.1.1"), // also a release: stays
		version(4, 37*day), // a platform manifest: stays
		version(5, 2*day, "0.2.1-dev.20261210.9.g0a1b2c3"),
		version(6, 50*day, "0.1.0"),
		version(7, 36*day, "0.1.1-dev.20261105.5.g0a1b2c3"),
	}
	tests := []struct {
		name string
		r    retention
		want []int64
	}{
		{name: "old snapshots beyond the newest one", r: retention{keep: 1, maxAge: 30 * day}, want: []int64{1, 2, 7}},
		{name: "the newest three stay", r: retention{keep: 3, maxAge: 30 * day}, want: []int64{1}},
		{name: "young enough", r: retention{keep: 0, maxAge: 45 * day}, want: []int64{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := ids(tt.r.pick(versions, testNow)); !slices.Equal(got, tt.want) {
				t.Errorf("pick() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestParsePackage(t *testing.T) {
	t.Parallel()
	got, err := parsePackage("oci://ghcr.io/example/staging/charts/svc")
	if err != nil || got != (packageRef{owner: "example", name: "staging/charts/svc"}) {
		t.Errorf("parsePackage() = %+v, %v", got, err)
	}
	for _, bad := range []string{"docker.io/example/svc", "ghcr.io/example", "ghcr.io//svc"} {
		if _, err := parsePackage(bad); err == nil {
			t.Errorf("parsePackage(%q) passed", bad)
		}
	}
}

// fakePackages serves the versions endpoints of the GitHub Packages API for one owner, 100 per page.
type fakePackages struct {
	mu       sync.Mutex
	packages map[string][]packageVersion
	deleted  []string
	failID   int64
}

func (f *fakePackages) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if r.Header.Get("Authorization") != "Bearer token" {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	const prefix = "/orgs/example/packages/container/"
	rest, ok := strings.CutPrefix(r.URL.EscapedPath(), prefix)
	pkgEscaped, tail, _ := strings.Cut(rest, "/versions")
	pkg := strings.ReplaceAll(pkgEscaped, "%2F", "/")
	versions, known := f.packages[pkg]
	if !ok || !known {
		http.Error(w, `{"message":"Package not found."}`, http.StatusNotFound)
		return
	}
	switch r.Method {
	case http.MethodGet:
		page, _ := strconv.Atoi(r.URL.Query().Get("page"))
		lo, hi := min((page-1)*100, len(versions)), min(page*100, len(versions))
		_ = json.NewEncoder(w).Encode(versions[lo:hi])
	case http.MethodDelete:
		id, _ := strconv.ParseInt(strings.TrimPrefix(tail, "/"), 10, 64)
		if id == f.failID {
			http.Error(w, `{"message":"cannot delete"}`, http.StatusBadRequest)
			return
		}
		f.deleted = append(f.deleted, pkg+"/"+strconv.FormatInt(id, 10))
		w.WriteHeader(http.StatusNoContent)
	default:
		http.Error(w, "method", http.StatusMethodNotAllowed)
	}
}

func TestPrune(t *testing.T) {
	t.Parallel()
	many := make([]packageVersion, 0, 150)
	for i := range 150 {
		many = append(many, version(int64(1000+i), time.Hour, "keep-"+strconv.Itoa(i)))
	}
	many = append(many, version(2000, time.Hour, "0.2.0"))
	tests := []struct {
		name        string
		dryRun      bool
		failID      int64
		wantDeleted []string
		wantOut     string
		wantErr     string
	}{
		{
			name:        "deletes across pages and packages",
			wantDeleted: []string{"staging/charts/svc/2000", "staging/svc/1", "staging/svc/2"},
			wantOut:     "deleted ghcr.io/example/staging/svc",
		},
		{name: "dry run deletes nothing", dryRun: true, wantOut: "would delete ghcr.io/example/staging/svc"},
		{
			name: "a failed deletion does not stop the others", failID: 1,
			wantDeleted: []string{"staging/charts/svc/2000", "staging/svc/2"}, wantErr: "cannot delete",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			fake := &fakePackages{failID: tt.failID, packages: map[string][]packageVersion{
				"staging/svc":        {version(1, time.Hour, "0.2.0"), version(2, time.Hour), version(3, time.Hour, "0.1.9")},
				"staging/charts/svc": many,
			}}
			srv := httptest.NewServer(fake)
			t.Cleanup(srv.Close)
			c := &packagesClient{api: srv.URL, ownerType: "orgs", token: "token", http: srv.Client()}
			repos := []string{"ghcr.io/example/staging/svc", "ghcr.io/example/staging/charts/svc", "ghcr.io/example/staging/never-pushed"}
			var out bytes.Buffer
			p := pruner{
				client: c, pick: stagingSelection{tag: "0.2.0"}.pick, links: noLinks, grace: 30 * time.Minute,
				dryRun: tt.dryRun, now: testNow, out: &out,
			}
			err := p.prune(context.Background(), repos)
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("prune() = %v, want %q", err, tt.wantErr)
				}
			} else if err != nil {
				t.Fatalf("prune() = %v", err)
			}
			slices.Sort(fake.deleted)
			if !slices.Equal(fake.deleted, tt.wantDeleted) {
				t.Errorf("deleted %v, want %v", fake.deleted, tt.wantDeleted)
			}
			if !strings.Contains(out.String(), tt.wantOut) {
				t.Errorf("output %q, want %q", out.String(), tt.wantOut)
			}
		})
	}
}

func noLinks(string, string) (links, error) { return links{}, nil }

// TestOrphans: an untagged version goes once no remaining tagged version references it, its subject is gone too, and
// it is older than the grace period; the platform manifests of a deleted index count as unreferenced.
func TestOrphans(t *testing.T) {
	t.Parallel()
	v := version
	digest := func(id int64) string { return v(id, 0).Name }
	versions := []packageVersion{
		v(1, 2*time.Hour, "0.2.0"), // deleted index, references 2 and 3
		v(2, 2*time.Hour),          // only the deleted index references it: goes
		v(3, 2*time.Hour),          // also referenced by the kept index 4: stays
		v(4, 2*time.Hour, "0.1.9"), // kept index, references 3 and 5
		v(5, 2*time.Hour),          // referenced by the kept index: stays
		v(6, 10*time.Minute),       // unreferenced but within the grace period (a push in flight): stays
		v(7, 50*time.Hour),         // unreferenced, from an aborted push: goes
		v(8, 2*time.Hour),          // an attestation of the kept index 4: stays
		v(9, 2*time.Hour),          // an attestation of the deleted index 1: goes
	}
	refs := map[string]links{
		digest(1): {children: []string{digest(2), digest(3)}},
		digest(4): {children: []string{digest(3), digest(5)}},
		digest(8): {subject: digest(4)},
		digest(9): {subject: digest(1)},
	}
	read := func(repo, d string) (links, error) {
		if repo != "ghcr.io/example/svc" {
			return links{}, errors.New("unexpected repository " + repo)
		}
		return refs[d], nil
	}
	p := pruner{links: read, grace: time.Hour, now: testNow}
	doomed := stagingSelection{tag: "0.2.0"}.pick(versions, testNow)
	got, err := p.orphans("ghcr.io/example/svc", versions, doomed)
	if err != nil || !slices.Equal(ids(got), []int64{2, 7, 9}) {
		t.Fatalf("orphans() = %v, %v, want 2, 7 and 9", ids(got), err)
	}
	p.links = func(string, string) (links, error) { return links{}, errors.New("registry down") }
	if got, err := p.orphans("ghcr.io/example/svc", versions, doomed); err == nil || len(got) != 0 {
		t.Fatalf("orphans() with unknown references = %v, %v, want none and an error", ids(got), err)
	}
	// A candidate that cannot be read stays; the others still go.
	p.links = func(_, d string) (links, error) {
		if d == digest(7) {
			return links{}, errors.New("manifest unknown")
		}
		return read("ghcr.io/example/svc", d)
	}
	if got, err := p.orphans("ghcr.io/example/svc", versions, doomed); err == nil || !slices.Equal(ids(got), []int64{2, 9}) {
		t.Fatalf("orphans() with one unreadable candidate = %v, %v, want 2 and 9 and an error", ids(got), err)
	}
}

func TestPruneReportsAPIErrors(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(&fakePackages{packages: map[string][]packageVersion{"svc": nil}})
	t.Cleanup(srv.Close)
	c := &packagesClient{api: srv.URL, ownerType: "orgs", token: "wrong", http: srv.Client()}
	p := pruner{client: c, pick: retention{keep: 1, maxAge: time.Hour}.pick, links: noLinks, now: testNow, out: &bytes.Buffer{}}
	err := p.prune(context.Background(), []string{"ghcr.io/example/svc", "docker.io/x/y"})
	if err == nil || !strings.Contains(err.Error(), "401") || !strings.Contains(err.Error(), "no ghcr.io") {
		t.Fatalf("prune() = %v, want the 401 and the bad repository", err)
	}
}
