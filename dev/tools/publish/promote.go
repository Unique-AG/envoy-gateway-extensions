package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/google/go-containerregistry/pkg/authn"
	"github.com/google/go-containerregistry/pkg/name"
	"github.com/google/go-containerregistry/pkg/v1/remote"
	"github.com/google/go-containerregistry/pkg/v1/remote/transport"
)

// registryOptions reads the registry logins of the docker CLI (docker login, or the login action of a workflow).
func registryOptions(ctx context.Context) []remote.Option {
	return []remote.Option{remote.WithContext(ctx), remote.WithAuthFromKeychain(authn.DefaultKeychain)}
}

// promotion is one artifact to promote: the staged manifest by digest and the public tag it gets.
type promotion struct {
	from name.Digest
	to   name.Tag
}

// parsePromotion reads <from>=<to>; neither reference can hold a '='.
func parsePromotion(arg string) (promotion, error) {
	from, to, ok := strings.Cut(arg, "=")
	if !ok {
		return promotion{}, fmt.Errorf("artifact %q is not <staged reference by digest>=<public tag>", arg)
	}
	src, err := name.NewDigest(from)
	if err != nil {
		return promotion{}, fmt.Errorf("source %s is no reference by digest: %w", from, err)
	}
	dst, err := name.NewTag(to)
	if err != nil {
		return promotion{}, fmt.Errorf("target %s is no tagged reference: %w", to, err)
	}
	return promotion{from: src, to: dst}, nil
}

// promote copies each staged manifest to its public tag, byte for byte, so the public names serve exactly what was
// tested. It looks up every tag before it writes any: a tag that exists on another digest, or a lookup that fails for
// another reason than a missing tag, stops the promotion with nothing written. A tag on the same digest is skipped,
// so a rerun completes a promotion that stopped halfway, and a tag is never moved. The copies follow the given order.
func promote(ps []promotion, dryRun bool, opts []remote.Option, w io.Writer) error {
	var missing []promotion
	var problems []error
	for _, p := range ps {
		have, err := remote.Head(p.to, opts...)
		switch {
		case err == nil && have.Digest.String() == p.from.DigestStr():
			if err := report(w, fmt.Sprintf("%s is %s already, skipped", p.to, p.from.DigestStr())); err != nil {
				return err
			}
		case err == nil:
			problems = append(problems, fmt.Errorf("%s exists on %s, not on %s: a published version is never moved",
				p.to, have.Digest, p.from.DigestStr()))
		case isNotFound(err):
			missing = append(missing, p)
		default:
			problems = append(problems, fmt.Errorf("look up %s: %w", p.to, err))
		}
	}
	if len(problems) > 0 {
		return fmt.Errorf("nothing copied: %w", errors.Join(problems...))
	}
	for _, p := range missing {
		if dryRun {
			if err := report(w, fmt.Sprintf("%s would be copied from %s (dry run)", p.to, p.from)); err != nil {
				return err
			}
			continue
		}
		if err := copyManifest(p, opts); err != nil {
			return err
		}
		if err := report(w, fmt.Sprintf("%s copied from %s", p.to, p.from)); err != nil {
			return err
		}
	}
	return nil
}

// copyManifest writes the manifest of p.from, an image index or a single manifest, under p.to and checks the digest.
func copyManifest(p promotion, opts []remote.Option) error {
	desc, err := remote.Get(p.from, opts...)
	if err != nil {
		return fmt.Errorf("read %s: %w", p.from, err)
	}
	if desc.MediaType.IsIndex() {
		idx, err := desc.ImageIndex()
		if err != nil {
			return fmt.Errorf("read the index %s: %w", p.from, err)
		}
		if err := remote.WriteIndex(p.to, idx, opts...); err != nil {
			return fmt.Errorf("copy %s to %s: %w", p.from, p.to, err)
		}
	} else {
		img, err := desc.Image()
		if err != nil {
			return fmt.Errorf("read the manifest %s: %w", p.from, err)
		}
		if err := remote.Write(p.to, img, opts...); err != nil {
			return fmt.Errorf("copy %s to %s: %w", p.from, p.to, err)
		}
	}
	got, err := remote.Head(p.to, opts...)
	if err != nil {
		return fmt.Errorf("check %s after the copy: %w", p.to, err)
	}
	if got.Digest.String() != p.from.DigestStr() {
		return fmt.Errorf("%s was written as %s, not %s", p.to, got.Digest, p.from.DigestStr())
	}
	return nil
}

// resolveDigest prints the digest a tag points to; the publishing steps record it right after the push.
func resolveDigest(ref string, opts []remote.Option, w io.Writer) error {
	r, err := name.ParseReference(ref)
	if err != nil {
		return fmt.Errorf("parse %s: %w", ref, err)
	}
	desc, err := remote.Head(r, opts...)
	if err != nil {
		return fmt.Errorf("look up %s: %w", ref, err)
	}
	return report(w, desc.Digest.String())
}

// manifestLinks reads, with opts, what a manifest points to: the manifests an image index references (its platform
// manifests and attestations) and the subject a referrer such as a pushed attestation names.
func manifestLinks(opts []remote.Option) linkReader {
	return func(repository, digest string) (links, error) {
		ref, err := name.NewDigest(strings.TrimPrefix(repository, "oci://") + "@" + digest)
		if err != nil {
			return links{}, fmt.Errorf("parse %s@%s: %w", repository, digest, err)
		}
		desc, err := remote.Get(ref, opts...)
		if err != nil {
			return links{}, fmt.Errorf("read %s: %w", ref, err)
		}
		var m struct {
			Manifests []struct {
				Digest string `json:"digest"`
			} `json:"manifests"`
			Subject *struct {
				Digest string `json:"digest"`
			} `json:"subject"`
		}
		if err := json.Unmarshal(desc.Manifest, &m); err != nil {
			return links{}, fmt.Errorf("parse the manifest %s: %w", ref, err)
		}
		var l links
		for _, c := range m.Manifests {
			l.children = append(l.children, c.Digest)
		}
		if m.Subject != nil {
			l.subject = m.Subject.Digest
		}
		return l, nil
	}
}

// isNotFound reports whether the registry answered that the reference does not exist.
func isNotFound(err error) bool {
	var terr *transport.Error
	return errors.As(err, &terr) && terr.StatusCode == http.StatusNotFound
}

func report(w io.Writer, line string) error {
	if _, err := fmt.Fprintln(w, line); err != nil {
		return fmt.Errorf("write the outcome: %w", err)
	}
	return nil
}
