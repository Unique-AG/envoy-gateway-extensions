# Gateway module: Envoy Gateway

A sandbox gateway module that runs the Envoy Gateway controller of `ENVOY_GATEWAY_CHART_VERSION`, the external
authorization service of
[`services/envoy-gateway-ext-authz`](../../../../services/envoy-gateway-ext-authz/README.md) and the umbrella chart
[`charts/envoy-gateway-extensions`](../../../../charts/envoy-gateway-extensions/README.md), which provides the
authentication of the routes as Envoy Gateway policies. The suite runs against it unchanged: `GATEWAY=envoy-gateway make sandbox/e2e`.
Everything runs from public images and charts; no registry login is needed, unless the module installs a private
published chart ([A published chart](#a-published-chart)).

The controller and the umbrella chart are installed as they would be in a cluster, with kind values on top: the umbrella
release is the chart of the repository itself, not a copy. Only the Gateway, the docs redirect, the namespace the
identity provider module owns and the metrics NodePort come from the local `chart/`, because no deliverable chart owns
them: the Gateway belongs to the platform that runs the gateway.

| Path | Content |
| --- | --- |
| `Tiltfile` | `setup(cfg, deps)` of the module contract ([sandbox README](../../README.md#module-contract)) |
| `e2e.env` | the e2e keys of this gateway and its known findings, each with its reason |
| `values-envoy-gateway.yaml` | values of the controller chart: images, no CRDs, one proxy fleet in the Gateway's namespace |
| `values-envoy-gateway-kind.yaml` | the kind changes of the controller release |
| `values-extensions.yaml` | values of the umbrella chart: secrets, the namespace whose routes choose their mode by label, the route lists of each authentication kind, the route timeouts |
| `values-extensions-kind.yaml` | the kind changes of the umbrella release |
| `values-gateway-addons.yaml` | with `MONITORING=on`: values of Envoy Gateway's add-ons chart that keep only its Grafana dashboards |
| `workloads/` | values the workloads stage adds to a release for this gateway ([Workloads](#workloads)) |
| `chart/` | local chart: the namespaces, the Gateway, the docs redirect, in `kind` the metrics NodePort, and with `MONITORING=on` the PodMonitors of the proxies and the controller |
| `BASELINE.md` | the measured result of every e2e test |

The files carry no install order: the `Tiltfile` sets it, in the order of the table below.

## Resources

| Tilt resource | What it does |
| --- | --- |
| `envoy-gateway-crds` | the CRDs of Envoy Gateway only (the Gateway API CRDs are the platform's): the chart `gateway-crds-helm` rendered and applied server-side, see [CRD install](#crd-install) |
| `envoy-gateway` | chart `gateway-helm` (`ENVOY_GATEWAY_CHART_VERSION`), release in the controller namespace, values `values-envoy-gateway.yaml`, `values-envoy-gateway-kind.yaml` |
| `envoy-gateway-namespaces` | release of `chart/` with `parts={namespaces}`: the namespaces the umbrella release's policies live in before the identity provider module has created them |
| `envoy-gateway-extensions` | release of the umbrella chart with `envoy-gateway-ext-authz`: GatewayClass, EnvoyProxy, the policies and the service, with the image built from `services/envoy-gateway-ext-authz` by Tilt; values `values-extensions.yaml`, `values-extensions-kind.yaml` |
| `envoy-gateway-config` | release of `chart/` with `parts={config}`: the Gateway named by `GATEWAY_REF`, the docs redirect and the metrics NodePort; with `MONITORING=on` also `monitoring`, the PodMonitors |
| `envoy-gateway-dashboards` | with `MONITORING=on`: chart `gateway-addons-helm` (`ENVOY_GATEWAY_ADDONS_CHART_VERSION`) with every add-on off, which leaves its ConfigMap of Grafana dashboards, next to the controller |
| `envoy-gateway-ready` | curl with retries until the docs host answers 301 through the host port: Gateway Programmed, listener, route, policy and proxies work |
| `gateway-dns`, `gateway-dns-check` | from `gateway_module()`: pods resolve the sandbox names to the proxy Service (TLS on 443), and a Job checks the docs host from a pod ([in-cluster names](../../platform/README.md#hostnames)) |
| `grafana-ready`, `monitoring-ready` | with `MONITORING=on`, after the rest: Grafana answers through the host port, and Prometheus and Grafana have the scrapes and dashboards ([Monitoring](../../README.md#monitoring)) |

`GATEWAY_REPLICAS` is capped at the two workers with a log line, as for every gateway: the required anti-affinity below
would leave a Pending pod.

### CRD install

The chart of the Envoy Gateway CRDs is larger than the 1 MiB Helm keeps per release (the release Secret fails with
`Too long`), so the module renders it with `helm template` and applies it with `kubectl apply --server-side`, which is
the way the project documents for this chart. It is the one install of this module that is not a Helm release; the
release of the controller itself and the umbrella release are.

## A published chart

With `EXTENSIONS_SOURCE=registry` the module installs the umbrella chart `EXTENSIONS_CHART_VERSION` from
`EXTENSIONS_CHART_REGISTRY` instead of this checkout, and Tilt builds no image: the published chart pins the service
image by digest. `EXTENSIONS_IMAGE_REPOSITORY` replaces the image repository the chart names and keeps the digest, which
is how the publication gate runs the staged image before it has its public name. The values files of this module apply
as in the default mode. `REGISTRY_PLAIN_HTTP=true` talks plain HTTP to a local registry, and `SANDBOX_REGISTRY_AUTH`
names a docker `config.json` with the logins for a private registry: helm reads it for the chart, and every node's
kubelet for the image (a cluster key: set it before `make sandbox/cluster`).

```sh
EXTENSIONS_SOURCE=registry EXTENSIONS_CHART_VERSION=0.1.0 GATEWAY=envoy-gateway make sandbox/e2e
```

## Placement and ingress

| Setting | Why |
| --- | --- |
| one proxy per worker (required node affinity to the workers, required anti-affinity on the hostname), rolling update `maxSurge: 0` / `maxUnavailable: 1` | The proxy Service is `externalTrafficPolicy: Local`, and Cilium's L2 announcement ignores that policy: the address is announced from any worker the L2 policy selects, also one without a proxy, which drops the traffic ([Cilium 1.20 L2 announcements, Limitations](https://github.com/cilium/cilium/blob/v1.20.4/Documentation/network/l2-announcements.rst)). A pod on every worker makes every possible lease holder serve. With every worker taken a surge pod cannot be scheduled. A cloud load balancer probes the nodes instead, so a deployment does not need either setting |
| the proxy Deployment and Service named by the `EnvoyProxy` (`envoyProxy.deploymentName`, `envoyProxy.service.name`) | The suite and the sandbox's in-cluster DNS rule refer to fixed names; the controller would otherwise derive them from the Gateway |
| the address from `LB_IP` as the annotation `lbipam.cilium.io/ips` on the proxy Service | the one address the forwarder and Cilium agree on |
| the controller: one replica, required node affinity to worker 1 | the node-level tests never disrupt worker 1; a drain that evicts the controller together with a backend pod would measure the controller's restart |
| `envoy-gateway-ext-authz`: two replicas | the replacement for the plugins has to survive one pod; T-47 restarts it under load |

## Workloads

The application charts render their routes with the annotations of another gateway for prefix stripping and checks,
which Envoy Gateway does not read. A gateway module may add values to a release of the workloads stage with
`workloads/values-<release>.yaml`; this module uses it for four releases:

| Release | What the file changes | Why |
| --- | --- | --- |
| `sandbox-echo`, `sandbox-stream` | the default route and the block route become `extraRoutes` with the same names; the default route strips its prefix with a `URLRewrite` filter | Envoy Gateway applies no annotation; without the filter the backend receives `/sandbox-echo/echo/...` and answers 404 |
| `sandbox-echo`, `sandbox-stream` | the scoped route becomes an `extraRoute` with the same name and allow list, and it and the extra routes without authentication remove `x-user-id` and `x-company-id` with a `RequestHeaderModifier` filter | the gateway keeps both headers for the API-key mode, and a route without `extAuth` has no service to replace them (T-05); the chart's scoped route has fixed filters |
| `sandbox-web` | the default route becomes an `extraRoute` that removes the `Upgrade` header, `x-user-id` and `x-company-id` with a filter | the chart's route relies on an annotation to strip the `Upgrade` header (see T-22 under [Known findings](#e2e-tests)), and the filter above applies too |
| all four, `sandbox-echo-v2` included | every extra route outside the JWT mode carries the mode label (`api-key`, `none` or `blocked`) | the application chooses the mode, as the umbrella chart's [mode label](../../../../charts/envoy-gateway-extensions/README.md#choosing-the-auth-mode-of-a-route) describes; a route without it keeps the Gateway's JWT mode |

The charts' own routes (versioned, probe and root) take no label, so `values-extensions.yaml` lists them by name, with
the routes of the other namespaces; the files keep the chart's names for that. The suite runs unchanged against both
kinds, which shows each mode through the label (T-13 for the API-key header route, the no-auth and blocked tests for the
others). The stage sets the sandbox Gateway as the first parent reference of every extra route a file lists.

The backends admit this module's proxies by two labels the controller sets on them in `system`,
`app.kubernetes.io/managed-by=envoy-gateway` and `app.kubernetes.io/component=proxy`; the controller fixes
`app.kubernetes.io/name` of its pods, so a set built on that label cannot select them
([backend labels](../../README.md#backend-labels)).

## Delta table (base configuration to kind)

| Base source | Base setting | Changed for kind and why |
| --- | --- | --- |
| `values-envoy-gateway.yaml` (chart `gateway-helm`) | public images, each pinned to its upstream multi-arch index digest; no pull secret; `crds.enabled: false`; one proxy fleet per Gateway in the Gateway's namespace | `values-envoy-gateway-kind.yaml`: one controller on worker 1 (see [Placement and ingress](#placement-and-ingress)); everything else unchanged |
| `values-extensions.yaml` (umbrella chart) | the mode label read in `apps`, route lists per authentication kind for the routes without it, timeouts of the routes that need other ones, the secrets the service reads | `values-extensions-kind.yaml`: placement and update strategy of the proxies, small resource requests |
| Secret `ws-ticket-record-secret` | read by the service | From `dummySecrets` of `dev/sandbox/platform/base/values.yaml`: namespace `system`, key `secret`, dummy value, the platform stage's Secret shared by every gateway module, so a ticket record stays valid on any gateway |
| Secret `redis-replication-auth` | read by the service | From `dummySecrets`, the platform stage's Secret shared by every gateway module |
| listener Secrets `*-gateway-tls` | referenced by the Gateway listeners | `listeners` of `dev/sandbox/platform/base/values.yaml`: one Certificate per listener from the sandbox CA |
| `gateway`, `docsRedirect` of `chart/values.yaml` | the Gateway of `GATEWAY_REF` with the sandbox listeners, the docs redirect in `ops` | none; the redirect doubles as the readiness check |
| Gateway API CRDs | standard channel, `GATEWAY_API_VERSION` | applied by the platform stage; this module installs only the CRDs of Envoy Gateway |

## Known behaviour on kind

- Cilium network policy: the proxies are not behind a default-deny policy, and the backends' policy admits them by the
  labels the controller sets ([Workloads](#workloads)).
- The proxy answers 503 for a few seconds after the Gateway is Programmed; `envoy-gateway-ready` and the suite's
  readiness wait retry.
- A change of a policy that targets the Gateway (for example the early header removal) reloads the listener and drains
  the open connections of the old one: a long-running test that overlaps a change fails with a closed connection.
- Metrics: the proxies serve Prometheus metrics on the admin port at `/stats/prometheus`, and the module exposes them on
  the metrics NodePort; they carry the per-route status-code, latency and byte series. The
  refusals are counted by the envoy-gateway-ext-authz service itself (`ext_authz_denials_total` on its metrics port),
  which the suite (T-25) reads from the service's pods through the API server's pod proxy (the keys
  `GATEWAY_SECURITY_METRIC_*` of `e2e.env`). The network policy of the service admits only the monitoring side on that
  port, so the module adds a Cilium policy that admits the nodes, where the pod proxy's connections come from
  (`chart/templates/kind.yaml`).

## Differences from production and coverage gaps

What the sandbox has in common with a deployment of the charts and what it does not:

### Aligned with production

| Area | Same as production |
| --- | --- |
| Images and charts | the controller, CRD, umbrella and service charts as released; only values change |
| Gateway API objects | GatewayClass with `EnvoyProxy` parameters, HTTPS listeners that terminate TLS, one Secret each |
| Policies | the SecurityPolicies (JWT mode on the Gateway, API-key, no-auth and blocked per mode label and per route list), the ClientTrafficPolicy and the BackendTrafficPolicies of the chart |
| Service | `LoadBalancer` with `externalTrafficPolicy: Local` |

### Intentional differences

| Area | Sandbox | Why |
| --- | --- | --- |
| Load balancer | Cilium L2 announcement on a pinned address, plus a forwarder container on macOS | no cloud load balancer on kind |
| Proxy placement | one per worker, `maxSurge: 0` | [Placement and ingress](#placement-and-ingress) |
| Controller | one replica on worker 1 | keeps the node-level tests away from it |
| Names | `*.nip.io` hosts | no public DNS |
| Secrets | dummy Secrets | no secret operator on kind |
| Redis | one node, a primary with a replica, or a cluster of three primaries (`TICKET_REDIS`, [Ticket store](../../README.md#ticket-store)), all on worker 1 | no replication operator, no automatic failover |
| Identity provider | the mock, or one Zitadel with machine users | federation, e-mail and MFA are not modelled |
| Backends | mock services and about six routes | no real services |
| CRD install | rendered and applied server-side | [CRD install](#crd-install) |

### Not covered

| Gap | Why | What it hides |
| --- | --- | --- |
| Traffic spread over the replicas, rolling restart, pod kill with the other replica's streams, node drain | skipped on the L2 ingress, as for every gateway: the lease holder's pod is the only one that serves | zero-downtime rollout and drain of the proxies on this ingress; a restart of the envoy-gateway-ext-authz service does not move the lease and is covered (T-47) |
| Real client address and the proxy trust chain | the forwarder hides the peer | severity of a spoofed `X-Forwarded-For` |
| Cloud load balancer behaviour | none on kind | health probes, idle timeout against WebSockets |
| Controller upgrades and CRD replacement | the sandbox always installs fresh | in-place upgrade |
| Redis failover | no Sentinel or operator promotes a replica | ticket flows during a master change; the loss of a cluster primary is covered by the service's store test only (`make test/redis-cluster`) |
| Real services and the real API key validator | mocks | route count, backend keep-alive, request sizes |

## E2E tests

`e2e.env` names `GATEWAY_WORKLOAD` and `GATEWAY_POD_SELECTOR` for the node-level tests, `GATEWAY_AUTHZ_SERVICE` and
`GATEWAY_AUTHZ_WORKLOAD` for the tests of the envoy-gateway-ext-authz service (T-46 probes its network policy, T-47
restarts it under load; the Tiltfile fails when any of these disagree with the names it installs) and the known
findings. Each finding in `E2E_KNOWN_FINDINGS` has its reason next to
it in `e2e.env` and here; the suite keeps asserting the secure behaviour, so another gateway still has to pass these
tests. The measured result per test is in `BASELINE.md`.

| Test | Known finding of the sandbox Envoy Gateway configuration | Reason |
| --- | --- | --- |
| T-43 | a form of the blocked path that a valid token gets served by the JWT route: `/sandbox-echo/metrics;x=1` and `/sandbox-echo/metrics%23fragment` (the backend receives `/metrics;x=1` and `/metrics#fragment` after the prefix is stripped) | the block route is a path prefix that matches whole segments, so a form that continues the last segment does not match and falls through to the default JWT route, which a valid token opens; without a token every form is refused. A backend that reads `;x=1` as a path parameter would serve the blocked path |
| T-22 | a websocket `Upgrade` reaches the web app over HTTP/1.1 | Envoy decides the upgrade before the route's filters run, so the filter that removes the `Upgrade` header leaves the request unanswered, and a route that refuses upgrades (`httpUpgrade` with another protocol) answers 403, which the test does not accept either |

## Experiments

Two policies were applied by hand to the running sandbox and removed again; the module installs neither.

A Lua EnvoyExtensionPolicy that calls the API key validator from the proxy (Envoy Gateway v1.10.1) is rejected while the
controller has `extensionApis.enableLua` off, and it can only call a cluster the proxy already has, whose name
`httproute/<namespace>/<route name>/rule/<index of the rule>` is derived from a route and changes with it. With the
cluster in place the call returned the API key validator's 401 for an unknown key, and with the route deleted the script
failed and the request went through without the call, so a failing script fails open.

A BackendTrafficPolicy with a local limit of 10 requests a minute on the `/auth/` prefix of the identity provider's route
let the first 10 of 40 requests through and answered 429 for the other 30, while `/oauth/v2/keys` on the same route
stayed at 200. The limit is counted by each proxy replica on its own and is an option, not a requirement.

## CRD compatibility

What the controller reports on the sandbox's install (the Gateway API CRDs of the platform stage and the CRDs of Envoy
Gateway from this module): the Gateway is `Accepted` and `Programmed`, the routes `Accepted` and `ResolvedRefs`, the
policies `Accepted`. The controller logs two lines about optional kinds and carries on: `ServiceImport CRD not found,
skipping ServiceImport watch` and `Backend API disabled, skipping Backend watch`.

Missing optional kinds: with the CRDs of the TCP, UDP and TLS routes and of the backend TLS policy deleted (none had an
instance) and the controller restarted, it logged one `<Kind> CRD not found, skipping <Kind> watch` line per kind and
carried on. The Gateway stayed `Accepted` and `Programmed`, every route `Accepted` and `ResolvedRefs`, every policy
`Accepted`, and requests through the gateway still answered. Applying the pinned Gateway API manifest again restored the
CRDs, and after another restart the log lines were gone. Deleting a CRD also deletes its instances, so this is a check
for a sandbox only. A missing required kind (Gateway or HTTPRoute) and a CRD at another version were not measured.
