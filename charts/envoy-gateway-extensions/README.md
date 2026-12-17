# envoy-gateway-extensions

The gateway chart puts the authorization service in front of your routes, with [Envoy Gateway](https://gateway.envoyproxy.io/).
It installs the proxy fleet, an optional Gateway, and the policies that point the proxies at the service. The service
itself comes from the [service chart](../envoy-gateway-ext-authz/README.md), a dependency.

The Envoy Gateway controller and its CRDs are **not** part of this chart. Install them first. The chart is checked
against the Envoy Gateway CRDs of the version the sandbox pins.

## Install

> [!WARNING]
> Not released yet. No chart or image is published, so install from a checkout of the repository until the first
> release. The service image has to exist too. The sandbox builds it for you (`make sandbox/up`). For another cluster,
> build it with `make image/build`, push it, and set `extAuthz.image.repository` and `extAuthz.image.tag`.
>
> ```sh
> eval "$(make -s tools/env)"   # the pinned helm first on the PATH
> make charts/deps              # packs the service chart into this chart
> helm install envoy-gateway-extensions charts/envoy-gateway-extensions \
>   --namespace envoy-gateway-extensions --create-namespace --values my-values.yaml
> ```

A release will publish this chart and its dependency to `oci://ghcr.io/unique-ag/helm-charts`. The published copy
names the service's image by digest. Always pin the version:

```sh
helm install envoy-gateway-extensions oci://ghcr.io/unique-ag/helm-charts/envoy-gateway-extensions \
  --version 0.1.0 --namespace envoy-gateway-extensions --create-namespace
```

What each part of the version means is in [Versioning](../../docs/reference/versioning.md). Which version to pin is in
[Versions and snapshots](../../docs/how-to/versions-and-snapshots.md).

## What it creates

| Object | Purpose |
| --- | --- |
| GatewayClass and EnvoyProxy | the class, and the proxy fleet: a load balancer Service, replicas or autoscaling, a disruption budget, graceful shutdown; both can be switched off ([Ownership](#ownership)) |
| Gateway (optional) | created with `gateway.create`; otherwise `gateway.name` names an existing Gateway |
| SecurityPolicy on the Gateway | the only SecurityPolicy: sends every request to the service, which decides by the route's mode ([Annotate your HTTPRoute](#annotate-your-httproute)), and the CORS settings |
| ClientTrafficPolicy (switchable) | removes headers a client could fake, handles the client address, limits header size |
| BackendTrafficPolicy | default timeouts on the Gateway (switchable) |
| ReferenceGrant | only for a Gateway in another namespace: lets its policy refer to the service |
| Dashboard ConfigMap (optional) | a Grafana dashboard for the service and the proxy, with `grafana.dashboard.enabled` |
| PodMonitor (optional) | scrapes the proxies of the Gateway, with `podMonitor.enabled` |

## Ownership

The chart is built for the team that runs the gateway. Where a platform or a cluster administrator already owns an
object, its switch leaves it to them.

| Object | Typical owner | Default | Switch |
| --- | --- | --- | --- |
| GatewayClass (cluster-scoped) | cluster administrator or platform | created | `gatewayClass.create` |
| EnvoyProxy | platform or gateway team | created | `envoyProxy.create`, empty follows `gatewayClass.create` |
| Gateway | platform | not created | `gateway.create` |
| ClientTrafficPolicy on the Gateway | platform or gateway team | created | `clientTraffic.enabled` |
| BackendTrafficPolicy on the Gateway | platform or gateway team | created | `backendTraffic.enabled` |
| SecurityPolicy on the Gateway | gateway team | created | none: it is the point of the chart |
| Mode of a route | application team, with the annotation on its HTTPRoute | JWT: a route without the annotation is checked as JWT | the annotation `gateway.envoyproxy.io/unique-auth` |
| ReferenceGrant | owner of the release namespace | only for a Gateway in another namespace | follows `gateway.namespace` |
| Service, its Deployment and the objects around it | gateway team | created | the service chart's own values |

Only one policy of a kind takes effect on a target. A platform that already has a ClientTrafficPolicy or a
BackendTrafficPolicy on the Gateway switches the chart's off.

<details><summary>Details: how the controller finds the EnvoyProxy</summary>

- With the chart's GatewayClass, its `parametersRef` names the EnvoyProxy in the release namespace.
- Without it, but with `gateway.create`, the Gateway's `infrastructure.parametersRef` names it. The EnvoyProxy then
  lives in the Gateway's namespace, the only one where Envoy Gateway resolves that reference.
- With neither, nothing refers to it. The owner of the class or the Gateway points their `parametersRef` at it, or
  switches it off with `envoyProxy.create: false`.
- A GatewayClass created without the EnvoyProxy carries no reference. The controller's default proxy settings apply.

</details>

## Contract

- **Fail closed.** When the service cannot be reached or does not answer in time, the client gets 503. No setting lets
  requests through unchecked: `extAuth.failOpen` can only be `false`.
- **The service answers first.** The render fails unless `extAuth.timeout` is longer than the service's dependency
  timeouts. So the service refuses a slow dependency itself, with 401 for the API key validator and 403 for the key set,
  before the proxy gives up.
- **Every route calls the service.** The one SecurityPolicy on the Gateway applies to every route. The service reads
  the route's mode from its metadata. Do not add a SecurityPolicy to a single route: it replaces the Gateway's, and the
  route is then not checked at all.
- **One CORS block.** The proxy answers a CORS preflight before it asks the service. A preflight works on routes of
  every mode; the actual request still needs the mode's credentials. A browser keeps the answer for
  `extAuth.cors.maxAge`, an hour by default, so a changed origin list reaches an open browser within that hour.
- **Early header removal.** Headers a client could fake are removed before routing. The service replaces or removes
  `x-user-id` and `x-company-id` itself, so no HTTPRoute needs a filter for them.
- **Idle connections.** Keep `backendTraffic.upstreamIdleTimeout` below the keep-alive time of the backends. Otherwise
  the proxy reuses a connection the backend has closed, and the client sees 502.

<details><summary>Details</summary>

- `extAuth.statusOnError` is the status the client gets when the service fails: 503 by default.
- The chart reads the service's durations in every unit the service accepts (`ns`, `us`, `ms`, `s`, `m`, `h`, and
  compounds such as `1m30s`). It fails the render on any other value.
- `extAuth.backendSettings` is passed to Envoy Gateway as the connection settings to the service. By default:
  - A check is retried once, only when it never reached the service, so a ticket redeem is never replayed.
    `extAuth.timeout` bounds both attempts.
  - An active gRPC health check takes a stopping pod out within one interval.
  - Outlier detection ejects a pod after two refused or reset connections.

  Override any key, set one to `null` to drop it, or set `extAuth.backendSettings: null` for none.
- `clientTraffic.removeRequestHeaders` defaults to the identity headers the service sets, minus `x-user-id` and
  `x-company-id`, plus `x-service-id`. API-key mode reads those two from the client. The service README's
  [decisions](../../docs/reference/authorization-service-behaviour.md#decisions) are the single source of the header list.
- `x-company-name` and `x-company-domain` are labels for logs. No known backend authorizes by them, so they are
  removed early.
- With `clientTraffic.trustedHops: 0`, a client's `X-Forwarded-For` and `X-Real-IP` are removed too. The leftmost
  entry a backend sees is then the peer's address.
- Set `clientTraffic.trustedHops` for each environment to the number of proxies in front of the gateway, such as 1
  behind one load balancer that adds `X-Forwarded-For`. With 0 behind such a proxy, every request seems to come from
  the proxy's address; with too many, a client can choose its own address.

</details>

## Annotate your HTTPRoute

An application chart chooses the auth mode of its route. The gateway team decides what each mode does. The chart sets
one annotation on the HTTPRoute:

```yaml
metadata:
  annotations:
    gateway.envoyproxy.io/unique-auth: api-key
```

| Value | Mode | What the service does |
| --- | --- | --- |
| none (no annotation) or `jwt` | JWT | checks the bearer token |
| `api-key` | API key | checks the API key |
| `public` | no authentication | allows the request and removes the identity headers a client could spoof |
| `blocked` | blocked | refuses every request with 403 |

- Any other value, a typo included, is refused with 403. It never falls back to another mode.
- A change takes effect once Envoy Gateway has pushed the route again. Nothing restarts.
- Keep the `gateway.envoyproxy.io/` prefix: Envoy Gateway forwards no other annotation.

The [route modes](../../docs/reference/authorization-service-behaviour.md#route-modes) of the authorization service are the reference.

**Trust boundary.** Whoever may edit a team's HTTPRoutes chooses their mode, so Kubernetes RBAC on HTTPRoutes is the
trust boundary. A team must not attach a SecurityPolicy of its own to a route: the route would not be checked at all.
Envoy Gateway lists such routes in the `Overridden` condition of the Gateway's policy. Restrict SecurityPolicies to the
gateway team with RBAC or an admission policy.
[Decision 0010](../../docs/decisions/0010-choose-the-auth-mode-by-an-annotation-on-the-teams-httproute.md) records why
the mode is an annotation.

## Values that matter

The [gateway chart values](../../docs/reference/gateway-chart-values.md) list every value with its type and default. These
are the ones to look at first:

| Value | Purpose |
| --- | --- |
| `extAuthz` | the values of the [service chart](../envoy-gateway-ext-authz/README.md), such as `config`, `secrets` and `networkPolicy` |
| `gatewayClass` | `create`, the class name the Gateway uses and the controller that serves it |
| `envoyProxy` | `create`, replicas or autoscaling, the Service (name, type, annotations), the Deployment's name and update strategy, pod labels, affinity, resources, shutdown |
| `gateway` | `create` and `listeners`, or the name and namespace of the Gateway the policies attach to |
| `extAuth` | timeout, the backend settings of the connection to the service and the CORS settings |
| `clientTraffic` | `enabled`, headers to remove, trusted proxy hops, header size limit, underscore action |
| `backendTraffic` | `enabled` for the Gateway's policy, and its request, stream idle, connect and upstream idle timeouts |
| `envoyProxy.accessLog` | `enabled` to switch the proxies' access log off, `json` for its fields; see [Access log](#access-log) |
| `podMonitor` | off by default; `namespace` is where the proxies run, the Gateway's by default, and `labels` what the Prometheus installation selects on |
| `grafana.dashboard` | off by default; `labels` is what the sidecar of the Grafana installation selects on, `namespace` and `annotations` place it |

A schema checks the values. A typo in a key or an invalid duration fails the render. The values under `extAuthz` are
checked by the service chart's own schema.

## Access log

Each proxy writes one JSON line per request on stdout. The line has Envoy Gateway's default fields, among them the
client address in `downstream_remote_address` and `x-forwarded-for`. A request the service refused also carries the
service's reason in `authz_reason`, the same reason as in the service's refusal metric. A request the service let
through has no reason in `authz_reason`.

Set a field of `envoyProxy.accessLog.json` to `null` to drop it, or add one. The fields apply only to the EnvoyProxy
the chart creates; an EnvoyProxy of the platform needs the `authz_reason` field added there.

`envoyProxy.accessLog.enabled: false` turns the access log off: the EnvoyProxy gets `telemetry.accessLog.disable: true`
and no `json` fields. The default is `true`.

## Dashboard

The dashboard shows the service's decisions, denials, check latency and dependency errors. For the proxy, it shows the
request rate, status codes and latency. Prometheus must scrape both the service and the proxies.

- `extAuthz.serviceMonitor.enabled` scrapes the service. It needs the Prometheus Operator CRDs.
- With the network policy on, `extAuthz.networkPolicy.metrics` must admit the Prometheus pods to the metrics port.
- `podMonitor.enabled` scrapes the proxies. In Envoy Gateway's default deploy mode they run in the controller's
  namespace, so set `podMonitor.namespace` to it.

The sandbox shows both scrapes and the dashboard in its [monitoring stage](../../dev/sandbox/README.md#monitoring).

## Timeouts

By default a request has no total time limit, and 60 s without a byte in either direction end it:

- A backend that sends nothing for 60 s before it answers gets the client a 504.
- A stream that falls silent for 60 s after its first bytes is cut.
- A client that stops its upload for 60 s gets a 408.
- A stream that keeps sending is never cut, however long it runs.

The chart creates one BackendTrafficPolicy, on the Gateway, with `requestTimeout`, `streamIdleTimeout`,
`connectTimeout` and `upstreamIdleTimeout` of `backendTraffic`. A team's HTTPRoute `timeouts.request` wins over
`requestTimeout`; the idle time still applies.

Route policies belong to the applications. A route that needs other timeouts than the Gateway's, or that must refuse a
WebSocket upgrade, ships its own BackendTrafficPolicy. A route policy replaces the Gateway's, so every timeout must be
written again: a missing `requestTimeout` is Envoy's 15 s, and a missing `streamIdleTimeout` with a `requestTimeout` of
`0s` is no limit at all. `httpUpgrade` with any protocol but websocket makes the route answer a websocket upgrade with
403 and serve every other request:

```yaml
apiVersion: gateway.envoyproxy.io/v1alpha1
kind: BackendTrafficPolicy
metadata:
  name: my-route
spec:
  targetRefs:
    - group: gateway.networking.k8s.io
      kind: HTTPRoute
      name: my-route
      # Optional: one named rule of the route, for a WebSocket path that shares it.
      sectionName: websocket
  timeout:
    http:
      requestTimeout: 0s
      streamIdleTimeout: 20m
      connectionIdleTimeout: 60s
    tcp:
      connectTimeout: 10s
  # Refuses a websocket upgrade with 403, for a browser front end.
  httpUpgrade:
    - type: spdy/3.1
```

What fits each kind of traffic:

| Traffic | `requestTimeout` | `streamIdleTimeout` |
| --- | --- | --- |
| answers that must not take longer than a set time | a little above the longest answer | the default |
| streams that stay silent for minutes | the default | longer than the longest silence |
| WebSockets that stay open without traffic | the default | longer than the idle time to support |

The sandbox's [Envoy Gateway module](../../dev/sandbox/gateways/envoy-gateway/README.md) applies such route policies.

## Prerequisite and what stays outside

- The Envoy Gateway controller and its CRDs, and the Gateway API CRDs, are installed separately.
- The service admits the proxies from `extAuthz.networkPolicy.proxy.namespace`: `envoy-gateway-system` by default.
  When the proxies run in another namespace, set it to that namespace.
- Certificates for the listeners are the Gateway's business: `gateway.listeners` refers to existing Secrets.
- Backends admit the proxies by the labels Envoy Gateway sets on its pods (`app.kubernetes.io/component=proxy`,
  `app.kubernetes.io/managed-by=envoy-gateway`, in the namespace of the proxies) or by `envoyProxy.podLabels`.
  `app.kubernetes.io/name` of the proxy pods is fixed by the controller.
- Anything specific to one environment, such as a load balancer address, belongs to that environment's values.

## Checks

`make charts/check` lints both charts, runs their unit tests, renders them with the files in their `ci/` folders and
validates the output against the Kubernetes and Envoy Gateway schemas. `make charts/deps` packs the service chart into
this chart; the packed copy and `Chart.lock` are not committed.
