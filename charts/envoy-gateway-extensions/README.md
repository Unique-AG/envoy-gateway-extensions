# envoy-gateway-extensions

Everything a tenant needs around [Envoy Gateway](https://gateway.envoyproxy.io/) to put the external authorization
service in front of its routes: the proxy fleet, an optional Gateway, and the policies that point the proxies at the
service. The service itself is the dependency [envoy-gateway-ext-authz](../envoy-gateway-ext-authz/README.md).

The Envoy Gateway controller and its CRDs are **not** part of this chart. Install them first; the chart refers to
Gateway API and Envoy Gateway kinds only. The chart is checked against the Envoy Gateway CRDs of the version the
sandbox pins.

## Install

> [!WARNING]
> Not released yet. No chart or image is published, so install from a checkout of the repository until the first
> release. The service image has to exist too: the sandbox builds and loads it for you (`make sandbox/up`); for another
> cluster build it with `make image/build`, push it and set `extAuthz.image.repository` and `extAuthz.image.tag`.
>
> ```sh
> eval "$(make -s tools/env)"   # the pinned helm first on the PATH
> make charts/deps              # packs the service chart into this chart
> helm install envoy-gateway-extensions charts/envoy-gateway-extensions \
>   --namespace envoy-gateway-extensions --create-namespace --values my-values.yaml
> ```

A release will publish this chart and its dependency to `oci://ghcr.io/unique-ag/helm-charts` under the version of the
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
| SecurityPolicy on the Gateway | the only SecurityPolicy: gRPC `extAuth` to the service with the route's metadata, so the service decides every request by the auth mode its HTTPRoute chooses (see [Annotate your HTTPRoute](#annotate-your-httproute)), and the CORS settings |
| ClientTrafficPolicy (switchable) | identity headers a client could spoof, and `x-service-id`, removed before routing, client address handling, request header limit, underscore headers |
| BackendTrafficPolicy | default timeouts on the Gateway (switchable), other timeouts per route list entry |
| ReferenceGrant | only when the Gateway, and so its SecurityPolicy, lives outside the release namespace: lets the policy refer to the service |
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
| Mode of a route | application team, with the annotation on its HTTPRoute | JWT: a route without the annotation is checked as JWT | the annotation `gateway.envoyproxy.io/unique-auth` |
| Modes a namespace may choose | gateway team: which namespaces may leave JWT | none: every route is checked as JWT | `extAuthz.config.routes.allowedModes` |
| ReferenceGrant | owner of the release namespace | only for a Gateway in another namespace | follows `gateway.namespace` |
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
  service (403) before the proxy gives up. The chart reads these durations in every unit the service accepts, compound as in `1m30s`, and fails the render on
  any other value. The units are:
  - `ns`
  - `us`
  - `ms`
  - `s`
  - `m`
  - `h`
- **Failures on the way to the service.** `extAuth.backendSettings` is written into the `extAuth` as Envoy Gateway's
  `backendSettings`. By default a Check is retried once, and only when it never reached the service (connect failure,
  refused stream, reset before the request), so a ticket redemption is never replayed; Envoy Gateway ignores
  `retry.perRetry.timeout` on this connection, so `extAuth.timeout` bounds both attempts. An active gRPC health check on
  the service's port takes a stopping pod out within one interval, because the service reports `NOT_SERVING` as soon as
  it is told to stop, and outlier detection ejects a pod after two refused or reset connections. Override any key, set
  one to `null` to drop it, or set `extAuth.backendSettings: null` for none.
- **Every route calls the service.** The one SecurityPolicy on the Gateway applies to every route, and sends the route's
  metadata (`includeRouteMetadata`), from which the service reads the mode. A public route is a Check that the service
  allows after removing the identity headers; a blocked route is a Check it refuses. A SecurityPolicy that targets a route
  replaces the Gateway's for that route, so such a route is not checked at all: nobody but the gateway team should
  create one (see [Annotate your HTTPRoute](#annotate-your-httproute)). The per-route BackendTrafficPolicy repeats the
  connection timeouts of the Gateway's for the same reason.
- **One CORS block.** The proxy answers a CORS preflight from the policy's `cors` settings before it asks the service, so
  a preflight works on routes of every mode, and an actual request still needs the mode's credentials.
- **Early header removal.** `clientTraffic.removeRequestHeaders` is removed from every request before routing, so a
  client cannot spoof those headers. The default is the identity headers the service sets, minus `x-user-id` and
  `x-company-id`, which the API-key mode reads from the client, plus `x-service-id`, the header of internal callers; the
  service README's [decisions](../../services/envoy-gateway-ext-authz/README.md#decisions) are the single source of the
  header list. The service sets `x-company-name` and `x-company-domain` as labels for
  logs; no backend known to us reads them to authorize a request, so they are stripped early rather than kept as a
  contract with the backends. The service replaces or removes `x-user-id` and `x-company-id` on every request it
  accepts, on the JWT and the API-key routes, and removes them on public routes, so no HTTPRoute needs a filter of its
  own for them. With
  `clientTraffic.trustedHops: 0` a client's `X-Forwarded-For` and `X-Real-IP` are removed as well: nothing in front of the
  proxy sets them, so the leftmost entry a backend sees is the peer's address.
- **Idle connections.** `backendTraffic.upstreamIdleTimeout` must stay below the keep-alive time of the backends, or a
  proxy reuses a connection a backend has already closed and the client sees a 502.

## Annotate your HTTPRoute

An application chart chooses the auth mode of its route; the gateway team decides what each mode does and which
namespaces may leave the default. The chart sets one annotation on the HTTPRoute:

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

The service README's [route modes](../../services/envoy-gateway-ext-authz/README.md#route-modes) are the reference:
why the annotation needs the `gateway.envoyproxy.io/` prefix (Envoy Gateway forwards no other annotation), and each
refusal with its reason. In short, it fails closed:

- A value outside the four, also a typo, another case or an empty value, is refused with 403; it never falls back to a
  mode.
- A mode besides `jwt` is allowed only in the namespaces `extAuthz.config.routes.allowedModes` grants it to, for
  example `{apps: [api-key, public]}`; everywhere else the route is refused with 403. Empty (the default), every route
  is checked as JWT.
- A change of the annotation takes effect when Envoy Gateway has pushed the route again, without a change to this chart
  or a restart of the service.

The annotation is part of the HTTPRoute, so whoever may edit a team's HTTPRoutes chooses their mode: the Kubernetes RBAC
on HTTPRoutes is the trust boundary, and the grant map limits what a namespace can choose. A team must not attach a
SecurityPolicy of its own to a route: it replaces the Gateway's, and the route is then not checked by the service at
all. Envoy Gateway lists such routes in the condition `Overridden` of the Gateway's policy; restrict SecurityPolicies
to the gateway team with RBAC or an admission policy.
[Decision 0010](../../docs/decisions/0010-choose-the-auth-mode-by-an-annotation-on-the-teams-httproute.md) records why
the mode is an annotation under one policy.

## Values that matter

| Value | Purpose |
| --- | --- |
| `extAuthz` | the values of the service chart (the dependency `envoy-gateway-ext-authz` under a lowerCamelCase alias), for example `config` (set `config.jwt.audience`, see its README, and grant the route modes in `config.routes.allowedModes`), `secrets` and `networkPolicy` |
| `gatewayClass` | `create`, the class name the Gateway uses and the controller that serves it |
| `envoyProxy` | `create`, replicas or autoscaling, the Service (name, type, annotations), the Deployment's name and update strategy, pod labels, affinity, resources, shutdown |
| `gateway` | `create` and `listeners`, or the name and namespace of the Gateway the policies attach to |
| `extAuth` | timeout, the backend settings of the connection to the service and the CORS settings |
| `clientTraffic` | `enabled`, headers to remove, trusted proxy hops, header size limit, underscore action |
| `backendTraffic` | `enabled` for the Gateway's policy, default request, connect and upstream idle timeouts, and the route list with other timeouts |
| `grafana.dashboard` | off by default; `labels` is what the sidecar of the Grafana installation selects on, `namespace` and `annotations` place it |

`values.schema.json` validates the umbrella's own values; a typo in a key, a key that is not lowerCamelCase or an invalid
duration fails the render. `extAuthz` is checked by the service chart's own schema, which Helm applies to the values
under the alias, so a missing endpoint or an unknown key there fails the install with that chart's message.

## Dashboard

`dashboards/envoy-gateway-ext-authz.json` shows, for the service:

- the decisions
- the denials
- the check latency
- the dependency errors

and, for the proxy, the request rate, status codes and latency. It queries the service's own metrics and the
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
- Anything specific to one environment (an address for the load balancer, the grants of the route modes, metrics
  exposure) belongs to the values of that environment, not to the chart.

## Checks

`make charts/check` lints both charts strictly, runs their helm-unittest suites (`tests/*_test.yaml`; the suites in
`tests/schema-skipped/` run without the values schemas, for the template checks the schemas would answer first),
renders them with the files in their `ci/` folders, validates the output against the Kubernetes and Envoy Gateway
schemas and runs kube-linter. `charts/envoy-gateway-ext-authz` is packed into this
chart's `charts/` folder by `make charts/deps`; neither that folder nor `Chart.lock` is committed.
