---
paths:
  - "**/go.mod"
  - "dev/sandbox/config/settings.env"
  - "dev/sandbox/config/tools.env"
  - "Makefile"
  - "make/*.mk"
  - ".github/renovate.json5"
  - "**/Dockerfile"
---

# Dependencies and pins

Renovate is the only updater (`.github/renovate.json5`). Do not bump versions by hand in a feature change.

Judgment rules:

- A new pin in `dev/sandbox/config/settings.env`, `dev/sandbox/config/tools.env` or `make/*.mk` gets a
  `# renovate: datasource=... depName=...` comment on the line directly above its `KEY=value` line; the custom
  managers of `.github/renovate.json5` read only that shape. Then run `make policy/pins`.
- An image is pinned as `name:tag@sha256:<digest>`, and the digest is the multi-platform index, not one platform's
  manifest (`docker buildx imagetools inspect <image>` shows it).
- A Go developer tool goes into `dev/tools/go.mod` as a `tool` line; a CLI the sandbox needs goes into
  `dev/sandbox/config/tools.env`, which `make tools/install` installs with checksum verification. Neither file's header
  lists the tools it pins, and no other file repeats that list.
- A pin that cannot carry an annotation, such as `GATEWAY_API_CRDS_SHA256`, says next to it what updates it together
  with its partner.
- A new Renovate custom manager or package rule gets a `description` that says why it exists.

Left to the tools:

- Multi-platform digests: `make image/multiarch` (in `make static`).
- Renovate config validity: `make policy/renovate`.
- `go.mod` and `go.sum` tidy and verified: `make go/tidy-check`.
- The pins page `docs/reference/pins.md` is in step with the annotations: `make policy/repo`.
