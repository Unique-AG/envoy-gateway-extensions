# envoy-gateway-extensions

Extensions for Envoy Gateway: an external authorization service in Go with its Helm charts, a kind sandbox with
pluggable CNI and gateway modules, the mock services it runs and the e2e
suite, black-box tests of the gateway's behaviour.

## Layout

Deliverables first: `services/` (the external authorization service) and `charts/` (its chart and the umbrella chart
around it). Then `test/` (the e2e suite and the mock
services), `dev/sandbox/` (kind sandbox, entry point `dev/sandbox/Tiltfile`), `dev/tools/` (pinned Go tools and
repository programs, outside `go.work`) and `docs/`. A Go module is named by its path in every target
(`make go/lint/test/e2e`, `GO_MODULES=test/e2e`).

## Commands

Everything runs through make; nothing is installed globally. The sandbox CLIs come from `.tools/bin`, Go tools from
`dev/tools/go.mod` through `go tool`, the other linters from images pinned by digest. Targets are named
`<domain>/<action>`, one file per domain in `make/`; `make help` lists every target with what it does.

- `make check`: every check that needs no cluster, image build or long run, as CI runs them.
- `make sandbox/up` (Tilt UI) or `make sandbox/start` (same chain, no UI, fails on the first error), then
  `make test/e2e`; `make sandbox/e2e` is `sandbox/start` plus the tests in one run. `make sandbox/down` deletes everything. Defaults in `dev/sandbox/config/settings.env`, override as
  `make sandbox/up KEY=value`. Only `sandbox/up`, `sandbox/idp-token` and `sandbox/ca` default to `IDP=zitadel` (`UP_IDP`); the rest default to the mock.
- `eval "$(make -s tools/env)"` puts the pinned CLIs first on your `PATH`.

## Done means

- `make check` passes. CI runs the same targets, so a green local run predicts a green pull request.
- A change to the sandbox, a module, the mock services or the suite also passes `make sandbox/e2e` and `make test/e2e`, or gets the
  `e2e/tests-full` label on its pull request.
- Documentation changes in the same pull request. `make policy/repo` fails on a stale make target, path, link or anchor
  in any Markdown file and on a stale pins page.

## Hard boundaries

- The repository is public: no internal hostnames, ticket keys, customer or production data, secrets or personal
  paths, in code, comments, docs, commits or pull requests. `make policy/repo` scans every file for the shapes of
  company domains, issue keys, private registries and infrastructure paths; name no real environment or customer.
- No shell scripts. Logic goes into Go (`dev/tools/`) or a short make recipe; workflow steps call make targets.
- Every pin carries a `# renovate:` comment, and every image digest is a multi-platform index (`make image/multiarch`).
  Renovate is the only updater.
- Never weaken a check (coverage floor, linter exclusion, known finding, allowlist entry) without a reason written next
  to it.
- Known gateway gaps follow the suite's contract: `Findingf` only for a documented insecure outcome, listed in the
  module's `E2E_KNOWN_FINDINGS` with a reason (`test/e2e/README.md`).
- The ingress and the module contract are defined in `dev/sandbox/README.md`; link to it, do not restate it.
- Never run `docker system prune` or remove Docker or kind resources the sandbox did not create; use `make sandbox/down`.
- The sandbox keeps its kube config and Helm repositories under `.tools/`; never touch the global ones.

## Conventions

- The pull request title is a Conventional Commit with a scope (checked); the squash merge makes it the commit on main.
- Comments are one or two lines and give only the non-obvious why; detail belongs in the README or docs. A comment
  never explains what another file, make target, action or tool does and never repeats a value set elsewhere (a
  timeout, a path, a list): name it in inline code and let the file or `make help` say what it does.
- References go stale: in comments, headers, help texts, READMEs and docs, write no names, lists, counts or locations
  of other parts of the repository (targets, workflows, jobs, modules, tools, files, rule numbers, test IDs, versions,
  line numbers) unless the reader needs them or a check validates them; describe the purpose instead. A needed
  reference points to one canonical source (`make help`, the file itself, one doc) as inline code or a link, so
  `make policy/repo` checks it. go.mod headers, Makefile help texts and comment headers never enumerate the modules,
  tools or targets they contain.
- Area rules load on their own from `.claude/rules/` when you touch matching files.
- Published pages follow the plain-language style of `.claude/rules/docs-style.md`.

## Docs map

- [docs/README.md](docs/README.md): where to start in the documentation, by section of the site; [docs/INDEX.md](docs/INDEX.md) lists every page by audience and kind.
- [CONTRIBUTING.md](CONTRIBUTING.md): pull requests, labels, workflow requirements, documentation.
- [.github/REPOSITORY_SETTINGS.md](.github/REPOSITORY_SETTINGS.md): the repository settings that are not files, for maintainers.
- [.github/PUBLISHING.md](.github/PUBLISHING.md): how the publishing pipeline works and what to do when it fails, for maintainers.
- [dev/sandbox/README.md](dev/sandbox/README.md): module contract, settings, ingress, CI runs.
- [test/e2e/README.md](test/e2e/README.md): test IDs, environment, known findings, node-level tests.
