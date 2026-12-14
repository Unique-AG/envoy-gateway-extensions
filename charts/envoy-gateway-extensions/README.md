# envoy-gateway-extensions

Everything a tenant needs around [Envoy Gateway](https://gateway.envoyproxy.io/) to put the external authorization
service in front of its routes: the proxy fleet, an optional Gateway, and the policies that point the proxies at the
service. The service itself is the dependency [envoy-gateway-ext-authz](../envoy-gateway-ext-authz/README.md).

The Envoy Gateway controller and its CRDs are **not** part of this chart. Install them first; the chart refers to
Gateway API and Envoy Gateway kinds only. The chart is checked against the Envoy Gateway CRDs of the version the
sandbox pins.

## Install

A release publishes this chart and its dependency to `oci://ghcr.io/unique-ag/helm-charts` under the version of the
release; the published copy names the service's image by digest. Always pin the version:

```sh
helm install envoy-gateway-extensions oci://ghcr.io/unique-ag/helm-charts/envoy-gateway-extensions \
  --version 0.1.0 --namespace envoy-gateway-extensions --create-namespace
```

What each part of the version means is in [Versioning](../../docs/reference/versioning.md); the snapshot versions a test
environment can follow are in the [publishing guide](../../docs/how-to/publish.md#snapshots).

## What it creates

| Object | Purpose |
| --- | --- |
| GatewayClass and EnvoyProxy | the class, and the proxy fleet it parameterizes: a LoadBalancer Service with a fixed name and `externalTrafficPolicy: Local`, replicas or autoscaling, a PodDisruptionBudget, affinity, pod labels, graceful shutdown (both switchable, see [Ownership](#ownership)) |
| Gateway (optional) | the listeners of `gateway.listeners`, when `gateway.create` is on; an application that brings its own Gateway names it in `gateway.name` instead |
| SecurityPolicy on the Gateway | gRPC `extAuth` to the JWT mode of the service, so a route that no mode label and no list names is protected |
| SecurityPolicy per mode and namespace (optional) | one per mode in every namespace of `extAuth.selectors.namespaces`, selecting the HTTPRoutes that carry the mode label (see [Choosing the auth mode of a route](#choosing-the-auth-mode-of-a-route)) |
| SecurityPolicy per route list entry | API-key routes (`extAuth` to the API-key mode), no-auth routes (no `extAuth`) and blocked routes (every request denied) |
| ClientTrafficPolicy (switchable) | identity headers a client could spoof, and `x-service-id`, removed before routing, client address handling, request header limit, underscore headers |
| BackendTrafficPolicy | default timeouts on the Gateway (switchable), other timeouts per route list entry |
| ReferenceGrant | only when the Gateway's policy or an API-key policy lives outside the release namespace (a namespace of `extAuth.selectors.namespaces` always has one): lets it refer to the service (the no-auth and blocked policies refer to nothing) |
| Dashboard ConfigMap (optional) | a Grafana dashboard for the service and the proxy, when `grafana.dashboard.enabled` is on |

## Ownership

The chart is built for the team that runs the gateway. Where a platform or a cluster administrator already owns an object,
its switch leaves it to them.

| Object | Typical owner | Default | Switch |
| --- | --- | --- | --- |
| GatewayClass (cluster-scoped) | cluster administrator or platform | created | `gatewayClass.create` |
| EnvoyProxy | platform or gateway team | created | `envoyProxy.create`, empty follows `gatewayClass.create` |
| Gateway | platform | not created | `gateway.create` |
| ClientTrafficPolicy on the Gateway | platform or gateway team | created | `clientTraffic.enabled` |
| BackendTrafficPolicy on the Gateway | platform or gateway team | created | `backendTraffic.enabled` |
| SecurityPolicy on the Gateway | gateway team | created | none: it is the point of the chart |
| Mode of a route | application team, with the mode label on its HTTPRoute | none: a route without the label keeps the JWT mode | the label, read in `extAuth.selectors.namespaces` |
| Policies of the modes | gateway team: what each mode does | only in the namespaces listed | `extAuth.selectors.namespaces` |
| Policies of the route lists | application team decides, gateway team edits the list | only for listed routes | one entry per list |
| ReferenceGrant | owner of the release namespace | only for the Gateway's or API-key policies in other namespaces | follows `gateway.namespace`, `extAuth.selectors.namespaces` and `extAuth.apiKeyRoutes` |
| Service, its Deployment and the objects around it | gateway team | created | the service chart's own values |

Only one policy of a kind takes effect on a target, so a platform that already has a ClientTrafficPolicy or a
BackendTrafficPolicy on the Gateway switches the chart's off; the per-route BackendTrafficPolicies stay. The EnvoyProxy
reaches the controller through a reference:

- with the chart's GatewayClass, its `parametersRef` names the EnvoyProxy in the release namespace;
- without it, but with `gateway.create`, the Gateway's `infrastructure.parametersRef` names it, and the EnvoyProxy lives in
  the Gateway's namespace, the only one Envoy Gateway resolves that reference in;
- with neither, nothing refers to it: the owner of the class or of the Gateway must point their `parametersRef` at it,
  or switch it off with `envoyProxy.create: false` and keep their own;
- a GatewayClass created without the EnvoyProxy carries no reference, and the controller's default proxy settings apply.

## Contract

- **Fail closed.** `extAuth.failOpen` can only be `false` (the schema refuses anything else). When the service
  cannot be reached or does not answer within `extAuth.timeout`, the client gets `extAuth.statusOnError`. A Check
  takes at most the service's longest dependency timeout (`timeouts.dependency` or `apiKey.timeout` of
  `extAuthz.config`), and the render fails unless `extAuth.timeout` is longer, so a slow dependency is refused by the
  service (403) before the proxy gives up. The chart reads these durations in every unit the service accepts (`ns`,
  `us`, `ms`, `s`, `m`, `h`, compound as in `1m30s`) and fails the render on any other value.
- **Failures on the way to the service.** `extAuth.backendSettings` is written into every `extAuth` as Envoy Gateway's
  `backendSettings`. By default a Check is retried once, and only when it never reached the service (connect failure,
  refused stream, reset before the request), so a ticket redemption is never replayed; Envoy Gateway ignores
  `retry.perRetry.timeout` on this connection, so `extAuth.timeout` bounds both attempts. An active gRPC health check on
  the service's port takes a stopping pod out within one interval, because the service reports `NOT_SERVING` as soon as
  it is told to stop, and outlier detection ejects a pod after two refused or reset connections. Override any key, set
  one to `null` to drop it, or set `extAuth.backendSettings: null` for none.
- **A route policy replaces the Gateway's.** A route with a mode label or in an `extAuth` list gets its own
  SecurityPolicy, and for that route the Gateway's `extAuth` and CORS no longer apply. So the chart writes
  `extAuth.cors` into every policy, and the per-route BackendTrafficPolicy repeats the connection timeouts of the
  Gateway's.
- **No-auth means no `extAuth` in the route's policy.** The route is public; only CORS applies, and no service removes
  a client's `x-user-id` or `x-company-id` (see the next point).
- **Early header removal.** `clientTraffic.removeRequestHeaders` is removed from every request before routing, so a
  client cannot spoof those headers. The default is the identity headers the service sets, minus `x-user-id` and
  `x-company-id`, which the API-key mode reads from the client, plus `x-service-id`, the header of internal callers; the
  service README's [decisions](../../services/envoy-gateway-ext-authz/README.md#decisions) are the single source of the
  header list. The service sets `x-company-name` and `x-company-domain` for parity with the Kong plugins and as labels for
  logs; no backend known to us reads them to authorize a request, so they are stripped early rather than kept as a
  contract with the backends. The service replaces or removes `x-user-id` and `x-company-id` on every request it
  accepts, on the JWT and the API-key routes. On a no-auth route a client's copies reach the backend unless the HTTPRoute removes
  them itself, with a filter in each rule:
  `{type: RequestHeaderModifier, requestHeaderModifier: {remove: [x-user-id, x-company-id]}}`. With
  `clientTraffic.trustedHops: 0` a client's `X-Forwarded-For` and `X-Real-IP` are removed as well: nothing in front of the
  proxy sets them, so the leftmost entry a backend sees is the peer's address.
- **Idle connections.** `backendTraffic.upstreamIdleTimeout` must stay below the keep-alive time of the backends, or a
  proxy reuses a connection a backend has already closed and the client sees a 502.
- **Route lists** are `{name, namespace, routes}`: a policy named after the list and `name`, in `namespace` (default the
  release namespace), attached to the HTTPRoutes in `routes`. They are the central alternative to the mode label, kept
  for the migration.

## Choosing the auth mode of a route

An application chart chooses the mode of its route; the gateway team decides what each mode does. The chart sets one
label on the HTTPRoute, with the key `extAuth.selectors.labelKey` (`unique-ag.github.io/auth-mode` by default):

| Value | Mode | What the policy does |
| --- | --- | --- |
| `api-key` | API key | `extAuth` to the API-key port of the service |
| `none` | no authentication | no `extAuth`, only CORS |
| `blocked` | blocked | every request denied with 403, without a call to the service |

A route without the label, or with any other value, gets no policy of its own, so the Gateway's policy applies: the
JWT mode. A typo therefore fails closed. The label is read only on HTTPRoutes, and only in the namespaces of
`extAuth.selectors.namespaces`: for each, the chart renders one SecurityPolicy per mode whose `targetSelectors` match
the label value. A new route needs no change to this chart; a new namespace needs one entry. With the list empty (the
default) no label is read.

A route labelled `none` reaches no service, so nothing replaces a client's `x-user-id` and `x-company-id` there: the
application chart must remove them in each rule of that route with a `RequestHeaderModifier` filter (see
[Contract](#contract)).

Each policy lives in the namespace of the routes it selects. Envoy Gateway can also select routes in other namespaces
from one policy (`targetSelectors[].namespaces`), but that needs a ReferenceGrant in every route namespace that admits
the policy, and a policy that reaches into every namespace widens what a label in any of them can switch off. One policy
per namespace keeps the scope a list the gateway team reviews; the ReferenceGrant towards the service in the release
namespace grows by one namespace instead.

**One mechanism per route.** A route that carries the label and is also named in a list is targeted by two
SecurityPolicies. The chart cannot see the labels of other releases when it renders, so it cannot refuse this. Measured
with Envoy Gateway v1.10.1 in the sandbox: one policy takes the route, and the other reports `Accepted: False` with the
reason `Conflicted` for the whole policy, although it keeps applying to its other routes. Which one wins does not follow
the mechanism: with both policies created in the same second, the one whose name sorts first won, so the list won for
one route and the label for another. A route listed and labelled with different modes has no predictable mode.

To move a route from a list to the label, label it with the same mode first, then remove the list entry: while both
exist they do the same, and only the status reports the conflict. Removing the entry first leaves the route in the JWT
mode until the label arrives.

## Values that matter

| Value | Purpose |
| --- | --- |
| `extAuthz` | the values of the service chart (the dependency `envoy-gateway-ext-authz` under a lowerCamelCase alias), for example `config` (set `config.jwt.audience`, see its README), `secrets` and `networkPolicy` |
| `gatewayClass` | `create`, the class name the Gateway uses and the controller that serves it |
| `envoyProxy` | `create`, replicas or autoscaling, the Service (name, type, annotations), the Deployment's name and update strategy, pod labels, affinity, resources, shutdown |
| `gateway` | `create` and `listeners`, or the name and namespace of the Gateway the policies attach to |
| `extAuth` | timeout, the backend settings of the connection to the service, the mode label and its namespaces (`selectors`), the three route lists and the CORS settings every policy repeats |
| `clientTraffic` | `enabled`, headers to remove, trusted proxy hops, header size limit, underscore action |
| `backendTraffic` | `enabled` for the Gateway's policy, default request, connect and upstream idle timeouts, and the route list with other timeouts |
| `grafana.dashboard` | off by default; `labels` is what the sidecar of the Grafana installation selects on, `namespace` and `annotations` place it |

`values.schema.json` validates the umbrella's own values; a typo in a key, a key that is not lowerCamelCase or an invalid
duration fails the render. `extAuthz` is checked by the service chart's own schema, which Helm applies to the values
under the alias, so a missing endpoint or an unknown key there fails the install with that chart's message.

## Dashboard

`dashboards/envoy-gateway-ext-authz.json` shows the decisions, denials, check latency and dependency errors of the
service and the request rate, status codes and latency of the proxy. It queries the service's own metrics and the
proxy's Prometheus series, so the Prometheus behind the chosen data source has to scrape both. A Go test of the service
module parses the JSON and fails on a service metric the service does not export.

`extAuthz.serviceMonitor.enabled` scrapes the service (it needs the Prometheus Operator CRDs), and with the network
policy on, `extAuthz.networkPolicy.metrics` has to admit the Prometheus pods to the metrics port. The proxies serve their
series on the admin port at `/stats/prometheus`; scraping them is the environment's business, like any metrics exposure.
The sandbox shows both scrapes and the dashboard with its optional monitoring stage
([sandbox README](../../dev/sandbox/README.md#monitoring)).

## Timeouts per route

A route that needs other times is a `backendTraffic.routes` entry with `requestTimeout` (the time for the whole answer;
`0s` for none) and `streamIdleTimeout` (the time without a byte in either direction). What fits each kind of traffic:

| Traffic | `requestTimeout` | `streamIdleTimeout` |
| --- | --- | --- |
| very long calls and event streams | the longest call | the longest call |
| answers that take a minute and a half | a little above the longest answer | the default |
| streams that stay silent for minutes | `0s` | longer than the longest silence |
| WebSockets that stay open without traffic | `0s` | longer than the idle time to support |

`ci/values-lint.yaml` has an example of each; it is what the chart checks render.

## Prerequisite and what stays outside

- The Envoy Gateway controller and its CRDs, and the Gateway API CRDs, are installed separately.
- The service admits the proxies from `extAuthz.networkPolicy.proxy.namespace`, the controller's namespace by default
  (`envoy-gateway-system`), where the controller's default deploy type runs them. With the deploy type
  `GatewayNamespace`, or a controller in another namespace, set it to the namespace the proxies run in.
- Certificates for the listeners are the Gateway's business: `gateway.listeners` refers to existing Secrets.
- Backends admit the proxies by the labels Envoy Gateway sets on its pods (`app.kubernetes.io/component=proxy`,
  `app.kubernetes.io/managed-by=envoy-gateway`, in the namespace of the proxies) or by `envoyProxy.podLabels`.
  `app.kubernetes.io/name` of the proxy pods is fixed by the controller.
- Anything specific to one environment (an address for the load balancer, the namespaces of the mode label, route
  lists, metrics exposure) belongs to the values of that environment, not to the chart.
- GRPCRoutes are not selected by the mode label nor named by the lists; they keep the Gateway's JWT mode.

## Checks

`make charts/check` lints both charts strictly, runs their helm-unittest suites (`tests/*_test.yaml`; the suites in
`tests/schema-skipped/` run without the values schemas, for the template checks the schemas would answer first),
renders them with the files in their `ci/` folders, validates the output against the Kubernetes and Envoy Gateway
schemas and runs kube-linter. `charts/envoy-gateway-ext-authz` is packed into this
chart's `charts/` folder by `make charts/deps`; neither that folder nor `Chart.lock` is committed.
