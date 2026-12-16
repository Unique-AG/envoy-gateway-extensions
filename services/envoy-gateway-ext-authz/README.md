# envoy-gateway-ext-authz

The authorization service decides every request on the Gateway. Envoy Gateway asks it over gRPC, with the
`ext_authz` API. Its documentation is published on the documentation site:

- [Authorization service](../../docs/reference/authorization-service.md): what it decides, its ports, how it is
  deployed, its health and its metrics.
- [Authorization service configuration](../../docs/reference/authorization-service-configuration.md): every key of its
  configuration file and every environment variable.
- [Authorization service behaviour](../../docs/reference/authorization-service-behaviour.md): the route modes, the
  decisions, the identity headers and the contracts it keeps.
- [Service chart values](../../docs/reference/service-chart-values.md): every value of the chart that deploys it.

## Development

The code is split by auth mode:

- a shared core answers `Check`, reads the request and builds the answer
- a router package picks the mode from the route metadata
- each credential-checking mode is a package of its own, with its dependency client; the tickets belong to JWT mode

Unit tests drive `Check` over an in-memory gRPC connection, against fakes of every dependency. Fuzz targets cover the
credential parsing, the route metadata, the token verification and the ticket records. The make targets take
`GO_MODULES=services/envoy-gateway-ext-authz` for the Go checks and `IMAGE_MODULE=services/envoy-gateway-ext-authz` for
the image; `make help` lists them.

### Envoy in the loop

`make test/envoy` runs the service behind a real Envoy container, of the version the Envoy Gateway module runs. It
proves what Envoy does with the service's answers:

- which headers reach the upstream
- the mode each route's metadata selects
- the fixed refusals
- fail-closed when the service is down or slow
- the WebSocket upgrade after a ticket redeem
- the requests Envoy refuses before a `Check`

The Envoy configuration in `test/envoy/testdata/` copies what Envoy Gateway renders from the gateway chart. Its
comments name the source of each setting, so a change to the chart's policy changes it too. The dependencies and the
upstream run in the test process.

- Without `ENVOY_IMAGE`, which the make target sets, the tests skip. `go test ./...` passes without Docker.
- On Linux Envoy shares the host network; elsewhere it uses the bridge network. `ENVOY_NETWORK=host` or `bridge`
  overrides the choice.
- `ENVOY_TEST_COUNT` repeats the run.
- CI runs them on every change, so a laptop without Docker can leave them to CI.

### Benchmarks

Benchmarks sit next to the code they measure. They cover `Check` of each mode, the routing, the token verification,
the key lookup under a refresh, the tickets and the reading of a request. The fakes answer in the calling goroutine, so
the numbers measure the service's own work.

```sh
make test/bench GO_MODULES=services/envoy-gateway-ext-authz BENCH_COUNT=6
cp .tools/reports/services-envoy-gateway-ext-authz-bench.txt .tools/reports/old-bench.txt   # change the code, run again
make test/bench-compare OLD=.tools/reports/old-bench.txt NEW=.tools/reports/services-envoy-gateway-ext-authz-bench.txt
```

- `BENCH_TIME` sets the time per benchmark, `1s` by default.
- A comparison needs `BENCH_COUNT` of about 6 on each side before benchstat calls a difference significant.
- A laptop or a shared runner gives the order of magnitude only. CI runs every benchmark once, without a threshold.
