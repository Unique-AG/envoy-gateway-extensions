# Contributing

Thank you for your interest in `envoy-gateway-extensions`. This document describes how to propose changes and which requirements a pull request must meet.

## Development

The repository contains extensions for Envoy Gateway. The first extension is an external authorization service written in Go. Test your changes before you request a review. GitHub Actions run the repository checks on every pull request.

Run `make check` before you push: it runs every check that needs no cluster, the ones CI runs on a pull request. `make help` lists the individual targets by domain.

A new Go module needs no change to a shared file:

1. Create a directory with its `go.mod`, at most three levels deep: `services/<name>/`, `test/<name>/` or `dev/<name>/`.
2. Add it to `go.work`, unless it must stay outside the workspace like `dev/tools/`. `go.work` is for editors only;
   every make target runs with `GOWORK=off`.
3. When it needs more than the defaults, add a `module.mk` copied from [test/mock-services/module.mk](./test/mock-services/module.mk).
4. Run its checks in exactly one workflow:
   - A module of a service gets a `Go (<name>)` job with the action `.github/actions/go-module` in that service's
     workflow, as `test/mock-services` does in `mock-services.yaml`.
   - Any other module gets a copy of `.github/workflows/go-tools.yaml`, named `Go · <name>` in the file
     `go-<name>.yaml`, with its own paths and `module: <module path>`. `<name>` is the last segment of the module path.

`make policy/repo` fails while a module has no workflow or two, or a workflow names a module that does not exist.

Do not lower a coverage floor or add a linter exclusion without a reason. A linter exclusion carries its reason in a comment next to it, in the linter's configuration or annotation. A coverage floor sits a few points below the measured value. A change that drops tests fails; ordinary refactoring does not. Raise a floor when coverage grows, and lower it only with a reason in the pull request. A module without a floor gets `COVER_FLOOR_DEFAULT` of `make/go.mk`.

The Go version and toolchain are pinned in each `go.mod`. Developer tools are pinned in `dev/tools/go.mod` and run through `go tool`, so nothing is installed globally. That module stays outside `go.work`. It also holds the repository's own programs, which are linted and tested like every other module. The Helm charts under `charts/` have their own checks (`make charts/check`).

`make test/unit` reruns a failing test once and lists every rerun in its report, so a flaky test shows up instead of failing the run. The black-box tests of `test/e2e/` need the sandbox and are not unit tests (`make test/e2e`).

### Repository layout

The deliverables first, then their tests and the development environment:

| Path | Holds |
| --- | --- |
| `services/` | the external authorization service ([authorization service](./docs/reference/authorization-service.md)) |
| `charts/` | the Helm charts that deploy it ([umbrella chart](./charts/envoy-gateway-extensions/README.md)) |
| `test/e2e/` | the e2e suite: black-box tests of the gateway's behaviour |
| `test/mock-services/` | the mock services the sandbox runs |
| `dev/sandbox/` | the kind sandbox, its settings and its CNI and gateway modules |
| `dev/tools/` | pinned developer tools and the repository's own programs |
| `docs/` | concepts, reference pages and decision records |

### Running the sandbox

`make sandbox/doctor` names a missing host tool and installs the pinned sandbox CLIs into `.tools/bin`. A change to the sandbox, a module, the mock services or the suite needs a run of the sandbox:

- `make sandbox/start` creates the cluster and installs everything without a UI and without tests, `make test/e2e` then runs the suite against the running sandbox, and `make sandbox/down` deletes everything. `make sandbox/e2e` does the headless install and the tests in one run (`E2E_DEPTH` picks how many).
- `make sandbox/up` opens the Tilt UI instead of running the chain once; it never runs the e2e tests. It runs Zitadel unless you pass `IDP`; every other target, the suite and CI default to the mock, so the checks do not depend on it.
- The module contract, the settings and the ingress are in the [sandbox guide](./dev/sandbox/README.md); how the parts fit together is in the [sandbox architecture](./docs/concepts/sandbox-architecture.md).

### What CI checks

Every quality bar has a make target, and the workflows call those targets, so `make check` predicts the result. The [checks page](./docs/reference/checks.md) lists each bar with its target. The sandbox end-to-end run starts only when a path the sandbox depends on changed or a label asks for it.

## Documentation

Change the documentation in the same pull request as the behaviour it describes. Write it in the plain style of the [documentation style rule](./.claude/rules/docs-style.md): short sentences, the main point first, details in a table or a collapsed block. `make policy/repo` fails on a make target, path, link or anchor that no longer exists. It also fails on a stale [pins reference](./docs/reference/pins.md) or documentation index: run `make policy/pins` after you change a pin or the page list.

### Where a page belongs

- Facts about one component go in its README; a topic that spans components goes in a page under `docs/`.
- A choice that is costly to reverse gets a [decision record](./docs/decisions/README.md), and the page it explains links to it.
- Pages link to each other and to the READMEs instead of repeating them.
- Diagrams are SVG files written by hand in the `img/` folder beside the pages. Use the style of the existing ones: their palette, fonts, boxes and arrows, a title and a description. Edit the file; there is no source to export from. Keep a diagram narrow and top to bottom, so it stays readable on a phone. Check a changed diagram in GitHub's light and dark theme.
- `make policy/repo` checks that every SVG has a viewBox, a title and a description, and nothing that loads or runs from outside the file.

### Publishing a page

- The source stays plain GitHub Markdown: the first heading is the page title, links are relative and no front matter is needed. The site turns a link to a published page into a link of the site and a link to any other file into a link to that file on GitHub.
- A page is published when [docs/site.yaml](./docs/site.yaml) has an entry for it, with:
  - its section of the top menu (`nav`), and its group in that section if it has one
  - an audience
  - a kind
  - an order
  - a one-line summary
  - the paths it describes

  A Markdown file under `docs/` without an entry fails `make policy/repo`; a file elsewhere stays unpublished.
- The site path follows the section and group, not the folder of the file. The manifest's `navigation` lists the
  sections in menu order, and each section's start page is written by hand: add a link to a new page there.
- `docs/INDEX.md` lists every page by audience and by kind from the same manifest for maintainers. It is not published,
  and `make policy/pins` regenerates it.

### Previewing the documentation

The published pages are built into a site as they are:

- `make docs/serve` serves it on <http://localhost:1313> and rebuilds it when a page changes.
- `make docs/build` builds it into `.tools/docs-site/public`.
- `make docs/check` also fails on a broken link or anchor, a page that is not listed and a request to another host. `make check` runs it.
- `make docs/pages` builds the published site: `next` from `origin/main` and every release tag merged into it, each from its own tag, into `.tools/docs-pages`. It needs the tags, so `git fetch --tags` first. CI runs it; you rarely do.

Make installs Hugo and Dart Sass into `.tools/bin` and fetches the theme. There is nothing to install by hand, and no Node is needed.

The site loads nothing from another host, in the build or in the browser. The search index and its script are served from the site itself. A remote image in a page is replaced by its text. The Hugo configuration and the few overrides of the theme are in `docs/hugo`, each override with its reason in its first line. The staging tool is `dev/tools/docs-site`, and the versions are pinned in `make/docs.mk`. A pull request that can change the site uploads the built site as the `docs-site` artifact; serve the unpacked folder with any static file server.

The published site is <https://unique-ag.github.io/envoy-gateway-extensions/>. Every push to `main` deploys it again, and so does a release. The version `next` follows `main`; each release adds a frozen version that is built from its tag. How it works and how to recover a failed deployment is in the [publishing notes](.github/PUBLISHING.md#the-documentation-site).

## Pull requests

All submissions require review, including submissions by project members. Open a pull request against `main` for every change. See [GitHub Help](https://help.github.com/articles/about-pull-requests/) for more information on pull requests.

### Title convention

`main` merges by squash only, so the pull request title becomes the subject of the commit on `main`. release-please
reads those subjects to decide the next version and to write the release notes ([Cut a release](./docs/how-to/cut-a-release.md)).
The title follows [Conventional Commits](https://www.conventionalcommits.org/), with a type and a scope:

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
the `Gatekeeper` workflow checks the title of every pull request into `main`. It checks again when the title or the
base branch changes. In the merge queue it checks the subject of every commit the group adds to `main`. A pull request
in a stack, opened against another pull request's branch, is checked once it is retargeted to `main`.

### End-to-end runs and labels

A pull request gets one short end-to-end run of the sandbox (one setup: Cilium announcing the LB IP, two workers) when
it touches:

- the sandbox
- the mock services
- the service
- the charts
- the suite
- the `Makefile`
- `make/`
- the end-to-end workflow

Two labels, set by anyone with
triage or write access, ask for more:

| Label | Adds |
| --- | --- |
| `e2e/tests-full` | the full suite, including the node-level tests that restart, kill and drain pods |
| `e2e/full` | what the merge queue runs: the full suite on every scenario (both identity providers, all gateways) |

Use `e2e/tests-full` for a change to the tests or to what they exercise, and `e2e/full` to see the merge queue result before queueing. Locally, `make test/e2e` runs the full suite
against the running sandbox (see [variables and precedence](./dev/sandbox/README.md#variables-and-precedence)). The label
stays on the pull request, so every push runs the full suite; remove it to go back to the
short run. Some changes get more scenarios without a label:

- A change to the Zitadel module, the code that provisions it or the suite's token source gets a Zitadel scenario.
- A change to anything else the sandbox depends on gets the `envoy-gateway` and `combined` scenarios.

Before a pull request that touches the sandbox merges, the merge queue runs the full suite on every scenario. So a pull
request can be reviewed and queued after the short run. A run that fails in the queue removes the pull request from it; check the
diagnostics artifact of the failed scenario, fix the cause and queue the pull request again.

The `Sandbox e2e` check is the one end-to-end check that always reports, also when no cluster was needed. Every workflow
that runs on `pull_request` also runs on `merge_group`.

### Review

CodeRabbit reviews every pull request. It approves one whose merge risk is minimal and that has no open major or critical finding, never one that changes `.github/`, `.coderabbit.yaml` or the check configuration. A member of the Platform team can merge on that approval alone; everyone else still needs a code owner. The configuration is [.coderabbit.yaml](./.coderabbit.yaml).

### Checklist

Complete the checklist in the [pull request template](./.github/pull_request_template.md) before you request a review.

## Workflow requirements

Pin every action reference in a workflow to a full commit SHA. Add the version as a comment after the SHA.

Example: `uses: actions/checkout@<sha> # v7.0.1`

The comment names the tag the SHA carries. `unique-ag/actions` tags each action as `<action>@<version>` (`# app-token-create@1.0.0`); an internal action without a tag carries the branch name (`# main`). Keep every `unique-ag/actions` reference on the same commit.

The `GitHub · Policies · Verify · Pinned Actions` workflow enforces this requirement.

Set the top-level `permissions` to `contents: read` or less and grant more only to the job that needs it. Set `persist-credentials: false` on every checkout. Trigger on `pull_request` (and `merge_group` for the checks of the merge queue), never on `pull_request_target`. The end-to-end workflow must not read any secret: a merge group runs in the context of the base repository. Give every job a `timeout-minutes`. Set up Go through `.github/actions/go-setup`, so only runs on `main` save caches ([Caching](./docs/reference/checks.md#caching)). `actionlint` checks the workflows (`make static/workflows`).

## Dependencies

Renovate is the only tool that updates dependencies. Do not update them manually. The configuration is in [`.github/renovate.json5`](./.github/renovate.json5).

## Security

Report security issues as described in the [security policy](./SECURITY.md).

## Code of conduct

All contributors are expected to follow the [Code of Conduct](./CODE_OF_CONDUCT.md).
