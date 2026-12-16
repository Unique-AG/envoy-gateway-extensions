# Checks

Every quality bar of the repository and the make target that runs it. The workflows call the same targets a developer
runs, so a green `make check` predicts a green pull request; which workflow runs a target is in the workflow files
under `.github/workflows/`. The rules a contributor follows are in [contributing guide](../../CONTRIBUTING.md).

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
| The pull request title, and in the merge queue each commit subject, is a Conventional Commit with a type and scope from [CONTRIBUTING.md](../../CONTRIBUTING.md#title-convention) | `make policy/pr-title` (`PR_TITLE` or `PR_RANGE` in the environment) |
| Gateway behaviour in a real sandbox | `make sandbox/start`, `make test/e2e` |
| Whether the change needs an end-to-end run, a Zitadel scenario or the Envoy Gateway and combined scenarios | `make sandbox/e2e-changed`, `make sandbox/zitadel-changed`, `make sandbox/envoy-changed` |

`make check` runs every target above that needs no cluster, image build or long run; its prerequisites in the root
`Makefile` are the authoritative list. `make policy/pins` regenerates the [pins reference](pins.md) and the index of
[documentation index](../INDEX.md), which `make policy/repo` requires to be current.

Every target is named `<domain>/<action>` and lives in `make/<domain>.mk`; the root `Makefile` holds the settings,
`make help` and `make check`. `make help` lists the targets by domain from the `##` comment on each target line.

## What `make policy/repo` verifies

`make policy/repo` is one Go program (`dev/tools/repo-check`) that reports each finding with its file, line and rule;
each check function states its rule. In short:

| Rule | Fails when |
| --- | --- |
| References | a Markdown file names a make target that does not exist, a repository path that does not exist, or a relative link or anchor that does not resolve |
| Size budget | `CLAUDE.md` or a rule file is over its budget |
| One entry point | `CLAUDE.md` uses an `@` import, a nested `CLAUDE.md` exists, or the files of another coding agent are tracked |
| Claude Code files | `.claude/` holds more than the rule files and a deny-only `settings.json` |
| Rule files | a rule has no valid front matter with a `paths:` list, or a pattern matches no tracked file |
| Identifiers | any file holds the shape of a company domain, an Atlassian host, an issue key, a private registry host (Azure, AWS, Google) or a GitOps infrastructure path; the finding names the kind and the line, never the match. The patterns describe shapes only and are in `dev/tools/repo-check/identifiers.go`; no file is exempt |
| Shell scripts | a tracked file is a shell script (by name or by shebang) |
| Chart sources and platforms | a `*_CHART_VERSION` pin has no `*_CHART_REPO` that its Renovate comment names, a workflow or action spells out a platform (`linux/amd64`) instead of taking it from `make image/meta`, or the Gateway reference of `GATEWAY_REF` is spelled out outside `settings.env` |
| Pins reference | `docs/reference/pins.md` differs from what `make policy/pins` generates |
| Documentation site manifest | `docs/site.yaml` lists a page that does not exist or lacks an audience or a kind, a Markdown file under `docs/` is not listed, or the index of `docs/INDEX.md` differs from what `make policy/pins` generates |
| Decision records | a record is misnumbered or lacks Status, Context, Decision or Consequences |
| Workflow shape | a workflow breaks the requirements of [CONTRIBUTING.md](../../CONTRIBUTING.md#workflow-requirements) that actionlint does not check, or the `ignored` list of the gatekeeper differs from the job names of the end-to-end workflow |
| Workflow names | a workflow file is not named after the kebab case of its `name:` |
| Module workflows | a Go module is not checked by `.github/actions/go-module` in exactly one workflow, or a workflow hands that action a module that does not exist |
| Diagrams | an SVG file is not well-formed XML, has no viewBox, no title or no description, or holds a script, an event handler or a reference to anything outside the file |

## Workflows

One workflow per service holds its Go checks, fuzz targets and image; the service's workflow also checks the charts.
Publishing has workflows of its own: `Release please` keeps the release pull request, `Release` and `Snapshot` start
a publication when the release pull request is merged and on every other change to `main` that touches what is
published, both through the reusable `Publish`, which checks that the merge queue tested the commit, then builds,
scans, tests in the sandbox and promotes, and `Registry cleanup` prunes old snapshots and staging packages each week;
the [publishing guide](../how-to/publish.md) describes them. A Go module that is no service has its own
workflow, `go-<name>.yaml` after the last segment of its path. The Go checks of a module run the composite action
`.github/actions/go-module`, and `make policy/repo` makes sure each module is in exactly one workflow. A workflow that
a path filter skips reports no check, and `gatekeeper` waits only for the checks that report, so none of them is
required on its own.

The end-to-end depth, the label `e2e/tests-full`, the identity provider (mock or Zitadel) of each scenario
and what each run starts are described in
[CI in dev/sandbox/README.md](../../dev/sandbox/README.md#ci). Every scenario runs with the default `MONITORING=off`, so
the [monitoring stage](../../dev/sandbox/README.md#monitoring), its scrapes and its dashboards are proven only by a
local run with `MONITORING=on`, never in CI. What the checks have shown about the
gateways is in the [evidence](evidence.md). The repository settings that make a check required are listed
in [repository settings page](../../.github/REPOSITORY_SETTINGS.md).

### Caching

Every job that sets up Go runs `.github/actions/go-setup`, which restores the Go module and build caches (the build
cache also holds the binaries `go tool` runs), the golangci-lint cache and the sandbox CLIs in `.tools/bin`. The key
of an entry names the runner, a purpose per kind of job, the Go version and a hash of the job's `go.sum` files and the
sandbox tool pins; without an exact hit the newest entry of the same purpose is restored.

Only a push to `main` saves an entry, once the job has succeeded, and every branch can read the entries of the
default branch. Pull requests, forks and merge queue runs restore but never save, so code that is not reviewed and
merged cannot put anything into a cache that another run reads. The publishing jobs restore nothing. Each purpose is
saved by a workflow that runs on `main` and builds it; the end-to-end workflow runs its default scenario on `main` only
when the cache key changes. The yamllint venv of the static checks follows the same rule; Docker layers are not cached.
