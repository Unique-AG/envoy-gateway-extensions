[![License: Apache 2.0](docs/img/license.svg)](LICENSE)

# envoy-gateway-extensions

Extensions for [Envoy Gateway](https://gateway.envoyproxy.io/) used by the Unique API gateway. The first one is an
external authorization service written in Go that replaces the authentication plugins of Kong: it checks bearer tokens,
API keys and WebSocket [tickets](docs/reference/glossary.md#ticket) for every request, and the Helm charts in this repository deploy it with Envoy Gateway.
A local sandbox runs both gateways with dummy backends and tests that the behaviour stays the same.

> [!WARNING]
> This repository is in early development. While the major version is 0, a breaking change raises the minor version
> ([Versioning](docs/reference/versioning.md)). The [evidence](docs/reference/evidence.md) says what the sandbox has
> shown and what a local cluster cannot show.

## Choose your path

**Application teams**: put your service behind the gateway.

- [Put your route behind the gateway](docs/how-to/put-a-route-behind-the-gateway.md)
- [How a request is checked](docs/concepts/request-flows/README.md)
- [Authenticate with a JWT](docs/concepts/request-flows/jwt.md)
- [Authenticate with an API key](docs/concepts/request-flows/api-key.md)
- [Open a WebSocket with a ticket](docs/concepts/request-flows/websocket-ticket.md)
- [Public and blocked routes](docs/concepts/request-flows/public-and-blocked.md)
- [Glossary](docs/reference/glossary.md)

**Operators**: deploy and run the gateway.

- [Deploy with the Helm charts](charts/envoy-gateway-extensions/README.md)
- [Configure the authorization service](services/envoy-gateway-ext-authz/README.md)
- [What a client sees when a part fails](docs/concepts/request-flows/failure-paths.md)
- [Kong and Envoy Gateway compared](docs/concepts/request-flows/kong-comparison.md)
- [Publish a release](docs/how-to/publish.md)

**Contributors**: change the code, the charts or the docs.

- [Contributing](CONTRIBUTING.md)
- [How the sandbox fits together](docs/concepts/sandbox-architecture.md)
- [What each check enforces](docs/reference/checks.md)
- [What the sandbox has shown](docs/reference/evidence.md)
- [Decision records](docs/decisions/README.md)

## Try it in five minutes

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
