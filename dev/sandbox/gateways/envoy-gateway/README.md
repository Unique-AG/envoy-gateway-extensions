# Gateway module: Envoy Gateway

A sandbox Envoy Gateway configuration that replaces Kong with the controller of `ENVOY_GATEWAY_CHART_VERSION`, the
external authorization service of
[`services/envoy-gateway-ext-authz`](../../../../services/envoy-gateway-ext-authz/README.md) and the umbrella chart
[`charts/envoy-gateway-extensions`](../../../../charts/envoy-gateway-extensions/README.md), which turns the Kong plugin
behaviour into Envoy Gateway policies. The suite runs against it unchanged: `GATEWAY=envoy-gateway make sandbox/e2e`.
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
| `values-extensions.yaml` | values of the umbrella chart: secrets, the route lists of each authentication kind, the route timeouts |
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
| `envoy-gateway-ext-authz`: two replicas | the replacement for the plugins has to survive one pod |

## Workloads

The application charts render their routes for Kong: the path prefix is stripped by `konghq.com/strip-path`, and the
plugins are Kong annotations. A gateway module may therefore add values to a release of the workloads stage with
`workloads/values-<release>.yaml`; this module uses it for three releases:

| Release | What the file changes | Why |
| --- | --- | --- |
| `sandbox-echo`, `sandbox-stream` | the default route and the block route become `extraRoutes` with the same names; the default route strips its prefix with a `URLRewrite` filter | Envoy Gateway applies no annotation; without the filter the backend receives `/sandbox-echo/echo/...` and answers 404 |
| `sandbox-echo`, `sandbox-stream` | the scoped route becomes an `extraRoute` with the same name and allow list, and it and the extra routes without authentication remove `x-user-id` and `x-company-id` with a `RequestHeaderModifier` filter | the gateway keeps both headers for the API-key mode, and a route without `extAuth` has no service to replace them (T-05); the chart's scoped route has fixed filters |
| `sandbox-web` | the default route becomes an `extraRoute` that removes the `Upgrade` header, `x-user-id` and `x-company-id` with a filter | the counterpart of the Kong plugin `unique-strip-upgrade` (see T-22 under [Known findings](#e2e-tests)), and of the filter above |

The policies refer to the routes by the names the chart gives them, so the files keep those names. The stage sets the
sandbox Gateway as the first parent reference of every extra route a file lists.

The network policy of the backend admits pods named `app.kubernetes.io/name=gateway` in `system`, the contract of the
Kong module. Envoy Gateway sets `app.kubernetes.io/name=envoy` on its proxy pods and the label cannot be overridden, so
[`values-echo.yaml`](../../workloads/values-echo.yaml) of the workloads admits the labels the controller sets (`managed-by`, `component`) as a second source; the
Kong module and its pods are untouched, and T-26 still refuses a pod without either label set.

## Delta table (base configuration to kind)

| Base source | Base setting | Changed for kind and why |
| --- | --- | --- |
| `values-envoy-gateway.yaml` (chart `gateway-helm`) | public images, each pinned to its upstream multi-arch index digest; no pull secret; `crds.enabled: false`; one proxy fleet per Gateway in the Gateway's namespace | `values-envoy-gateway-kind.yaml`: one controller on worker 1 (see [Placement and ingress](#placement-and-ingress)); everything else unchanged |
| `values-extensions.yaml` (umbrella chart) | route lists per authentication kind, timeouts of the routes that need other ones, the secrets the service reads | `values-extensions-kind.yaml`: placement and update strategy of the proxies, small resource requests |
| Secret `ws-ticket-record-secret` | read by the service | From `dummySecrets` of `dev/sandbox/platform/base/values.yaml`: namespace `system`, key `secret`, dummy value, the same Secret the Kong module reads, so the ticket records both gateways write stay valid |
| Secret `redis-replication-auth` | read by the service | From `dummySecrets`, as for Kong |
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
  the metrics NodePort like the Kong module does; they carry the per-route status-code, latency and byte series. The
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
| Policies | the SecurityPolicies (JWT mode on the Gateway, API-key mode and no-auth per route list, blocked routes), the ClientTrafficPolicy and the BackendTrafficPolicies of the chart |
| Service | `LoadBalancer` with `externalTrafficPolicy: Local` |

### Intentional differences

| Area | Sandbox | Why |
| --- | --- | --- |
| Load balancer | Cilium L2 announcement on a pinned address, plus a forwarder container on macOS | no cloud load balancer on kind |
| Proxy placement | one per worker, `maxSurge: 0` | [Placement and ingress](#placement-and-ingress) |
| Controller | one replica on worker 1 | keeps the node-level tests away from it |
| Names | `*.nip.io` hosts | no public DNS |
| Secrets | dummy Secrets | no secret operator on kind |
| Redis | one pod | no replication operator |
| Identity provider | the mock, or one Zitadel with machine users | federation, e-mail and MFA are not modelled |
| Backends | mock services and about six routes | no real services |
| CRD install | rendered and applied server-side | [CRD install](#crd-install) |

### Not covered

| Gap | Why | What it hides |
| --- | --- | --- |
| Traffic spread over the replicas, rolling restart, pod kill with the other replica's streams, node drain | skipped on the L2 ingress, as for every gateway: the lease holder's pod is the only one that serves | zero-downtime rollout and drain on this ingress |
| Real client address and the proxy trust chain | the forwarder hides the peer | severity of a spoofed `X-Forwarded-For` |
| Cloud load balancer behaviour | none on kind | health probes, idle timeout against WebSockets |
| Controller upgrades and CRD replacement | the sandbox always installs fresh | in-place upgrade |
| Redis failover | one Redis | ticket flows during a master change |
| Real services and the real app repository | mocks | route count, backend keep-alive, request sizes |

## E2E tests

`e2e.env` names `GATEWAY_WORKLOAD` and `GATEWAY_POD_SELECTOR` for the node-level tests (the Tiltfile fails when they
disagree with the names it installs) and the known findings. Each finding in `E2E_KNOWN_FINDINGS` has its reason next to
it in `e2e.env` and here; the suite keeps asserting the secure behaviour, so another gateway still has to pass these
tests. The measured result per test is in `BASELINE.md`.

| Test | Known finding of the sandbox Envoy Gateway configuration | Reason |
| --- | --- | --- |
| T-43 | a form of the blocked path that a valid token gets served by the JWT route: `/sandbox-echo/metrics;x=1` and `/sandbox-echo/metrics%23fragment` (the backend receives `/metrics;x=1` and `/metrics#fragment` after the prefix is stripped) | the block route is a path prefix that matches whole segments, so a form that continues the last segment does not match and falls through to the default JWT route, which a valid token opens; without a token every form is refused. A backend that reads `;x=1` as a path parameter would serve the blocked path |
| T-22 | a websocket `Upgrade` reaches the web app over HTTP/1.1 | Envoy decides the upgrade before the route's filters run, so the filter that removes the `Upgrade` header leaves the request unanswered (as on Kong), and a route that refuses upgrades (`httpUpgrade` with another protocol) answers 403, which the test does not accept either |

## Experiments

[`experiments/`](experiments/) holds two manifests that the module never installs. Both were applied by hand to the
running sandbox and removed again.

### Lua call to the app repository

`lua-app-repository.yaml` is an EnvoyExtensionPolicy whose Lua script calls the app repository from the proxy, as a
replacement for a gateway plugin that does. What was measured with Envoy Gateway v1.10.1:

- Lua is off in the controller: the policy is rejected with `Lua: Skipping Lua EnvoyExtensionPolicy as feature is
  disabled in the Gateway`, and the controller then answers the targeted route with a 500 direct response. The
  controller setting `extensionApis.enableLua: true` (`config.envoyGateway.extensionApis.enableLua` of the controller
  chart) turns it on; the sandbox does not.
- The script can only call a cluster that the proxy already has. A route whose backend is the app repository's Service
  makes the controller create one; the manifest has that route for no other purpose. The cluster is named
  `httproute/<namespace>/<route name>/rule/<index of the rule>`, as `envoy_cluster_name` of the proxy's metrics shows.
  The name is derived and not declared: renaming the route or reordering its rules changes it, and nothing in the
  policy refers to the route, so the script and the route have to be changed together.
- With the cluster in place the backend received `x-lua-app-repository-status: 401` (the app repository's answer for an
  unknown key).
- When the route was deleted the policy stayed Accepted, the script failed on the missing cluster, and the request went
  through to the backend without the header: a failing script fails open, so a check that must hold needs the script to
  deny on its own error.

### Local rate limit on the identity provider's `/auth/` paths

`local-rate-limit-idp.yaml` is a BackendTrafficPolicy with a local limit of 10 requests a minute on the `/auth/` prefix
of the identity provider's route, counted by each proxy replica on its own, so the limit a client meets is up to the
number of replicas times that. It is an option and not a parity requirement. Measured with one proxy replica: the policy
was Accepted, and of 40 requests in a row to `/auth/x` the first 10 reached the identity provider (404, the path does not
exist) and the other 30 got 429. `/oauth/v2/keys` on the same route stayed at 200 throughout, so the limit applies to
the prefix and not to the host.

## CRD compatibility

What the controller reports on the sandbox's install (the Gateway API CRDs of the platform stage and the CRDs of Envoy
Gateway from this module): the Gateway is `Accepted` and `Programmed`, the routes `Accepted` and `ResolvedRefs`, the
policies `Accepted`. The controller logs two lines about optional kinds and carries on: `ServiceImport CRD not found,
skipping ServiceImport watch` and `Backend API disabled, skipping Backend watch`. Kong does not read any Envoy Gateway
CRD; the Kong module is unaffected by this module's CRDs.

Missing optional kinds: with the CRDs of the TCP, UDP and TLS routes and of the backend TLS policy deleted (none had an
instance) and the controller restarted, it logged one `<Kind> CRD not found, skipping <Kind> watch` line per kind and
carried on. The Gateway stayed `Accepted` and `Programmed`, every route `Accepted` and `ResolvedRefs`, every policy
`Accepted`, and requests through the gateway still answered. Applying the pinned Gateway API manifest again restored the
CRDs, and after another restart the log lines were gone. Deleting a CRD also deletes its instances, so this is a check
for a sandbox only. A missing required kind (Gateway or HTTPRoute) and a CRD at another version were not measured.
