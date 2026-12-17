# Checks

Every quality bar of the repository and the make target that runs it. The workflows call the same targets you run, so
a green `make check` predicts a green pull request. The rules a contributor follows are in the
[contributing guide](../../CONTRIBUTING.md).

## Quality bars

| Quality bar | Make target |
| --- | --- |
| Go builds, vet, formatting and lint rules (`.golangci.yml`) | `make go/build`, `make go/vet`, `make go/lint` |
| Unit tests with one rerun on failure, coverage floors | `make test/unit`, `make test/cover` |
| Known vulnerabilities in Go dependencies | `make go/vuln` |
| `go.mod` and `go.sum` are tidy and verified | `make go/tidy-check` |
| Fuzz targets of each module (`FUZZ_TARGETS` in its `module.mk`) | `make test/fuzz` |
| Benchmarks of each module run, without a threshold; benchstat compares two runs | `make test/bench`, `make test/bench-compare` |
| The ext-authz service behind a real Envoy, configured as Envoy Gateway renders it (needs Docker) | `make test/envoy` |
| Every image pinned by digest is a multi-platform index | `make image/multiarch` |
| The charts under `charts/` lint strictly, render with each values file and match the Kubernetes and Envoy Gateway schemas | `make charts/check` |
| The charts' helm-unittest suites pass: refused values, rendered objects, the timeout budget | `make charts/unittest` (in `make charts/check`) |
| The service chart's values schema and the service README's key tables match the configuration's declarations | `make generate/config-check` (in `make charts/check`; `make generate/config` rewrites them) |
| Helm charts lint, and every release Tilt installs renders with the values Tilt passes (a render plan of the Tiltfile, per CNI, gateway and identity provider module; a release missing from it fails) into `.tools/static` | `make static/helm`, `make static/render` |
| Kubernetes manifests match their schemas | `make static/kubeconform` |
| Kubernetes manifests follow best practice | `make static/kube-linter` |
| YAML style | `make static/yaml` |
| Workflow syntax and the shell in `run:` steps | `make static/workflows` |
| The Renovate configuration is valid | `make policy/renovate` |
| The Dockerfile follows best practice | `make image/lint` |
| No HIGH or CRITICAL image vulnerability with a fix, per platform (`IMAGE_MODULE` picks the image) | `make image/scan-platforms` |
| Repository rules that no other linter covers ([below](#what-make-policyrepo-verifies)) | `make policy/repo` |
| No secrets in the working tree | `make policy/secrets` |
| Final newline, line endings, whitespace and indentation | `make policy/editorconfig` |
| Markdown structure | `make policy/markdown` |
| The documentation site builds, no link or anchor is broken and no page requests another host | `make docs/check` |
| Actions are pinned to a commit SHA | none: the pinned-actions workflow |
| The pull request title, and in the merge queue each commit subject, is a Conventional Commit with a type and scope from the [title convention](../../CONTRIBUTING.md#title-convention) | `make policy/pr-title` (`PR_TITLE` or `PR_RANGE` in the environment) |
| Gateway behaviour in a real sandbox | `make sandbox/start`, `make test/e2e` |
| Whether the change needs an end-to-end run, a Zitadel scenario or the Envoy Gateway and combined scenarios | `make sandbox/e2e-changed`, `make sandbox/zitadel-changed`, `make sandbox/envoy-changed` |

- `make check` runs every target above that needs no cluster, image build or long run.
- `make policy/pins` regenerates the [pins reference](pins.md) and the [documentation index](../INDEX.md).
  `make policy/repo` fails while they are stale.
- Every target is named `<domain>/<action>`. `make help` lists them all.

## What `make policy/repo` verifies

`make policy/repo` reports each finding with its file, line and rule:

| Rule | Fails when |
| --- | --- |
| References | a Markdown file names a make target that does not exist, a repository path that does not exist, or a relative link or anchor that does not resolve |
| Size budget | `CLAUDE.md` or a rule file is over its budget |
| One entry point | `CLAUDE.md` uses an `@` import, a nested `CLAUDE.md` exists, or the files of another coding agent are tracked |
| Claude Code files | `.claude/` holds more than the rule files and a deny-only `settings.json` |
| Rule files | a rule has no valid front matter with a `paths:` list, or a pattern matches no tracked file |
| Identifiers | any file holds the shape of a company domain, an Atlassian host, an issue key, a private registry host or a GitOps infrastructure path; the finding names the kind and the line, never the match, and no file is exempt |
| Shell scripts | a tracked file is a shell script (by name or by shebang) |
| Chart sources and platforms | a `*_CHART_VERSION` pin has no `*_CHART_REPO` that its Renovate comment names, a workflow or action spells out a platform (`linux/amd64`) instead of taking it from `make image/meta`, or the Gateway reference of `GATEWAY_REF` is spelled out outside `settings.env` |
| Pins reference | `docs/reference/pins.md` differs from what `make policy/pins` generates |
| Documentation site manifest | `docs/site.yaml` lists a page that does not exist or lacks an audience or a kind, a Markdown file under `docs/` is not listed, or the index of `docs/INDEX.md` differs from what `make policy/pins` generates |
| Decision records | a record is misnumbered or lacks Status, Context, Decision or Consequences |
| Workflow shape | a workflow breaks the [workflow requirements](../../CONTRIBUTING.md#workflow-requirements) that actionlint does not check, or the `ignored` list of the gatekeeper differs from the job names of the end-to-end workflow |
| Workflow names | a workflow file is not named after the kebab case of its `name:` |
| Module workflows | a Go module is not checked by `.github/actions/go-module` in exactly one workflow, or a workflow hands that action a module that does not exist |
| Diagrams | an SVG file is not well-formed XML, has no viewBox, no title or no description, or holds a script, an event handler or a reference to anything outside the file |

## Workflows

- One workflow per service holds its Go checks, fuzz targets and image. The service's workflow also checks the charts.
- A Go module that is no service has its own workflow, `go-<name>.yaml`, named after the last segment of its path.
- `make policy/repo` makes sure each Go module is checked by exactly one workflow.
- Publishing has workflows of its own. The [publishing notes](../../.github/PUBLISHING.md) describe them.
- A workflow that a path filter skips reports no check. `gatekeeper` waits only for the checks that report, so none of
  them is required on its own.

The end-to-end runs, their depth and their scenarios are in [CI](../../dev/sandbox/README.md#ci). CI runs without
[monitoring](../../dev/sandbox/README.md#monitoring), so only a local run proves the dashboards. The settings that make
a check required are in the [repository settings](../../.github/REPOSITORY_SETTINGS.md). What the checks have shown is
in the [evidence](evidence.md).

### Caching

Every job that sets up Go uses `.github/actions/go-setup`. It restores the Go caches, the lint cache and the sandbox
tools.

- Only a successful push to `main` saves a cache entry. Every branch can read the entries of `main`.
- Pull requests, forks and merge queue runs restore but never save. Unreviewed code cannot fill a cache another run
  reads.
- The publishing jobs restore nothing. Docker layers are not cached.

<details><summary>Details</summary>

The key of an entry names the runner, the purpose of the job, the Go version and a hash of the `go.sum` files and the
tool pins. Without an exact hit, the newest entry of the same purpose is restored. Each purpose is saved by a workflow
that runs on `main`. The end-to-end workflow runs its default scenario on `main` only when the cache key changes.

</details>
