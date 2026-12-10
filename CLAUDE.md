# envoy-gateway-extensions

Extensions for Envoy Gateway, starting with an external authorization service in Go (no service code yet). Today the
repository holds a kind sandbox with pluggable CNI and gateway modules (`dev/sandbox/cni/`, `dev/sandbox/gateways/`), the mock services
(`test/mock-services/`) and the e2e suite, black-box tests of the gateway's behaviour (`test/e2e/`).

## Layout

Deliverables first: `services/` and `charts/` (planned, not created yet). Then `test/e2e/` (e2e suite),
`test/mock-services/` (mock services), `dev/sandbox/` (kind sandbox, entry point `dev/sandbox/Tiltfile`), `dev/tools/`
(pinned Go tools and repository programs, outside `go.work`) and `docs/`. A Go module is named by its path in every
target (`make go/lint/test/e2e`, `GO_MODULES=test/e2e`).

## Commands

Everything runs through make; nothing is installed globally. kind, Tilt, Helm and kubectl come from `.tools/bin`, Go
tools from `dev/tools/go.mod` through `go tool`, the other linters from images pinned by digest. Targets are named
`<domain>/<action>`, one file per domain in `make/`; `make help` lists them.

Tools:

- `make tools/install`: install the CLI versions pinned in `dev/sandbox/config/tools.env` into `.tools/bin`.
- `make tools/env`: print the line that puts them first on `PATH` (`eval "$(make -s tools/env)"`).
- `make sandbox/doctor`: check the required tools and show the pinned versions.

Sandbox (Docker; the defaults are in `dev/sandbox/config/settings.env`, override as `make sandbox/up KEY=value`):

- `make sandbox/cluster`: Docker network and kind cluster.
- `make sandbox/up`: Tilt with its UI; `make sandbox/e2e`: the same chain without UI, fails on the first error.
- `make test/e2e`: the full e2e suite against a running sandbox, node-level tests last.
- `make sandbox/restore`: uncordon the workers after a killed node-level run.
- `make sandbox/down`: delete the cluster, the Docker network and the forwarder.

Checks (no cluster needed):

- `make check`: every check below that needs no image build or long run (all but `make test/fuzz`, `make image/scan` and `make image/scan-platforms`).
- `make go/lint`, `make go/lint-fix`: gofmt and golangci-lint per module (`make go/lint/test/e2e` for one).
- `make test/unit`, `make test/cover`: unit tests with one rerun on failure, coverage against the floors.
- `make go/vuln`, `make go/tidy-check`, `make test/fuzz`: govulncheck, go.mod hygiene, the fuzz targets of each module.
- `make static`: image pins, Helm, kubeconform, kube-linter, yamllint, actionlint.
- `make image/lint`, `make image/scan`: hadolint, Trivy on the built image.
- `make static/workflows`: actionlint alone.
- `make policy/repo`: Markdown references, Claude Code files, shell scripts, the pins page, decision records, workflow shape, workflow names and module workflows.
- `make policy/pins`: regenerate `docs/reference/pins.md`.
- `make policy/secrets`, `make policy/editorconfig`, `make policy/markdown`, `make policy/renovate`.
- `make sandbox/e2e-changed BASE=origin/main`: whether a change starts the sandbox end-to-end run.

## Done means

- `make check` passes. CI runs the same targets, so a green local run predicts a green pull request.
- A change to the sandbox, a module, the mock services or the suite also passes `make sandbox/e2e` and `make test/e2e`, or gets the
  `e2e/tests-full` and `e2e/setups-all` labels on its pull request.
- Documentation changes in the same pull request. `make policy/repo` fails on a stale make target, path, link or anchor
  in any Markdown file and on a stale pins page.

## Hard boundaries

- The repository is public: no internal hostnames, ticket keys, customer or production data, secrets or personal
  paths, in code, comments, docs, commits or pull requests.
- No shell scripts. Logic goes into Go (`dev/tools/`) or a short make recipe; workflow steps call make targets.
- Every pin carries a `# renovate:` comment, and every image digest is a multi-platform index (`make image/multiarch`).
  Renovate is the only updater.
- Never weaken a check (coverage floor, linter exclusion, known finding, allowlist entry) without a reason written next
  to it.
- Known gateway gaps follow the suite's contract: `Findingf` only for a documented insecure outcome, listed in the
  module's `E2E_KNOWN_FINDINGS` with a reason (`test/e2e/README.md`).
- The ingress modes and the module contract are defined in `dev/sandbox/README.md`; link to it, do not restate it.
- Never run `docker system prune` or remove Docker or kind resources the sandbox did not create; use `make sandbox/down`.
- The sandbox keeps its kube config and Helm repositories under `.tools/`; never touch the global ones.

## Conventions

- The pull request title is a Conventional Commit with a scope (checked); the squash merge makes it the commit on main.
- Comments are one or two lines and give only the non-obvious why; detail belongs in the README or docs.
- Area rules load on their own from `.claude/rules/` when you touch matching files.

## Docs map

- [docs/README.md](docs/README.md): index of all documentation by audience and kind.
- [docs/concepts/sandbox-architecture.md](docs/concepts/sandbox-architecture.md): how kind, Tilt, modules, ingress and the suite fit.
- [docs/reference/checks.md](docs/reference/checks.md): quality bar, make target and workflow; [docs/reference/pins.md](docs/reference/pins.md) is generated.
- [docs/decisions/README.md](docs/decisions/README.md): decision records and their convention.
- [README.md](README.md): overview, quick start. [CONTRIBUTING.md](CONTRIBUTING.md): pull requests, labels, settings.
- [dev/sandbox/README.md](dev/sandbox/README.md): module contract, settings, ingress modes, CI runs.
- [test/e2e/README.md](test/e2e/README.md): test IDs, environment, known findings, node-level tests.
- [test/mock-services/README.md](test/mock-services/README.md): the mock services and their contract.
