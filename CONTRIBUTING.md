# Contributing

Thank you for your interest in `envoy-gateway-extensions`. This document describes how to propose changes and which requirements a pull request must meet.

## Development

The repository contains extensions for Envoy Gateway. The first extension is an external authorization service written in Go. Test your changes before you request a review. GitHub Actions run the repository checks on every pull request.

Run `make check` before you push: it runs every check that needs no cluster, the ones CI runs on a pull request. `make help` lists the individual targets by domain.

A new Go module needs no change to a shared file. Create a directory with its `go.mod`, at most three levels deep (`services/<name>/`, `test/<name>/`, `dev/<name>/`), and add it to `go.work` unless it must stay outside the workspace, as `dev/tools/` does (`go.work` is for editors only: every per-module make target runs with `GOWORK=off`); when it needs more than the defaults, add a `module.mk` copied from [test/mock-services/module.mk](./test/mock-services/module.mk). Then run its checks in exactly one workflow: a module that belongs to a service gets a `Go (<name>)` job with the action `.github/actions/go-module` in that service's workflow (as `test/mock-services` in `mock-services.yaml`); any other module gets a copy of `.github/workflows/go-tools.yaml` with name `Go · <name>`, file `go-<name>.yaml` (`<name>` is the last segment of the module path), its own paths and `module: <module path>`. `make policy/repo` fails while a module has no workflow, has two, or a workflow names a module that does not exist.

Do not lower a coverage floor or add a linter exclusion without a reason. A linter exclusion carries its reason in a comment next to it, in the linter's configuration or annotation.

Change the documentation in the same pull request as the behaviour it describes. `make policy/repo` fails on a make target, path, link or anchor in any Markdown file that no longer exists, and on a stale [pins reference](./docs/reference/pins.md) or documentation index: run `make policy/pins` after you change a pin or the page list. The documentation is indexed in [docs/README.md](./docs/README.md). A choice that is costly to reverse gets a [decision record](./docs/decisions/README.md).

### Previewing the documentation

The pages listed in [docs/site.yaml](./docs/site.yaml) are published as a site. `make docs/serve` serves it on <http://localhost:1313> and rebuilds it when a page changes; `make docs/build` builds it into `.tools/docs-site/public`, and `make docs/check` also fails on a broken link or anchor and on a request to another host (`make check` runs it). Make installs Hugo and Dart Sass into `.tools/bin` and fetches the theme and the front-end packages, so there is nothing to install by hand and no Node is needed. A page that is new, moved or renamed needs an entry in `docs/site.yaml`; [docs/README.md](./docs/README.md) says how the site is built and what it never loads. A pull request that can change the site uploads the built site as the `docs-site` artifact.

### Running the sandbox

`make sandbox/doctor` names a missing host tool and installs the pinned sandbox CLIs into `.tools/bin`. A change to the sandbox, a module, the mock services or the suite needs a run of the sandbox:

- `make sandbox/start` creates the cluster and installs everything without a UI and without tests, `make test/e2e` then runs the suite against the running sandbox, and `make sandbox/down` deletes everything. `make sandbox/e2e` does the headless install and the tests in one run (`E2E_DEPTH` picks how many).
- `make sandbox/up` opens the Tilt UI instead of running the chain once; it never runs the e2e tests. It runs Zitadel unless you pass `IDP`; every other target, the suite and CI default to the mock, so the checks do not depend on it.
- The module contract, the settings and the ingress are in [dev/sandbox/README.md](./dev/sandbox/README.md); how the parts fit together is in the [sandbox architecture](./docs/concepts/sandbox-architecture.md).

### What CI checks

Every quality bar has a make target, and the workflows call those targets, so `make check` predicts the result. [docs/reference/checks.md](./docs/reference/checks.md) lists each bar with its target. The sandbox end-to-end run starts only when a path the sandbox depends on changed or a label asks for it.

## Pull requests

All submissions require review, including submissions by project members. Open a pull request against `main` for every change. See [GitHub Help](https://help.github.com/articles/about-pull-requests/) for more information on pull requests.

### Title convention

`main` merges by squash only, and the pull request title becomes the subject of the one commit on `main`. release-please
reads those subjects to decide the next version and to write the release notes ([Publish](./docs/how-to/publish.md)),
so the title follows [Conventional Commits](https://www.conventionalcommits.org/) with a type and a scope:

```text
<type>(<scope>): <subject>
<type>(<scope>)!: <subject>    a breaking change
```

Example: `feat(ext-authz): add token validation`

| Type | Starts a release | Use for |
| --- | --- | --- |
| `feat` | yes | a new feature of the service or the charts |
| `fix` | yes | a bug fix, also a dependency update that must ship (`fix(deps): …`) |
| `perf` | yes | a faster or leaner service or chart without a change in behaviour |
| `revert` | yes | the revert of an earlier commit; retitle the pull request GitHub's revert button opens |
| `refactor` | no | a code change without a change in behaviour |
| `docs` | no | documentation only |
| `test` | no | tests only |
| `build` | no | the build: `Makefile`, `make/`, Dockerfiles, the pinned tools |
| `ci` | no | the workflows and actions |
| `chore` | no | everything else, among them the release pull request and Renovate's updates |
| `style` | no | formatting only |

A type that starts no release still ships with the next one. A `!` after the scope marks a breaking change of the
public interface in [Versioning](./docs/reference/versioning.md); while the major is 0 it raises the minor, not the
major. Say what a consumer must change in a `BREAKING CHANGE:` paragraph at the end of the pull request description,
which the squash commit carries into the release notes.

| Scope | Area |
| --- | --- |
| `ext-authz` | the external authorization service, `services/envoy-gateway-ext-authz/` |
| `charts` | the Helm charts, `charts/` |
| `sandbox` | the kind sandbox and its modules, `dev/sandbox/` |
| `e2e` | the end-to-end suite, `test/e2e/` |
| `mock-services` | the mock services, `test/mock-services/` |
| `tools` | the developer tools and the repository's own programs, `dev/tools/` |
| `ci` | the workflows and actions, `.github/` |
| `docs` | documentation that belongs to no single area, `docs/` |
| `release` | the release pull request and versions: release-please and its configuration |
| `publish` | the publishing pipeline: staging, the gate, promotion, pruning, `make/publish.mk`, `dev/tools/publish/` |
| `repo` | repository-wide files: the `Makefile`, `make/`, linter configuration, `README.md`, `CONTRIBUTING.md` |
| `deps` | dependency updates |
| `go` | Go module updates, only together with `deps` |
| `actions` | GitHub Actions updates, only together with `deps` |

A title that touches several areas names the one that matters most to a consumer, or several separated by a comma
without spaces (`chore(deps,go): …`). The subject starts in lower case, is written in the imperative mood and ends
without a period.

`PR_TITLE='<title>' make policy/pr-title` checks a title locally (`dev/tools/pr-title`, whose tests keep these tables
equal to its lists and to the release notes sections of `release-please-config.json`). The `Pull request title` job of
the `Gatekeeper` workflow checks the title of every pull request into `main`, again whenever the title or the base
branch changes, and in the merge queue it checks the subject of every commit the group adds to `main`. A pull request
in a stack, opened against another pull request's branch, is not checked until it is retargeted to `main`; the
retarget runs the check, and the merge queue checks the result again.

### End-to-end runs and labels

A pull request that touches the sandbox, the mock services, the service, the charts, the suite, the `Makefile`, `make/` or the end-to-end workflow gets one
short end-to-end run of the sandbox (one setup: Cilium announcing the LB IP, two workers). One label, set by anyone with
triage or write access, asks for more:

| Label | Adds |
| --- | --- |
| `e2e/tests-full` | the full suite, including the node-level tests that restart, kill and drain pods |

Use `e2e/tests-full` for a change to the tests or to what they exercise. Locally, `make test/e2e` runs the full suite
against the running sandbox (see [variables and precedence](./dev/sandbox/README.md#variables-and-precedence)). The label
stays on the pull request, so every push runs the full suite; remove it to go back to the
short run. A pull request that changes the Zitadel identity provider module, the code that provisions it or the suite's token source also gets a Zitadel scenario without a label, and one that changes anything else the sandbox depends on (the Zitadel module aside) gets the `envoy-gateway` and `combined` scenarios. When the change touches a path the sandbox depends on, the merge queue runs the full suite on every scenario (mock, zitadel, envoy-gateway and combined) on the combined commit before a pull request merges, so a pull request can
be reviewed and queued after the short run. A run that fails in the queue removes the pull request from it; check the
diagnostics artifact of the failed scenario, fix the cause and queue the pull request again.

The `Sandbox e2e` check is the one end-to-end check that always reports, also when no cluster was needed. Every workflow
that runs on `pull_request` also runs on `merge_group`.

### Checklist

Complete the checklist in the [pull request template](./.github/pull_request_template.md) before you request a review.

## Workflow requirements

Pin every action reference in a workflow to a full commit SHA. Add the version as a comment after the SHA.

Example: `uses: actions/checkout@<sha> # v7.0.1`

The comment names the tag the SHA carries. `unique-ag/actions` tags each action as `<action>@<version>` (`# app-token-create@1.0.0`); an internal action without a tag carries the branch name (`# main`). Keep every `unique-ag/actions` reference on the same commit.

The `GitHub · Policies · Verify · Pinned Actions` workflow enforces this requirement.

Set the top-level `permissions` to `contents: read` or less and grant more only to the job that needs it. Set `persist-credentials: false` on every checkout. Trigger on `pull_request` (and `merge_group` for the checks of the merge queue), never on `pull_request_target`. The end-to-end workflow must not read any secret: a merge group runs in the context of the base repository. Give every job a `timeout-minutes`. Set up Go through `.github/actions/go-setup`, so only runs on `main` save caches ([Caching](./docs/reference/checks.md#caching)). `actionlint` checks the workflows (`make static/workflows`).

## Repository settings

For maintainers with admin access. The merge queue, the required checks and the review rules are repository settings, not files:

- Secret scanning with push protection is on. `make policy/secrets` runs gitleaks over the working tree, so a secret is caught before a push as well.
- Label `e2e/tests-full` (colour `d93f0b`, description "Sandbox e2e: run the full suite, including the node-level disruption tests"). The label `e2e/setups-all` no longer has an effect: delete it from the repository.
- In the ruleset of `main`: require a pull request with a review from a code owner (`.github/CODEOWNERS`).
- In the same ruleset: turn on "Require merge queue" with merge method squash, build concurrency 2, group size 1 to 5, "Only merge non-failing pull requests", a minimum of 1 pull request and a status check timeout of 90 minutes.
- In the same ruleset, require the checks `Sandbox e2e`, `gatekeeper`, `Repository policy` and `Pull request title`, each from GitHub Actions. The job `Repository policy` is the one of the `Repository · Policy` workflow, which runs on every pull request. `gatekeeper` waits for every other check that reports, so the path-filtered checks need not be required one by one. Do not require the scenario checks (`Sandbox e2e · <scenario>`, such as `Sandbox e2e · mock`): which scenarios run changes with the paths a pull request touches.
- Without the queue the two labels still work on pull requests, but nothing runs the full suite on every merge; a manual run (`workflow_dispatch`) is then the only full run without labels.
- Merging: allow squash merging only (no merge commits, no rebase merging), with the pull request title as the commit subject and the pull request description as its body. The title becomes the one commit on `main` that release-please reads, and a `BREAKING CHANGE:` paragraph in the description becomes its footer.
- Publishing: the GitHub App, the environments `publish` (required reviewers, the gate before anything public) and `release` (the App's `RELEASE_APP_CLIENT_ID` and `RELEASE_APP_PRIVATE_KEY`), the tag ruleset for `v*` and the package settings are set up in the order of [Maintainer setup](./docs/how-to/publish.md#maintainer-setup), before the publishing workflows reach `main`.

## Claude Code

Claude Code reads [CLAUDE.md](./CLAUDE.md) at the start of a session and the files of `.claude/rules/` only when it reads or edits a matching file. `.claude/settings.json` is the one shared setting: it denies a few destructive commands. `make policy/repo` keeps these files short and their shape fixed; the reasoning is in [decision 0003](./docs/decisions/0003-claude-code-instructions-over-enforced-checks.md).

Keep personal files local: `CLAUDE.local.md` and `settings.local.json` in `.claude/` are git-ignored, and your own permissions and preferences belong there. A rule that a tool can check belongs in a make target and CI, not in these files.

## Dependencies

Renovate is the only tool that updates dependencies. Do not update them manually. The configuration is in [`.github/renovate.json5`](./.github/renovate.json5).

## Security

Report security issues as described in the [security policy](./SECURITY.md).

## Code of conduct

All contributors are expected to follow the [Code of Conduct](./CODE_OF_CONDUCT.md).
