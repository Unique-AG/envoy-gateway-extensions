# Checks

Every quality bar of the repository, the make target that runs it and the workflow that runs it in CI. The workflows
call the same targets a developer runs, so a green `make check` predicts a green pull request. The rules a contributor
follows are in [CONTRIBUTING.md](../../CONTRIBUTING.md).

## Quality bars

| Quality bar | Make target | Workflow |
| --- | --- | --- |
| Go builds, vet, formatting (`gofmt -s`, gofumpt, goimports) and lint rules | `make build`, `make vet`, `make lint` | the module's workflow, job `Go (<module>)` |
| Unit tests with one rerun on failure, coverage floors | `make unit`, `make cover` | the module's workflow, job `Go (<module>)` |
| Known vulnerabilities in Go dependencies | `make vuln` | the module's workflow, job `Go (<module>)` |
| `go.mod` and `go.sum` are tidy and verified | `make tidy-check` | the module's workflow, job `Go (<module>)` |
| Fuzz targets of each module (`FUZZ_TARGETS` in its `module.mk`) | `make fuzz` | `Mock services` (30 s per target) |
| Every image pinned by digest is a multi-platform index | `make images-multiarch` | `Sandbox · Static checks` |
| Helm charts lint and render | `make helm-lint` | `Sandbox · Static checks` |
| Kubernetes manifests match their schemas | `make kubeconform` | `Sandbox · Static checks` |
| Kubernetes manifests follow best practice | `make kube-linter` | `Sandbox · Static checks` |
| YAML style | `make yamllint` | `Sandbox · Static checks` |
| Workflow syntax and the shell in `run:` steps | `make workflow-lint` | `Sandbox · Static checks` |
| The Renovate configuration is valid | `make renovate-check` | `Sandbox · Static checks` |
| The Dockerfile follows best practice | `make image-lint` | `Mock services` |
| No HIGH or CRITICAL image vulnerability with a fix, per platform | `make image-scan-platforms` | `Mock services` |
| Markdown references, Claude Code files, shell scripts, pins page, decision records, workflow names and module workflows | `make repo-check` | `Repository · Policy` |
| No secrets in the working tree | `make secret-scan` | `Repository · Policy` |
| Final newline, line endings, whitespace and indentation | `make editorconfig-check` | `Repository · Policy` |
| Markdown structure | `make markdown-lint` | `Repository · Policy` |
| Actions are pinned to a commit SHA | none | `GitHub · Policies · Verify · Pinned Actions` |
| The pull request title is a Conventional Commit with a scope | none | `Gatekeeper` (`Validate PR title against conventional commit format`) |
| Gateway behaviour in a real sandbox | `make ci`, `make test` | `Sandbox · E2E` |

`make check` runs every target above that needs no cluster, except `make fuzz` and `make image-scan-platforms`.
`make e2e-changed BASE=origin/main` tells whether a change starts a sandbox run, and `make docs` regenerates the
[pins reference](pins.md), which `make repo-check` requires to be current.

## What `make repo-check` verifies

`make repo-check` is one Go program (`dev/tools/repo-check`) that reports each finding with its file and line:

| Rule | Fails when |
| --- | --- |
| References | a Markdown file names a make target that does not exist, a repository path that does not exist, or a relative link or anchor that does not resolve |
| Size budget | `CLAUDE.md` is over 120 lines or 8 KiB, or a rule file is over 60 lines |
| One entry point | `CLAUDE.md` uses an `@` import, a nested `CLAUDE.md` exists, or the files of another coding agent are tracked |
| Claude Code files | `.claude/` holds more than the rule files and a deny-only `settings.json` |
| Rule files | a rule has no valid front matter with a `paths:` list, or a pattern matches no tracked file |
| Shell scripts | a tracked file is a shell script (by name or by shebang) |
| Pins reference | `docs/reference/pins.md` differs from what `make docs` generates |
| Decision records | a record is misnumbered or lacks Status, Context, Decision or Consequences |
| Workflow names | a workflow file is not named after the kebab case of its `name:` |
| Module workflows | a Go module (a directory up to three levels deep with a `go.mod`) is not checked by `.github/actions/go-module` in exactly one workflow, or a workflow hands that action a module that does not exist |

## Workflows

| Workflow | Runs on | Required for merge |
| --- | --- | --- |
| `Repository · Policy` | every pull request, the merge queue, pushes to `main` (no path filter) | check `Repository policy` |
| `Gatekeeper` | every pull request and the merge queue | check `gatekeeper`, which waits for every other check that reports |
| `Sandbox · E2E` | pull requests (depth by label), the merge queue, on demand | check `Sandbox e2e` |
| `Mock services` | changes to `test/mock-services/`, `.hadolint.yaml`, `dev/tools/`, `go.work`, `.golangci.yml`, `Makefile`, the workflow and `.github/actions/go-module/`; every merge group; on `main` it can publish the image | through `gatekeeper` (jobs `Go (mock-services)`, `Fuzz (mock-services)`, `Build, lint and scan`) |
| `Go · e2e`, `Go · tools` | changes to the module, `dev/tools/`, `go.work`, `.golangci.yml`, `Makefile`, the workflow and `.github/actions/go-module/`; every merge group | through `gatekeeper` (job `Go (<module>)`) |
| `Sandbox · Static checks` | changes to the sandbox, `dev/tools/`, workflows, YAML and `Makefile` | through `gatekeeper` |
| `GitHub · Policies · Verify · Pinned Actions` | changes to workflows and actions | through `gatekeeper` |
| `Renovate` | weekly, on demand and on a push to `main` that changes its configuration | not a pull request check |

One workflow per service: `Mock services` holds the Go checks, the fuzz targets and the image of the mock services.
A Go module that is no service has its own workflow, `go-<name>.yaml` after the last segment of its path. Every Go
job runs the composite action `.github/actions/go-module`, and `make repo-check` makes sure each module is in exactly
one workflow. A workflow that a path filter skips reports no check, and `gatekeeper` waits only for the checks that
report, so none of them is required on its own.

The end-to-end depth, the labels `e2e/tests-full` and `e2e/setups-all`, and what each run starts are described in
[CI in dev/sandbox/README.md](../../dev/sandbox/README.md#ci). The repository settings that make a check required are listed
in [CONTRIBUTING.md](../../CONTRIBUTING.md#repository-settings).
