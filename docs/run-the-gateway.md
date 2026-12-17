# Run the gateway

For operators who deploy and run the gateway. The charts install it; the other pages help you pick a version and plan
for failures.

- [Gateway chart](../charts/envoy-gateway-extensions/README.md): installs the proxy fleet and the policies that send
  each request to the service.
- [Service chart](../charts/envoy-gateway-ext-authz/README.md): deploys the authorization service, also on its own.
- [Authorization service](reference/authorization-service.md): what it decides, its ports, health and metrics.
- [Versions and snapshots](how-to/versions-and-snapshots.md): which version to pin, and what a snapshot is.
- [When a part fails](concepts/request-flows/failure-paths.md): what a client gets when the service or a dependency is
  down, and the signal to watch.

The [configuration reference](reference/authorization-service-configuration.md) lists every key of the service, and the
[gateway chart values](reference/gateway-chart-values.md) and [service chart values](reference/service-chart-values.md)
every value of the charts.
