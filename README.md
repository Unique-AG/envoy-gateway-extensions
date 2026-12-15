# envoy-gateway-extensions

[Documentation site](docs/README.md#the-documentation-site): build and preview it with `make docs/serve`.

[![License](https://img.shields.io/badge/License-Apache%202.0-blue.svg)](https://opensource.org/licenses/Apache-2.0)

Extensions for [Envoy Gateway](https://gateway.envoyproxy.io/) used by the Unique API gateway, starting with an external authorization service written in Go.

## Status

Early development. The repository holds the external authorization service, the Helm charts that deploy it with Envoy
Gateway, the gateway sandbox with its mock services, and a black-box suite of the behaviour a gateway must keep. The
sandbox runs the current gateway, Envoy Gateway with the service, or both side by side; the
[evidence](./docs/reference/evidence.md) says what that has shown and what a kind cluster cannot show. Every merge to
`main` that changes the service or the charts publishes a snapshot, and merging the release pull request publishes a
release, each behind the approval of the `publish` environment; the [publishing guide](./docs/how-to/publish.md) describes the steps.

## Documentation

[docs/README.md](./docs/README.md) is the index, by audience and by kind of page:

- [Sandbox architecture](./docs/concepts/sandbox-architecture.md): how kind, Tilt, the modules, the ingress paths and the suite fit together.
- [Checks](./docs/reference/checks.md): every quality bar, the make target that runs it and the workflow that enforces it.
- [Pins](./docs/reference/pins.md): the pinned versions and where they live.
- [Evidence](./docs/reference/evidence.md): the questions the sandbox answers, with the test or measurement behind each, and the ones it cannot answer.
- [Decision records](./docs/decisions/README.md): why the repository is the way it is.
- [CONTRIBUTING.md](./CONTRIBUTING.md): how to propose a change. Claude Code reads [CLAUDE.md](./CLAUDE.md) and the rules in `.claude/rules/`.

## Repository layout

The deliverables first, then their tests and the development environment:

| Path | Holds |
| --- | --- |
| `services/` | the external authorization service ([services/envoy-gateway-ext-authz](./services/envoy-gateway-ext-authz/README.md)) |
| `charts/` | the Helm charts that deploy it ([charts/envoy-gateway-extensions](./charts/envoy-gateway-extensions/README.md)) |
| `test/e2e/` | the e2e suite: black-box tests of the gateway's behaviour |
| `test/mock-services/` | the mock services the sandbox runs |
| `dev/sandbox/` | the kind sandbox, its settings and its CNI and gateway modules |
| `dev/tools/` | pinned developer tools and the repository's own programs |
| `docs/` | concepts, reference pages and decision records |

## Gateway sandbox

A local kind cluster that runs a gateway configuration modelled on a typical production setup with dummy backends,
used to test a gateway black-box. Everything lives in `dev/sandbox/`; its [README](./dev/sandbox/README.md) holds the
requirements, the module contract, the settings and the ingress. The CLIs the sandbox needs are not installed
globally: `make tools/install` downloads the pinned versions into `.tools/bin`, and every make target uses them from
there. macOS and Linux on amd64 and arm64 are supported; Windows is not.

```sh
make sandbox/doctor          # check the tools, install the pinned ones and show their versions
make sandbox/up              # cluster, then the Tilt UI, installs everything with Zitadel (IDP=mock for the mock), no tests
make sandbox/start           # same chain without the UI and without tests, exits non-zero on the first failure
make test/e2e                # full test suite against the running sandbox, node-level tests last
make sandbox/e2e             # the headless chain and the tests in one run (E2E_DEPTH picks how many)
make sandbox/down            # delete the cluster, the Docker network and the forwarder
```

The pages to open in a browser, and what each offers, are listed under [Links in the Tilt UI](./dev/sandbox/README.md#links-in-the-tilt-ui).

The sandbox keeps its own kube config and Helm repositories under `.tools/`; your global ones are never read or written.

A make target cannot change the shell it was started from. To use the pinned tools in your own shell, put `.tools/bin`
first on its `PATH` (bash and zsh):

```sh
eval "$(make -s tools/env)"   # installs the pinned tools, then prints only: export PATH="<repo>/.tools/bin:$PATH"
```

## Development

The Go modules are joined by `go.work`, which is for editors only: every per-module make target runs with
`GOWORK=off`. The Go version and toolchain are pinned in each `go.mod`. Developer tools are pinned in
`dev/tools/go.mod` and run through `go tool`, so nothing is installed globally; that module stays outside `go.work` and
also holds the repository's own programs, which are linted and tested like every other module.

`make check` runs every check that needs no cluster, the ones CI runs on a pull request; it passes before you push. The
charts under `charts/` have their own checks (`make charts/check`, in `make/charts.mk`).
`make help` lists every target with what it does, and [docs/reference/checks.md](./docs/reference/checks.md) maps each
quality bar to its target.

`make test/unit` reruns a failing test once and lists every rerun in its report, so a flaky test shows up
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

Publishing the mock-services image to `ghcr.io/unique-ag/mock-services` is off. The job in
`.github/workflows/mock-services.yaml` is disabled in the file itself; enabling it takes a commit. Once enabled it runs
on pushes to `main`, pushes one multi-platform image (the Go binary
cross-compiled without emulation), tags it with a timestamp and the commit, and attaches provenance and an
SPDX SBOM as signed attestations to the digest of the multi-platform index. `make image/meta` prints the image name,
platforms and registry the workflow uses (`IMAGE_REGISTRY`, `MOCK_SERVICES_IMAGE` and `IMAGE_PLATFORMS`).

The external authorization service's image `ghcr.io/unique-ag/envoy-gateway-ext-authz` and both charts are published
under one version: a snapshot for every merge to `main` that changes them, a release when the release pull request is
merged. Each publication is built once, scanned and tested in the sandbox from a staging path and only then copied to
its public names, with the same attestations, behind the approval of the `publish` environment; [Publish](./docs/how-to/publish.md) describes the flow and
[Versioning](./docs/reference/versioning.md) what each part of the version means.

- Pull request titles follow Conventional Commits with a type and scope from [CONTRIBUTING.md](./CONTRIBUTING.md#title-convention); they decide the next release.
- Dependencies are updated by Renovate.

## Contributing

We'd love to have you contribute! Please refer to our [contribution guidelines](./CONTRIBUTING.md) for details.

## Security

In case you discover a security issue, please refer to our [security policy](./SECURITY.md).

## License

Licensed under the Apache License 2.0, see [LICENSE](./LICENSE).
