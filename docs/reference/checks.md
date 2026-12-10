# Checks

Every quality bar of the repository, the make target that runs it and the workflow that runs it in CI. The workflows
call the same targets a developer runs, so a green `make check` predicts a green pull request. The rules a contributor
follows are in [CONTRIBUTING.md](../../CONTRIBUTING.md).

## Quality bars

| Quality bar | Make target | Workflow |
| --- | --- | --- |
| Go builds, vet, formatting (`gofmt -s`, gofumpt, goimports) and lint rules | `make go/build`, `make go/vet`, `make go/lint` | the module's workflow, job `Go (<module>)` |
| Unit tests with one rerun on failure, coverage floors | `make test/unit`, `make test/cover` | the module's workflow, job `Go (<module>)` |
| Known vulnerabilities in Go dependencies | `make go/vuln` | the module's workflow, job `Go (<module>)` |
| `go.mod` and `go.sum` are tidy and verified | `make go/tidy-check` | the module's workflow, job `Go (<module>)` |
| Fuzz targets of each module (`FUZZ_TARGETS` in its `module.mk`) | `make test/fuzz` | `Mock services` (30 s per target) |
| Every image pinned by digest is a multi-platform index | `make image/multiarch` | `Sandbox · Static checks` |
| Helm charts lint, and the local and upstream charts (Cilium, Kong, kong-plugins and the app charts) render with the sandbox values into `.tools/static` | `make static/helm`, `make static/render` | `Sandbox · Static checks` |
| Kubernetes manifests match their schemas (the web-app render is skipped: its route repeats one annotation, which the strict parser rejects) | `make static/kubeconform` | `Sandbox · Static checks` |
| Kubernetes manifests follow best practice | `make static/kube-linter` | `Sandbox · Static checks` |
| YAML style | `make static/yaml` | `Sandbox · Static checks` |
| Workflow syntax and the shell in `run:` steps | `make static/workflows` | `Sandbox · Static checks` |
| The Renovate configuration is valid | `make policy/renovate` | `Sandbox · Static checks` |
| The Dockerfile follows best practice | `make image/lint` | `Mock services` |
| No HIGH or CRITICAL image vulnerability with a fix, per platform | `make image/scan-platforms` | `Mock services` |
| Markdown references, Claude Code files, shell scripts, pins page, decision records, workflow shape, workflow names and module workflows | `make policy/repo` | `Repository · Policy` |
| No secrets in the working tree | `make policy/secrets` | `Repository · Policy` |
| Final newline, line endings, whitespace and indentation | `make policy/editorconfig` | `Repository · Policy` |
| Markdown structure | `make policy/markdown` | `Repository · Policy` |
| Actions are pinned to a commit SHA | none | `GitHub · Policies · Verify · Pinned Actions` |
| The pull request title is a Conventional Commit with a scope | none | `Gatekeeper` (`Validate PR title against conventional commit format`) |
| Gateway behaviour in a real sandbox | `make sandbox/e2e`, `make test/e2e` | `Sandbox · E2E` |

`make check` runs every target above that needs no cluster: all but `make test/fuzz`, `make image/scan` and `make image/scan-platforms`.
`make sandbox/e2e-changed BASE=origin/main` tells whether a change starts a sandbox run, and `make policy/pins` regenerates the
[pins reference](pins.md), which `make policy/repo` requires to be current.

Every target is named `<domain>/<action>` and lives in `make/<domain>.mk` (`tools`, `sandbox`, `go`, `test`, `static`
with the `image/` targets, `policy`); the root `Makefile` holds the settings, `make help` and `make check`. `make help`
lists the targets by domain from the `##` comment on each target line. `make policy/repo` fails on a document that
names a make target that does not exist.

## What `make policy/repo` verifies

`make policy/repo` is one Go program (`dev/tools/repo-check`) that reports each finding with its file and line:

| Rule | Fails when |
| --- | --- |
| References | a Markdown file names a make target that does not exist, a repository path that does not exist, or a relative link or anchor that does not resolve |
| Size budget | `CLAUDE.md` is over 120 lines or 8 KiB, or a rule file is over 60 lines |
| One entry point | `CLAUDE.md` uses an `@` import, a nested `CLAUDE.md` exists, or the files of another coding agent are tracked |
| Claude Code files | `.claude/` holds more than the rule files and a deny-only `settings.json` |
| Rule files | a rule has no valid front matter with a `paths:` list, or a pattern matches no tracked file |
| Shell scripts | a tracked file is a shell script (by name or by shebang) |
| Pins reference | `docs/reference/pins.md` differs from what `make policy/pins` generates |
| Decision records | a record is misnumbered or lacks Status, Context, Decision or Consequences |
| Workflow shape | a job has no `timeout-minutes`, a checkout (in a workflow or a composite action) does not set `persist-credentials: false`, the top-level `permissions` are missing or grant more than `contents: read`, a workflow runs on `pull_request_target` or on `pull_request` without `merge_group`, or the `ignored` list of `gatekeeper.yaml` differs from the job names of `sandbox-e2e.yaml` (matrix legs expanded) |
| Workflow names | a workflow file is not named after the kebab case of its `name:` |
| Module workflows | a Go module (a directory up to three levels deep with a `go.mod`) is not checked by `.github/actions/go-module` in exactly one workflow, or a workflow hands that action a module that does not exist |

## Workflows

| Workflow | Runs on | Required for merge |
| --- | --- | --- |
| `Repository · Policy` | every pull request, the merge queue, pushes to `main` (no path filter) | check `Repository policy` |
| `Gatekeeper` | every pull request and the merge queue | check `gatekeeper`, which waits for every other check that reports |
| `Sandbox · E2E` | pull requests (depth by label), the merge queue, on demand | check `Sandbox e2e` |
| `Mock services` | changes to `test/mock-services/`, `.hadolint.yaml`, `dev/tools/`, `go.work`, `.golangci.yml`, `Makefile`, `make/`, the workflow and `.github/actions/go-module/`; every merge group; on `main` it can publish the image | through `gatekeeper` (jobs `Go (mock-services)`, `Fuzz (mock-services)`, `Build, lint and scan`) |
| `Go · e2e`, `Go · tools` | changes to the module, `dev/tools/`, `go.work`, `.golangci.yml`, `Makefile`, `make/`, the workflow and `.github/actions/go-module/`; every merge group | through `gatekeeper` (job `Go (<module>)`) |
| `Sandbox · Static checks` | changes to the sandbox, `dev/tools/`, workflows, YAML, `Makefile` and `make/`, on pull requests and pushes to `main`; every merge group | through `gatekeeper` |
| `GitHub · Policies · Verify · Pinned Actions` | changes to workflows and actions; every merge group | through `gatekeeper` |
| `Renovate` | weekly, on demand and on a push to `main` that changes its configuration | not a pull request check |

One workflow per service: `Mock services` holds the Go checks, the fuzz targets and the image of the mock services.
A Go module that is no service has its own workflow, `go-<name>.yaml` after the last segment of its path. Every Go
job runs the composite action `.github/actions/go-module`, and `make policy/repo` makes sure each module is in exactly
one workflow. A workflow that a path filter skips reports no check, and `gatekeeper` waits only for the checks that
report, so none of them is required on its own.

The end-to-end depth, the labels `e2e/tests-full` and `e2e/setups-all`, and what each run starts are described in
[CI in dev/sandbox/README.md](../../dev/sandbox/README.md#ci). The repository settings that make a check required are listed
in [CONTRIBUTING.md](../../CONTRIBUTING.md#repository-settings).
