# envoy-gateway-extensions

[![License](https://img.shields.io/badge/License-Apache%202.0-blue.svg)](https://opensource.org/licenses/Apache-2.0)

Extensions for [Envoy Gateway](https://gateway.envoyproxy.io/) used by the Unique API gateway, starting with an external authorization service written in Go.

## Status

Early development. There is no service code yet: the repository holds the gateway sandbox, its mock services and a black-box
suite of the behaviour a gateway must keep, which the external authorization service and the Envoy Gateway configuration
will be built against.

## Documentation

[docs/README.md](./docs/README.md) is the index, by audience and by kind of page:

- [Sandbox architecture](./docs/concepts/sandbox-architecture.md): how kind, Tilt, the modules, the ingress paths and the suite fit together.
- [Checks](./docs/reference/checks.md): every quality bar, the make target that runs it and the workflow that enforces it.
- [Pins](./docs/reference/pins.md): the pinned versions and where they live.
- [Decision records](./docs/decisions/README.md): why the repository is the way it is.
- [CONTRIBUTING.md](./CONTRIBUTING.md): how to propose a change. Claude Code reads [CLAUDE.md](./CLAUDE.md) and the rules in `.claude/rules/`.

## Repository layout

The deliverables first, then their tests and the development environment:

| Path | Holds |
| --- | --- |
| `services/` | planned: the external authorization service |
| `charts/` | planned: the Helm charts that deploy it |
| `test/e2e/` | the e2e suite: black-box tests of the gateway's behaviour |
| `test/mock-services/` | the mock services the sandbox runs (identity provider, backend, app repository) |
| `dev/sandbox/` | the kind sandbox: settings (`config/`), the shared platform, the CNI and gateway modules (`cni/`, `gateways/`) and the workloads |
| `dev/tools/` | pinned developer tools and the repository's own programs |
| `docs/` | concepts, reference pages and decision records |

## Gateway sandbox

A local kind cluster with Cilium, cert-manager, a Kong configuration modelled on a typical production setup and a dummy backend, used to test a gateway black-box. Everything lives in `dev/sandbox/`; see [dev/sandbox/README.md](./dev/sandbox/README.md) for the module contract, variables and ingress modes.

Required tools: Docker (at least 12 GB for the default topology), `python3`, `go`, `curl`, `git` and `shasum`; `make sandbox/doctor` names a missing one. `kind`, `tilt`, `helm` and `kubectl` need no install: `make tools/install` downloads the versions pinned in `dev/sandbox/config/tools.env` into `.tools/bin` (each checked against the checksum its project publishes, a no-op while the pins are unchanged), and every make target uses them from there. macOS and Linux on amd64 and arm64 are supported; Windows is not.

```sh
make sandbox/doctor          # check the tools, install the pinned ones and show their versions
make sandbox/cluster         # network + kind cluster (1 control-plane, 2 workers)
make sandbox/up              # Tilt UI on http://localhost:10351, installs everything
make sandbox/e2e             # same chain without the UI, exits non-zero on the first failure
make test/e2e                # full test suite (7 to 20 minutes), node-level tests last
make sandbox/restore         # uncordon the workers after a killed node-level run
make sandbox/down            # delete the cluster, the Docker network and the forwarder
```

The sandbox keeps its own kube config and Helm repositories under `.tools/`; your global ones are never read or written.

A make target cannot change the shell it was started from. To use the pinned tools in your own shell, put `.tools/bin`
first on its `PATH` (bash and zsh):

```sh
eval "$(make -s tools/env)"   # installs the pinned tools, then prints only: export PATH="<repo>/.tools/bin:$PATH"
```

## Development

Two Go modules, `test/mock-services/` (the mock services) and `test/e2e/` (the e2e suite), joined by `go.work`, which is for editors only: every per-module make target (build, vet, test, cover, fuzz, lint, vuln)
runs with `GOWORK=off`. The
Go version and toolchain are pinned in each `go.mod`. Developer tools (golangci-lint, gotestsum, govulncheck,
kubeconform, kube-linter, gitleaks, editorconfig-checker) are pinned in `dev/tools/go.mod` and run through `go tool`, so
nothing is installed globally. The `dev/tools` module, outside `go.work`, also holds the repository's own programs
(`images-multiarch`, `repo-check`, and `sandbox-tools` behind `make tools/install`), which are linted and tested like the other
two modules.

`make check` runs every check that needs no cluster, the ones CI runs on a pull request; it passes before you push.

```sh
make check                   # all but `make test/fuzz`, `make image/scan` and `make image/scan-platforms`; plus the repository, secret, editor and Markdown checks
make go/lint                 # gofmt -s check and golangci-lint (.golangci.yml) per module
make go/lint-fix             # golangci-lint --fix and its formatters (gofumpt, goimports)
make go/vet                  # go vet
make test/unit               # unit tests: -race -shuffle=on -count=1, JUnit report in .tools/reports
make test/cover              # coverage per module against its floor
make go/vuln                 # govulncheck
make go/tidy-check           # go mod tidy -diff and go mod verify
make test/fuzz               # the fuzz targets of every module, 30 s each (FUZZTIME)
make image/lint image/scan   # hadolint on the Dockerfile, Trivy on the built image (HIGH and CRITICAL)
make image/scan-platforms    # Trivy on the linux/amd64 and the linux/arm64 image, each built and loaded on its own
make image/multiarch         # every image pinned by digest is a multi-platform index with linux/amd64 and linux/arm64
make static                  # images-multiarch, helm lint, kubeconform, kube-linter, yamllint and actionlint
make policy/repo             # stale make targets, paths and links in the Markdown, Claude Code files, shell scripts, pins page,
                             # decision records, workflow shape and names, module workflows
make policy/pins             # regenerate docs/reference/pins.md after changing a pin
```

`make test/unit` reruns a failing test once (`--rerun-fails=1`) and lists every rerun in its report, so a flaky test shows up
instead of failing the run. The black-box tests of `test/e2e/` need the sandbox and are not unit tests (`make test/e2e`).

Each Go module is a directory up to three levels deep with a `go.mod`, named by its path (`make go/lint/test/e2e` or
`GO_MODULES=test/e2e` checks one). It sets its unit test packages, its coverage floor and its fuzz targets in its own
`module.mk`, for example [test/mock-services/module.mk](./test/mock-services/module.mk). A floor sits a few
points below the measured value, so a change which drops tests fails while ordinary refactoring does not; a module
without a floor gets `COVER_FLOOR_DEFAULT` of `make/go.mk`, and a lower floor says why next to it.

Raise a floor when coverage grows; lower it only with a reason in the pull request.

### Workflows

The workflows run the same make targets as a developer. [docs/reference/checks.md](./docs/reference/checks.md) lists which
workflow enforces which quality bar, and the sandbox runs are described in [dev/sandbox/README.md](./dev/sandbox/README.md#ci).

Publishing the mock-services image to `ghcr.io/unique-ag/mock-services` is off. It runs on pushes to `main` only when the
repository variable `PUBLISH_MOCK_SERVICES_IMAGE` is `true`, pushes one multi-platform image (linux/amd64 and linux/arm64, the
Go binary cross-compiled without emulation), tags it with a timestamp and the commit, and attaches provenance and an
SPDX SBOM as signed attestations to the digest of the multi-platform index.

- Pull request titles follow Conventional Commits and require a scope.
- Dependencies are updated by Renovate.

## Contributing

We'd love to have you contribute! Please refer to our [contribution guidelines](./CONTRIBUTING.md) for details.

## Security

In case you discover a security issue, please refer to our [security policy](./SECURITY.md).

## License

Licensed under the Apache License 2.0, see [LICENSE](./LICENSE).
