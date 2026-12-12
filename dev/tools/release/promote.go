package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"

	"github.com/google/go-containerregistry/pkg/authn"
	"github.com/google/go-containerregistry/pkg/name"
	"github.com/google/go-containerregistry/pkg/v1/remote"
	"github.com/google/go-containerregistry/pkg/v1/remote/transport"
)

// registryOptions reads the registry logins of the docker CLI (docker login, or the login action of a workflow).
func registryOptions(ctx context.Context) []remote.Option {
	return []remote.Option{remote.WithContext(ctx), remote.WithAuthFromKeychain(authn.DefaultKeychain)}
}

// promote copies the manifest from (a reference by digest) to the tag to, byte for byte, so the public name serves
// exactly what was tested. A tag that exists is never moved: on the same digest the copy is skipped, on another digest
// promote fails, and a lookup that fails for another reason than a missing tag stops before anything is written.
func promote(from, to string, dryRun bool, opts []remote.Option, w io.Writer) error {
	src, err := name.NewDigest(from)
	if err != nil {
		return fmt.Errorf("source %s is no reference by digest: %w", from, err)
	}
	dst, err := name.NewTag(to)
	if err != nil {
		return fmt.Errorf("target %s is no tagged reference: %w", to, err)
	}
	have, err := remote.Head(dst, opts...)
	switch {
	case err == nil && have.Digest.String() == src.DigestStr():
		return report(w, fmt.Sprintf("%s is %s already, skipped", to, src.DigestStr()))
	case err == nil:
		return fmt.Errorf("%s exists on %s, not on %s: a published version is never moved", to, have.Digest, src.DigestStr())
	case !isNotFound(err):
		return fmt.Errorf("look up %s (left untouched): %w", to, err)
	}
	if dryRun {
		return report(w, fmt.Sprintf("%s would be copied from %s (dry run)", to, from))
	}
	desc, err := remote.Get(src, opts...)
	if err != nil {
		return fmt.Errorf("read %s: %w", from, err)
	}
	if desc.MediaType.IsIndex() {
		idx, err := desc.ImageIndex()
		if err != nil {
			return fmt.Errorf("read the index %s: %w", from, err)
		}
		err = remote.WriteIndex(dst, idx, opts...)
		if err != nil {
			return fmt.Errorf("copy %s to %s: %w", from, to, err)
		}
	} else {
		img, err := desc.Image()
		if err != nil {
			return fmt.Errorf("read the manifest %s: %w", from, err)
		}
		if err := remote.Write(dst, img, opts...); err != nil {
			return fmt.Errorf("copy %s to %s: %w", from, to, err)
		}
	}
	got, err := remote.Head(dst, opts...)
	if err != nil {
		return fmt.Errorf("check %s after the copy: %w", to, err)
	}
	if got.Digest.String() != src.DigestStr() {
		return fmt.Errorf("%s was written as %s, not %s", to, got.Digest, src.DigestStr())
	}
	return report(w, fmt.Sprintf("%s copied from %s", to, from))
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
