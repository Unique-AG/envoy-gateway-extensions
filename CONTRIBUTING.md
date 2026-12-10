# Contributing

Thank you for your interest in `envoy-gateway-extensions`. This document describes how to propose changes and which requirements a pull request must meet.

## Development

The repository contains extensions for Envoy Gateway. The first extension is an external authorization service written in Go. Test your changes before you request a review. GitHub Actions run the repository checks on every pull request.

Run `make check` before you push: it runs every check that needs no cluster, the ones CI runs on a pull request. Individual checks:

- Go code: `make go/lint go/vet test/unit test/cover go/vuln go/tidy-check`. `make go/lint-fix` applies the formatters.
- Sandbox, charts, manifests or workflows: `make static`.
- Markdown, secrets, editor settings and the Claude Code files: `make policy/repo policy/secrets policy/editorconfig policy/markdown`.
- Whether a change starts the end-to-end run: `make sandbox/e2e-changed BASE=origin/main`.

A new Go module needs no change to a shared file. Create a directory with its `go.mod`, at most three levels deep (`services/<name>/`, `test/<name>/`, `dev/<name>/`), and add it to `go.work` unless it must stay outside the workspace, as `dev/tools/` does (`go.work` is for editors only: every per-module make target runs with `GOWORK=off`); when it needs more than the defaults, add a `module.mk` copied from [test/mock-services/module.mk](./test/mock-services/module.mk). Then run its checks in exactly one workflow: a module that belongs to a service gets a `Go (<name>)` job with the action `.github/actions/go-module` in that service's workflow (as `test/mock-services` in `mock-services.yaml`); any other module gets a copy of `.github/workflows/go-tools.yaml` with name `Go · <name>`, file `go-<name>.yaml` (`<name>` is the last segment of the module path), its own paths and `module: <module path>`. `make policy/repo` fails while a module has no workflow, has two, or a workflow names a module that does not exist.

Do not lower a coverage floor or add a linter exclusion without a reason. A linter exclusion carries its reason in a comment next to it (`.golangci.yml`, `.kube-linter.yaml` annotations, `.yamllint.yaml`, `.gitleaks.toml`, `.markdownlint-cli2.yaml`).

Change the documentation in the same pull request as the behaviour it describes. `make policy/repo` fails on a make target, path, link or anchor in any Markdown file that no longer exists, and on a stale [pins reference](./docs/reference/pins.md): run `make policy/pins` after you change a pin. The documentation is indexed in [docs/README.md](./docs/README.md). A choice that is costly to reverse gets a [decision record](./docs/decisions/README.md).

### Running the sandbox

The sandbox needs Docker, `python3`, `go`, `curl`, `git` and `shasum`; `make sandbox/doctor` names a missing tool and installs the pinned `kind`, `tilt`, `helm` and `kubectl` into `.tools/bin`. A change to the sandbox, a module, the mock services or the suite needs a run of the sandbox:

- `make sandbox/cluster` creates the cluster, `make sandbox/e2e` installs everything and runs the short suite, `make test/e2e` runs the full suite against the running sandbox, and `make sandbox/down` deletes everything.
- `make sandbox/up` opens the Tilt UI instead of running the chain once.
- The module contract, the settings and the ingress modes are in [dev/sandbox/README.md](./dev/sandbox/README.md); how the parts fit together is in the [sandbox architecture](./docs/concepts/sandbox-architecture.md).

### What CI checks

Every quality bar has a make target, and the workflows call those targets, so `make check` predicts the result. [docs/reference/checks.md](./docs/reference/checks.md) lists each bar with its target and workflow. In short, a pull request runs:

- the checks of each service and Go module: `Mock services` (its Go checks, fuzz targets and image), `Go · e2e` and `Go · tools`,
- the static checks of the sandbox, the charts, the workflows and the Renovate configuration (`Sandbox · Static checks`),
- the repository policy: references in the Markdown, the Claude Code files, secrets, editor settings and Markdown structure (`Repository · Policy`),
- the pinned actions and the title check,
- the sandbox end-to-end run when a path the sandbox depends on changed (`Sandbox · E2E`).

## Pull requests

All submissions require review, including submissions by project members. Open a pull request against `main` for every change. See [GitHub Help](https://help.github.com/articles/about-pull-requests/) for more information on pull requests.

### Title convention

Pull request titles follow [Conventional Commits](https://www.conventionalcommits.org/). A scope is required.

Example: `feat(authz): add token validation`

The `Gatekeeper` workflow validates the title.

### End-to-end runs and labels

A pull request that touches the sandbox, the mock services, the suite, the `Makefile`, `make/` or the end-to-end workflow gets one
short end-to-end run (`nodeport`, 2 workers). Two labels, set by anyone with triage or write access, ask for more, each on
its own axis:

| Label | Adds |
| --- | --- |
| `e2e/tests-full` | the full suite, including the node-level tests that restart, kill and drain pods |
| `e2e/setups-all` | every setup: `nodeport` and `cilium-l2`, each with 1 and 2 workers |

Use `e2e/tests-full` for a change to the tests or to what they exercise, and `e2e/setups-all` for a change to a topology or
to the Cilium setup. Set both labels for the full run, the one the merge queue does: the full suite on all four setups.
Locally, `make test/e2e` runs the full suite against the running sandbox, and `INGRESS_MODE` and `WORKER_NODES` select the setup
(see [variables and precedence](./dev/sandbox/README.md#variables-and-precedence)). The labels stay on the pull request, so every push runs what they ask for; remove them to go back to the
short run. The merge queue always runs both axes on the combined commit before a pull request merges, so a pull request can
be reviewed and queued after the short run. A run that fails in the queue removes the pull request from it; check the
diagnostics artifact of the failed leg, fix the cause and queue the pull request again.

The `Sandbox e2e` check is the one end-to-end check that always reports, also when no cluster was needed. Every workflow
that runs on `pull_request` also runs on `merge_group`.

### Checklist

Complete the checklist in the [pull request template](./.github/pull_request_template.md) before you request a review.

## Workflow requirements

Pin every action reference in a workflow to a full commit SHA. Add the version as a comment after the SHA.

Example: `uses: actions/checkout@<sha> # v7.0.1`

The comment names the tag the SHA carries. `unique-ag/actions` tags each action as `<action>@<version>` (`# app-token-create@1.0.0`); an internal action without a tag carries the branch name (`# main`). Keep every `unique-ag/actions` reference on the same commit.

The `GitHub · Policies · Verify · Pinned Actions` workflow enforces this requirement.

Set the top-level `permissions` to `contents: read` or less and grant more only to the job that needs it. Set `persist-credentials: false` on every checkout. Trigger on `pull_request` (and `merge_group` for the checks of the merge queue), never on `pull_request_target`. The end-to-end workflow must not read any secret: a merge group runs in the context of the base repository. Give every job a `timeout-minutes`. `actionlint` checks the workflows (`make static/workflows`).

## Repository settings

For maintainers with admin access. The merge queue, the required checks and the review rules are repository settings, not files:

- Secret scanning with push protection is on. `make policy/secrets` runs gitleaks over the working tree, so a secret is caught before a push as well.
- Labels `e2e/tests-full` (colour `d93f0b`, description "Sandbox e2e: run the full suite, including the node-level disruption tests") and `e2e/setups-all` (colour `1d76db`, description "Sandbox e2e: run every setup (nodeport and cilium-l2, 1 and 2 workers)").
- In the ruleset of `main`: require a pull request with a review from a code owner (`.github/CODEOWNERS`).
- In the same ruleset: turn on "Require merge queue" with merge method squash, build concurrency 2, group size 1 to 5, "Only merge non-failing pull requests", a minimum of 1 pull request and a status check timeout of 90 minutes.
- In the same ruleset, require the checks `Sandbox e2e`, `gatekeeper` and `Repository policy`, each from GitHub Actions. The job `Repository policy` is the one of the `Repository · Policy` workflow, which runs on every pull request. `gatekeeper` waits for every other check that reports, so the path-filtered checks need not be required one by one. Do not require the leg names (`Sandbox e2e · <mode> · workers <n>`): they change with the labels.
- Without the queue the two labels still work on pull requests, but nothing runs the full suite on every merge; a manual run (`workflow_dispatch`) is then the only full run without labels.

## Claude Code

Claude Code reads [CLAUDE.md](./CLAUDE.md) at the start of a session and the files of `.claude/rules/` only when it reads or edits a matching file. `.claude/settings.json` is the one shared setting: it denies a few destructive commands (Docker prune, deleting all kind clusters, a forced push). `make policy/repo` keeps these files short and their shape fixed; the reasoning is in [decision 0003](./docs/decisions/0003-claude-code-instructions-over-enforced-checks.md).

Keep personal files local: `CLAUDE.local.md` and `settings.local.json` in `.claude/` are git-ignored, and your own permissions and preferences belong there. A rule that a tool can check belongs in a make target and CI, not in these files.

## Dependencies

Renovate is the only tool that updates dependencies. Do not update them manually. The configuration is in [`.github/renovate.json5`](./.github/renovate.json5).

## Security

Report security issues as described in the [security policy](./SECURITY.md).

## Code of conduct

All contributors are expected to follow the [Code of Conduct](./CODE_OF_CONDUCT.md).
