[![License: Apache 2.0](docs/img/license-badge.svg)](LICENSE)

# envoy-gateway-extensions

Extensions for [Envoy Gateway](https://gateway.envoyproxy.io/) used by the Unique API gateway, the replacement for the
Kong solution. The first one is an external authorization service written in Go. It checks bearer tokens, API keys and
WebSocket [tickets](docs/reference/glossary.md#ticket) for every request. The Helm charts in this repository deploy it
with Envoy Gateway. A local sandbox runs the gateway with dummy backends and tests its behaviour.

> [!WARNING]
> This repository is in early development. While the major version is 0, a breaking change raises the minor version
> ([Versioning](docs/reference/versioning.md)). The [evidence](docs/reference/evidence.md) says what the sandbox has
> shown and what a local cluster cannot show.

## Choose your path

- **Application teams**: [Use the gateway](docs/use-the-gateway.md). Put your service behind the gateway and learn how
  each mode checks a request.
- **Operators**: [Run the gateway](docs/run-the-gateway.md). Deploy the charts, pick a version and plan for a part that
  is down.
- **Contributors**: [Build and contribute](docs/build-and-contribute.md). Change the code, the charts or the docs, and
  run the sandbox and the tests.

Look a term or a setting up in the [Reference](docs/reference.md). New here? [Get started](docs/README.md).

The documentation is also a site, with one version per release: <https://unique-ag.github.io/envoy-gateway-extensions/>.

## Try it locally

The sandbox is a local kind cluster that runs the gateway with dummy backends. It needs Docker, runs on macOS and Linux
(amd64 and arm64), and installs the CLIs it needs into `.tools/bin` instead of your machine. The
[sandbox guide](dev/sandbox/README.md) has the requirements, the settings and the pages to open in a browser.

```sh
make sandbox/doctor          # check the tools, install the pinned ones and show their versions
make sandbox/up              # cluster, then the Tilt UI, installs everything with Zitadel (IDP=mock for the mock), no tests
make sandbox/start           # same chain without the UI and without tests, exits non-zero on the first failure
make test/e2e                # full test suite against the running sandbox, node-level tests last
make sandbox/e2e             # the headless chain and the tests in one run (E2E_DEPTH picks how many)
make sandbox/down            # delete the cluster, the Docker network and the forwarder
```

## Contributing

We'd love to have you contribute! Please refer to our [contribution guidelines](CONTRIBUTING.md) for details.

## Security

In case you discover a security issue, please refer to our [security policy](SECURITY.md).

## License

Licensed under the Apache License 2.0, see [LICENSE](LICENSE).
