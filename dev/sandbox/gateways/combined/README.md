# Combined gateway module

Kong and Envoy Gateway in one cluster, side by side, as during a migration from one to the other. Kong is the primary:
it has the sandbox Gateway (`GATEWAY_REF`) at `LB_IP`, the in-cluster names, the metrics NodePort and the suite's
default dial path. Envoy Gateway is the secondary: it has its own GatewayClass and the Gateway `GATEWAY_REF_ALT` at
`LB_IP_ALT`. Both serve every route. The forwarder moves new connections from one to the other and back.
[Combined gateways](../../README.md#combined-gateways) describes the mechanism, and this README covers what is
particular to this pair.

```sh
make sandbox/e2e GATEWAY=combined FORWARDER=on E2E_DEPTH=full   # whole chain and the full suite
make sandbox/shift WEIGHTS=50/50                                # then 0/100, and 100/0 to roll back
```

## What it installs

| Step | Content |
| --- | --- |
| Kong | the [Kong module](../kong/README.md) unchanged, as the primary; ready when its docs redirect answers through the host port and a pod reaches it by a sandbox name |
| Envoy Gateway | the [Envoy Gateway module](../envoy-gateway/README.md) in the secondary role, after Kong is ready. It has no in-cluster DNS rule, no metrics NodePort and no docs redirect of its own: Kong's redirect route carries both parents, is annotated `public` and so passes the Envoy Gateway SecurityPolicy without credentials. Ready when that redirect answers on the secondary's own forwarder port |

Kong reads no CRD of Envoy Gateway, so the CRDs the Envoy Gateway module installs leave the Kong module unaffected.

The module is ready when both gateways answer. The Tiltfile fails when the two modules list different Gateway
listeners, because the platform issues the listener certificates from the primary's list and both Gateways use them.
It also fails when `e2e.env` drifts from Kong's.

The suite's default paths reach Kong, so `e2e.env` carries Kong's known findings, pods and metrics. The capability
`coexistence` runs T-39 and T-40 ([coexistence tests](../../../../test/e2e/README.md#coexistence-tests)). T-53 (the `apiKey`
query parameter at the backend) dials the secondary, because only the Envoy Gateway side can remove it, and follows
`API_KEY_STRIP_QUERY` like the Envoy Gateway module.

## Routes on both gateways

Every release of this module runs the `sandbox-route-parents` Helm post-renderer. For each HTTPRoute whose parent
references include `GATEWAY_REF`, it adds the same reference to `GATEWAY_REF_ALT`. Documents without such a route pass
through unchanged, and the release namespace fills in a parent reference without a namespace. Kong reads its plugin
annotations and ignores the auth-mode annotation Envoy Gateway's routes carry; Envoy Gateway forwards that annotation to
the authorization service and ignores Kong's. The overlays in `workloads/` set it where a chart offers a way; for the
routes whose chart offers none (the charts' block routes, the web app's root redirect and the primary's docs redirect)
the post-renderer sets it from `ROUTE_ANNOTATIONS` in `gateways.env`, and refuses a route that already carries another
value.

A route that only one gateway can serve carries the annotation `sandbox.unique.test/only-gateway`. With `primary` the
post-renderer leaves it on `GATEWAY_REF`; with `secondary` it moves its parent references to `GATEWAY_REF_ALT`.
`workloads/` uses this for the routes whose behaviour the application charts express only in a Kong annotation:

| Route | Kong | Envoy Gateway |
| --- | --- | --- |
| default route of `sandbox-echo` and `sandbox-stream` | the chart's route with `konghq.com/strip-path`, renamed `<app>-kong` | `<app>-default`, the chart's name, with a `URLRewrite` filter (`ReplacePrefixMatch: /`) |
| `sandbox-web-default` | the same route on both; its plugin annotation is written once, because the chart writes it twice and the post-renderer's YAML parser rejects a duplicate key | the same route; Envoy Gateway does not strip the `Upgrade` header there (T-22 is a known finding on both gateways) |

A single route with the `URLRewrite` filter for both does not work on Kong. Kong turns the filter into regular
expression paths and ranks them above the plain prefixes of the block route, so `/sandbox-echo/metrics/` reached the
JWT route (T-21). Turning the block route into an expression too made the order change again, depending on which route
changed last, until the probe route lost to the default route. Measured on this sandbox, so each gateway gets its own
form of the default route. The block routes stay the chart's, on both gateways.

### Options not taken

- **A second release per chart for the second gateway.** It would duplicate every Deployment and Service, and the
  routes of the two releases would clash by name.
- **Chart values.** The built-in routes of the application charts take one Gateway. Declaring every route again as
  an extra route would copy the charts' routes and drift from them. The identity provider charts have parent
  references of their own shape.
- **Patching the routes after the install** (a `kubectl patch` resource). The next `helm upgrade` reverts the
  patch, and `make static/render` would not show what runs.
- **One Gateway for both controllers.** A Gateway has one GatewayClass, so only one controller programs it.
- **An executable post-renderer or kustomize.** Helm 4 takes a post-renderer only as a plugin, and a kustomize patch
  names routes one by one, where the rule is "every route on `GATEWAY_REF`". A wrapper would be a shell script.

The post-renderer is a Go program, built into `.tools/helm/plugins` before the first release, which `HELM_PLUGINS`
points at. It runs in `make static/render` too, so the static checks see the routes with both parents.

## The traffic shift

`make sandbox/shift WEIGHTS=<primary>/<secondary>` sets how the forwarder spreads new connections
([two gateways](../../platform/README.md#two-gateways)). In-flight long-lived connections do not move: the
forwarder is a TCP proxy that picks the upstream when a connection opens. A WebSocket, an SSE stream or a keep-alive
client stays on the gateway it opened on at every weight, the rollback included, until it closes. T-40 checks that
those connections keep delivering.

## Measured

macOS Docker Desktop (arm64, 12 CPUs, 31 GiB VM, one control-plane and two workers, two replicas of each gateway):

| | |
| --- | --- |
| memory of the sandbox containers at peak (`docker stats`, nodes and forwarder) | 4.5 to 5.8 GiB over a full run |
| a new weight in force for new connections after `make sandbox/shift` starts | about 0.1 s; at 50/50 the first connection on the second gateway came after about 1.1 s |
