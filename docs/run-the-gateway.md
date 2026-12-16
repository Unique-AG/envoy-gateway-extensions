# Run the gateway

For operators who deploy and run the gateway. The charts install it; the other pages help you pick a version and plan
for failures.

- [Gateway chart](../charts/envoy-gateway-extensions/README.md): installs the proxy fleet and the policies that send
  each request to the service.
- [Service chart](../charts/envoy-gateway-ext-authz/README.md): deploys the authorization service, also on its own.
- [Versions and snapshots](how-to/versions-and-snapshots.md): which version to pin, and what a snapshot is.
- [When a part fails](concepts/request-flows/failure-paths.md): what a client gets when the service or a dependency is
  down, and the signal to watch.

The [authorization service](../services/envoy-gateway-ext-authz/README.md) reference lists every configuration key.
