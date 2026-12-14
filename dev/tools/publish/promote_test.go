package main

import (
	"bytes"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/go-containerregistry/pkg/name"
	"github.com/google/go-containerregistry/pkg/registry"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/mutate"
	"github.com/google/go-containerregistry/pkg/v1/random"
	"github.com/google/go-containerregistry/pkg/v1/remote"
	"github.com/google/go-containerregistry/pkg/v1/types"
)

// testRegistry starts an in-memory registry; fail answers 500 to every request whose path contains it.
func testRegistry(t *testing.T, fail string) string {
	t.Helper()
	reg := registry.New(registry.Logger(log.New(io.Discard, "", 0)))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if fail != "" && strings.Contains(r.URL.Path, fail) {
			http.Error(w, "unavailable", http.StatusInternalServerError)
			return
		}
		reg.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	return strings.TrimPrefix(srv.URL, "http://")
}

// push writes an artifact under ref and returns its digest.
func push(t *testing.T, ref string, index bool) v1.Hash {
	t.Helper()
	tag, err := name.NewTag(ref)
	if err != nil {
		t.Fatal(err)
	}
	if index {
		idx, err := random.Index(64, 1, 2)
		if err != nil {
			t.Fatal(err)
		}
		if err := remote.WriteIndex(tag, idx); err != nil {
			t.Fatal(err)
		}
		d, err := idx.Digest()
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	img, err := random.Image(64, 1)
	if err != nil {
		t.Fatal(err)
	}
	if err := remote.Write(tag, img); err != nil {
		t.Fatal(err)
	}
	d, err := img.Digest()
	if err != nil {
		t.Fatal(err)
	}
	return d
}

// promotions parses <from>=<to> pairs for promote.
func promotions(t *testing.T, pairs ...string) []promotion {
	t.Helper()
	ps := make([]promotion, 0, len(pairs))
	for _, a := range pairs {
		p, err := parsePromotion(a)
		if err != nil {
			t.Fatal(err)
		}
		ps = append(ps, p)
	}
	return ps
}

// tagDigest returns the digest ref points to, or "" when the tag is missing.
func tagDigest(t *testing.T, ref string) string {
	t.Helper()
	tag, err := name.NewTag(ref)
	if err != nil {
		t.Fatal(err)
	}
	desc, err := remote.Head(tag)
	if isNotFound(err) {
		return ""
	}
	if err != nil {
		t.Fatal(err)
	}
	return desc.Digest.String()
}

func TestPromote(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name       string
		index      bool
		existing   bool // the public tag points to another artifact
		again      bool // the public tag points to the same artifact
		dryRun     bool
		fail       string
		wantOut    string
		wantErr    string
		wantCopied bool
	}{
		{name: "index is copied", index: true, wantOut: "copied from", wantCopied: true},
		{name: "chart manifest is copied", wantOut: "copied from", wantCopied: true},
		{name: "same digest is skipped", index: true, again: true, wantOut: "already, skipped", wantCopied: true},
		{name: "other digest fails", existing: true, wantErr: "never moved"},
		{name: "dry run writes nothing", index: true, dryRun: true, wantOut: "dry run"},
		{name: "failed lookup stops", fail: "/public/svc/manifests/", wantErr: "nothing copied"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			host := testRegistry(t, tt.fail)
			digest := push(t, host+"/staging/svc:0.2.0", tt.index)
			to := host + "/public/svc:0.2.0"
			ps := promotions(t, host+"/staging/svc@"+digest.String()+"="+to)
			if tt.existing {
				push(t, to, false)
			}
			if tt.again {
				if err := promote(ps, false, nil, &bytes.Buffer{}); err != nil {
					t.Fatalf("first promote() = %v", err)
				}
			}
			var out bytes.Buffer
			err := promote(ps, tt.dryRun, nil, &out)
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("promote() = %v, want an error containing %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("promote() = %v", err)
			}
			if !strings.Contains(out.String(), tt.wantOut) {
				t.Errorf("output %q, want %q", out.String(), tt.wantOut)
			}
			got := tagDigest(t, to)
			switch {
			case tt.wantCopied && got != digest.String():
				t.Errorf("public tag on %q, want %s", got, digest)
			case !tt.wantCopied && got != "":
				t.Errorf("public tag exists after a dry run: %s", got)
			}
		})
	}
}

// TestPromoteSeveral covers a rerun after a promotion stopped halfway: the image was copied, the charts were not.
func TestPromoteSeveral(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		image    string // what the public image tag holds before: "", "same" or "other"
		umbrella string // the same for the umbrella chart
		wantErr  string
		wantOut  []string
	}{
		{name: "fresh promotion copies all", wantOut: []string{"svc:0.2.0 copied", "chart:0.2.0 copied", "umbrella:0.2.0 copied"}},
		{
			name: "rerun completes a half promotion", image: "same",
			wantOut: []string{"svc:0.2.0 is sha256:", "chart:0.2.0 copied", "umbrella:0.2.0 copied"},
		},
		{name: "a moved image stops before any chart", image: "other", wantErr: "svc:0.2.0 exists on"},
		{name: "a moved last chart stops before the image", umbrella: "other", wantErr: "umbrella:0.2.0 exists on"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			host := testRegistry(t, "")
			names := []string{"svc", "chart", "umbrella"}
			digests := map[string]v1.Hash{}
			pairs := make([]string, 0, len(names))
			for i, n := range names {
				digests[n] = push(t, host+"/staging/"+n+":0.2.0", i == 0)
				pairs = append(pairs, host+"/staging/"+n+"@"+digests[n].String()+"="+host+"/public/"+n+":0.2.0")
			}
			ps := promotions(t, pairs...)
			for n, state := range map[string]string{"svc": tt.image, "umbrella": tt.umbrella} {
				switch state {
				case "same":
					if err := promote(ps[:1], false, nil, &bytes.Buffer{}); err != nil {
						t.Fatal(err)
					}
				case "other":
					push(t, host+"/public/"+n+":0.2.0", false)
				}
			}
			before := map[string]string{}
			for _, n := range names {
				before[n] = tagDigest(t, host+"/public/"+n+":0.2.0")
			}
			var out bytes.Buffer
			err := promote(ps, false, nil, &out)
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) || !strings.Contains(err.Error(), "nothing copied") {
					t.Fatalf("promote() = %v, want an error containing %q", err, tt.wantErr)
				}
				for _, n := range names {
					if got := tagDigest(t, host+"/public/"+n+":0.2.0"); got != before[n] {
						t.Errorf("%s changed from %q to %q although the promotion failed", n, before[n], got)
					}
				}
				return
			}
			if err != nil {
				t.Fatalf("promote() = %v", err)
			}
			for _, n := range names {
				if got := tagDigest(t, host+"/public/"+n+":0.2.0"); got != digests[n].String() {
					t.Errorf("public %s on %q, want %s", n, got, digests[n])
				}
			}
			lines := strings.Split(strings.TrimSpace(out.String()), "\n")
			if len(lines) != len(tt.wantOut) {
				t.Fatalf("output %q, want %d lines", out.String(), len(tt.wantOut))
			}
			for i, want := range tt.wantOut {
				if !strings.Contains(lines[i], want) {
					t.Errorf("line %d = %q, want %q", i, lines[i], want)
				}
			}
		})
	}
}

func TestParsePromotion(t *testing.T) {
	t.Parallel()
	for _, arg := range []string{
		"ghcr.io/example/staging/svc@" + testDigest,
		"ghcr.io/example/staging/svc:0.2.0=ghcr.io/example/svc:0.2.0",
		"ghcr.io/example/staging/svc@" + testDigest + "=ghcr.io/example/svc@" + testDigest,
	} {
		if _, err := parsePromotion(arg); err == nil {
			t.Errorf("parsePromotion(%s) passed", arg)
		}
	}
}

func TestResolveDigest(t *testing.T) {
	t.Parallel()
	host := testRegistry(t, "")
	digest := push(t, host+"/staging/chart:0.2.0", false)
	var out bytes.Buffer
	if err := resolveDigest(host+"/staging/chart:0.2.0", nil, &out); err != nil {
		t.Fatalf("resolveDigest() = %v", err)
	}
	if strings.TrimSpace(out.String()) != digest.String() {
		t.Errorf("resolveDigest() printed %q, want %s", out.String(), digest)
	}
	if err := resolveDigest(host+"/staging/chart:missing", nil, &out); err == nil {
		t.Error("resolveDigest() of a missing tag passed")
	}
}

func TestManifestLinks(t *testing.T) {
	t.Parallel()
	host := testRegistry(t, "")
	idx := push(t, host+"/svc:index", true)
	img := push(t, host+"/svc:image", false)
	read := manifestLinks(nil)
	l, err := read("oci://"+host+"/svc", idx.String())
	if err != nil || len(l.children) != 2 || !strings.HasPrefix(l.children[0], "sha256:") || l.subject != "" {
		t.Fatalf("links of the index = %+v, %v, want its two manifests", l, err)
	}
	if l, err := read(host+"/svc", img.String()); err != nil || len(l.children) != 0 || l.subject != "" {
		t.Fatalf("links of an image = %+v, %v, want none", l, err)
	}
	// An attestation pushed as a referrer names the image as its subject.
	att, err := random.Image(64, 1)
	if err != nil {
		t.Fatal(err)
	}
	referrer, ok := mutate.Subject(att, v1.Descriptor{MediaType: types.OCIManifestSchema1, Digest: img, Size: 1}).(v1.Image)
	if !ok {
		t.Fatal("mutate.Subject of an image is no image")
	}
	ref, err := name.NewTag(host + "/svc:attestation")
	if err != nil {
		t.Fatal(err)
	}
	if err := remote.Write(ref, referrer); err != nil {
		t.Fatal(err)
	}
	d, err := referrer.Digest()
	if err != nil {
		t.Fatal(err)
	}
	if l, err := read(host+"/svc", d.String()); err != nil || l.subject != img.String() {
		t.Fatalf("links of a referrer = %+v, %v, want the subject %s", l, err, img)
	}
	if _, err := read(host+"/svc", "sha256:"+strings.Repeat("0", 64)); err == nil {
		t.Fatal("links of a missing manifest: want an error")
	}
}
