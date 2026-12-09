# envoy-gateway-extensions

[![License](https://img.shields.io/badge/License-Apache%202.0-blue.svg)](https://opensource.org/licenses/Apache-2.0)

Extensions for [Envoy Gateway](https://gateway.envoyproxy.io/) used by the Unique API gateway, starting with an external authorization service written in Go.

## Status

Early development. There is no service code yet.

## Gateway sandbox

A local kind cluster with Cilium, cert-manager, a Kong configuration modelled on a typical production setup and a dummy backend, used to test a gateway black-box. Everything lives in `sandbox/`; see [sandbox/README.md](./sandbox/README.md) for the module contract, variables and ingress modes.

Required tools: Docker (at least 12 GB for the default topology), `tilt`, `helm`, `kubectl`, `kind`, `python3`, `go`, `curl`, `git` and `shasum`. `make doctor` names a missing one. macOS and Linux are supported; Windows is not.

```sh
make doctor            # check the tools
make cluster           # network + kind cluster (1 control-plane, 2 workers)
make up                # Tilt UI on http://localhost:10351, installs everything
make ci                # same chain without the UI, exits non-zero on the first failure
make test              # full test suite (7 to 20 minutes), node-level tests last
make restore           # uncordon the workers after a killed node-level run
make down              # delete the cluster, the Docker network and the forwarder
```

The sandbox keeps its own kube config and Helm repositories under `.tools/`; your global ones are never read or written.

## Development

Two Go modules, `sandboxserver/` (the test doubles) and `testsuite/` (the black-box suite), joined by `go.work`. The Go
version and toolchain are pinned in each `go.mod`. Developer tools (golangci-lint, gotestsum, govulncheck, kubeconform,
kube-linter) are pinned in `tools/go.mod` and run through `go tool`, so nothing is installed globally.

```sh
make lint              # gofmt -s check and golangci-lint (.golangci.yml) per module
make lint-fix          # golangci-lint --fix and its formatters (gofumpt, goimports)
make vet               # go vet
make unit              # unit tests: -race -shuffle=on -count=1, JUnit report in .tools/reports
make cover             # coverage per module against its floor
make vuln              # govulncheck
make tidy-check        # go mod tidy -diff and go mod verify
make fuzz              # the fuzz targets of sandboxserver, 30 s each (FUZZTIME)
make image-lint image-scan   # hadolint on the Dockerfile, Trivy on the built image (HIGH and CRITICAL)
make static            # identifier scan, helm lint, kubeconform, kube-linter, yamllint, actionlint and zizmor
```

`make unit` reruns a failing test once (`--rerun-fails=1`) and lists every rerun in its report, so a flaky test shows up
instead of failing the run. The black-box tests of `testsuite/` need the sandbox and are not unit tests (`make test`).

Coverage floors, set a few points below the measured value so that a change which drops tests fails while ordinary
refactoring does not:

| Module | Measured | Floor | Scope |
| --- | --- | --- | --- |
| `sandboxserver` | 84.6% | 80% | all packages |
| `testsuite` | 58.5% | 55% | `internal/...` and `kindconfig/`; the black-box packages run only against the sandbox |

Raise a floor when coverage grows; lower it only with a reason in the pull request.

### Workflows

| Workflow | Runs |
| --- | --- |
| `Go · CI` | per module: build, vet, lint, tidy check, unit tests, coverage, govulncheck; the fuzz targets for 30 s each |
| `Sandbox · E2E` | one kind sandbox per leg, then the suite. A pull request that touches the sandbox gets one leg (`nodeport`, 2 workers) with the short suite; the labels `e2e/tests-full` and `e2e/setups-all` add the full suite and all four setups. The merge queue and the nightly run always do both. Its aggregate check is `Sandbox e2e` |
| `Sandbox · Static checks` | Helm, Kubernetes manifest, YAML and workflow checks |
| `Sandbox server · Image` | hadolint, image build and Trivy scan; on `main` it can publish the image (below) |

Every action is pinned to a commit SHA with its version as a comment, workflows grant
more than reading the repository only to the job that needs it, and checkouts do not keep credentials. Every pull
request workflow also runs on `merge_group`, so a merge queue can test the combined commit. Details of the sandbox runs
are in [sandbox/README.md](./sandbox/README.md#ci).

Publishing the sandbox server image to `ghcr.io/unique-ag/sandbox-server` is off. It runs on pushes to `main` only when the
repository variable `PUBLISH_SANDBOX_IMAGE` is `true`, tags the image with a timestamp and the commit, and attaches
provenance and an SPDX SBOM as signed attestations.

- Pull request titles follow Conventional Commits and require a scope.
- Dependencies are updated by Renovate.

## Contributing

We'd love to have you contribute! Please refer to our [contribution guidelines](./CONTRIBUTING.md) for details.

## Security

In case you discover a security issue, please refer to our [security policy](./SECURITY.md).

## License

Licensed under the Apache License 2.0, see [LICENSE](./LICENSE).
