# Gateway module: Kong

A sandbox Kong configuration modelled on a typical production setup (the versions are `KONG_CHART_VERSION` and
`KONG_PLUGINS_CHART_VERSION` in `settings.env`, and the images in `values-kong.yaml`): two controller replicas, an autoscaled gateway behind a `LoadBalancer`
Service with `externalTrafficPolicy: Local`, Cilium network policies, the JWT and app-repository plugins of `kong-plugins`,
CORS, WebSocket tickets in Redis and the HTTPS listeners of a production-style Gateway. Everything runs from public images and charts; no registry login
is needed.

The upstream charts get values files: the base values first, then the kind changes. Kong's own objects come from the local chart `chart/`, whose templates hold no host or endpoint: every host is
a name under the `domain` value, which the function library sets from `SANDBOX_DOMAIN`, and the rest of the
configuration is in `chart/values.yaml`, where the block `kind` holds the sandbox-only additions. So everything but the
`kind` files and block reads like a deployable setup, and those list every deviation.

| Path | Content |
| --- | --- |
| `Tiltfile` | `setup(cfg, deps)` of the module contract ([sandbox README](../../README.md#module-contract)) |
| `e2e.env` | the e2e keys of this gateway and its known findings, each with its reason |
| `static.env` | the render of this module that the schema check skips, with the reason |
| `values-plugins.yaml` | values of the `kong-plugins` chart, which ships the plugin code |
| `values-kong.yaml` | values of the Kong release: images, replicas, Service, environment, plugins |
| `values-kong-kind.yaml` | the kind changes of the Kong release |
| `chart/` | local chart (`ci/values-lint.yaml` holds what its lint needs): environment ConfigMaps, GatewayClass, the Gateway named by `GATEWAY_REF`, the docs redirect, the plugin configuration, network policies and, in `kind`, the metrics NodePort and two additive policies |
| `workloads/` | values the workloads stage adds to a release for this gateway: the plugin annotations of the extra routes and the web route, the read timeout of the stream Service ([values of a gateway module](../../workloads/README.md#values-of-a-gateway-module)) |
| `BASELINE.md` | the measured result of every e2e test |

The files carry no install order: the `Tiltfile` sets it, in the order of the table below. The chart is installed
twice: its `environment` part before the Kong release and its `config` part after it.

## Resources

| Tilt resource | What it does |
| --- | --- |
| `kong-plugins` | OCI chart `kong-plugins` (`KONG_PLUGINS_CHART_VERSION`), release in `system`, values `values-plugins.yaml` |
| `kong-env` | release of `chart/` with `parts={environment}`: the two environment ConfigMaps; they must exist before the Kong pods start, or `helm --wait` never finishes |
| `kong` | chart `kong/ingress` (`KONG_CHART_VERSION`), release `KONG_RELEASE` of the Tiltfile in `system`: `values-kong.yaml`, `values-kong-kind.yaml`, `gateway.replicaCount` |
| `kong-config` | release of `chart/` with `parts={config}`: GatewayClass, network policies, the Gateway, the docs redirect, plugins and the `kind` additions |
| `forwarder` | started through `cfg.host_path`, which probes the ready URL (not with `FORWARDER=off`) |
| `kong-ready` | curl with retries until the docs host (`SANDBOX_HOST_DOCS`) answers 301 through the host port (no DNS: `--connect-to`, `--insecure` because it only checks readiness) |
| `gateway-dns`, `gateway-dns-check` | from `gateway_module()`: pods resolve the sandbox names to the proxy Service `kong-gateway-proxy` (TLS on 443), and a Job checks the docs host from a pod ([in-cluster names](../../platform/README.md#hostnames)) |

`GATEWAY_REPLICAS` is capped at the two workers with a log line: required anti-affinity would leave a Pending pod and
`helm --wait` would time out.
With one replica the gateway PodDisruptionBudget of the base values is switched off (`gateway.podDisruptionBudget.enabled=false`):
the chart refuses a budget on a single replica.

## Pod placement

The base values set no placement or update strategy for the gateway pods, and the kind values keep two settings that
differ from that, because the sandbox's ingress needs them:

| Setting | Why it stays |
| --- | --- |
| required pod anti-affinity on `kubernetes.io/hostname`, with required node affinity to the workers | The gateway Service is `externalTrafficPolicy: Local`, and Cilium's L2 announcement is not aware of that policy: the address is announced from any worker the L2 policy selects, also one without a gateway pod, which drops the traffic ([Cilium 1.20 L2 announcements, Limitations](https://github.com/cilium/cilium/blob/v1.20.4/Documentation/network/l2-announcements.rst)). A pod on every worker makes every possible lease holder serve. A cloud load balancer probes the nodes instead, so a deployment does not need this |
| rolling update `maxSurge: 0` / `maxUnavailable: 1` | With a pod on every worker a surge pod cannot be scheduled, and the Kubernetes default of `maxUnavailable: 0` for two replicas ([Deployments, Max Unavailable](https://kubernetes.io/docs/concepts/workloads/controllers/deployment/#max-unavailable)) would then stall the rollout |

Both go away together once the ingress no longer depends on a pod on the lease holder's node. The node-level test that
spreads traffic over the replicas and the rolling-restart and node-drain tests are skipped on this ingress anyway
(see [Differences from production and coverage gaps](#differences-from-production-and-coverage-gaps)).

Controller pods: required node affinity to worker 1 (`sandbox.unique.test/ingress=true`), which the node-level tests
never disrupt. A drain that evicts the leader together with a backend pod leaves Kong on the gone pod's address until a
new leader syncs (see BASELINE.md, Notes), and T-38 would measure that hand-over instead of the drain.

## Delta table (base configuration to kind)

| Base source | Base setting | Changed for kind and why |
| --- | --- | --- |
| `values-plugins.yaml` (chart `kong-plugins`, `KONG_PLUGINS_CHART_VERSION` in `settings.env`) | `prometheus.enabled: false` | The chart's PrometheusRule needs the Prometheus Operator CRDs, which kind does not have. Plugin Lua code comes from the chart's ConfigMaps (no custom Kong image). |
| chart `kong/ingress` from `charts.konghq.com` (`KONG_CHART_VERSION` in `settings.env`) | release `kong` in `system` | none; the Kong CRDs come with the chart. |
| `values-kong.yaml` | public images `docker.io/kong/kong` and `docker.io/kong/kubernetes-ingress-controller`, each pinned to its upstream multi-arch index digest; no pull secret; `serviceMonitor`, gateway autoscaling, `LoadBalancer` Service with `externalTrafficPolicy: Local` | `values-kong-kind.yaml`: `proxy.type: LoadBalancer` and `externalTrafficPolicy: Local` as in the base values, the address pinned by `--set-string` of the annotation `lbipam.cilium.io/ips` from `LB_IP`; `serviceMonitor.enabled: false`; `gateway.autoscaling.enabled: false` with `gateway.replicaCount` from `GATEWAY_REPLICAS` (no metrics-server on kind); required node affinity to workers, required anti-affinity on hostname, `maxSurge: 0` / `maxUnavailable: 1` (see [Pod placement](#pod-placement)); controller pods pinned to worker 1 by a required node affinity. Everything else unchanged (controller spread constraints, PDBs, grace period, priority class). |
| `environment`, `gatewayClass` of `chart/values.yaml` | environment ConfigMaps in the release namespace, GatewayClass `kong` | none |
| Secret `ws-ticket-record-secret` | read by the gateway pods (`customEnv`) | From `dummySecrets` of `dev/sandbox/platform/base/values.yaml`: namespace `system`, key `secret`, dummy value. A deployment would create it with a password generator such as External Secrets, which kind does not run. |
| Secret `redis-replication-auth` | read by the gateway pods (`customEnv`) | From `dummySecrets` of `dev/sandbox/platform/base/values.yaml`: keys `username` and `password`, in `system` and in `cache`; the sandbox Redis reads its password from the same Secret. |
| listener Secrets `*-gateway-tls` | referenced by the Gateway listeners | `listeners` of `dev/sandbox/platform/base/values.yaml`: one Certificate per listener from the sandbox CA, see `dev/sandbox/platform/README.md`. |
| `networkPolicy` of `chart/values.yaml` | Cilium policies `kong-gateway` and `kong-controller` | none; the two additive policies of `kind.policies` cover what kind needs (see below). |
| `clusterPlugins` of `chart/values.yaml` | header clean-up, app-repository auth, route blocking, route metrics, `unique-strip-upgrade`, CORS origins, `unique-jwt-auth` with issuer, JWKS, project ID, WebSocket tickets and Redis | none; the hosts and the JWKS, app-repository and Redis endpoints come from the `sandbox` object (`make sandbox/values`), the project ID is the `projectID` of the identity provider role of the mock services, a neutral sandbox value. |
| `gateway` of `chart/values.yaml` | the Gateway of `GATEWAY_REF` and its HTTPS listeners, the one list of listeners of the sandbox (`gateway.listeners`, a listener host is a role `hostFrom` of `SANDBOX_HOST_*`) | No `cert-manager.io/cluster-issuer` annotation: ACME cannot reach kind, so the sandbox creates explicit Certificates with the same Secret names from its CA issuer. |
| `docsRedirect` of `chart/values.yaml` | `docs-redirect` in namespace `ops`, 301 to an external documentation site | none; it doubles as the `kong-ready` check. `dev/sandbox/platform/base/` creates `ops`. |
| Gateway API CRDs | standard channel, `GATEWAY_API_VERSION` in `settings.env` | The CRD stage applies the upstream standard-install release file of that version by URL. |

## Known behaviour on kind

- Backend labels: the proxy pods carry `app.kubernetes.io/name=gateway` in `system`, the label set by which the backends
  admit this module ([backend labels](../../README.md#backend-labels)).
- Network policy and NodePort: the base `kong-gateway` network policy admits `world` and `cluster` on the proxy ports
  8443 and 8543 only and the status port (`statusPort` of the chart) only from an in-cluster Prometheus pod. A request through the metrics NodePort
  (`SANDBOX_METRICS_NODE_PORT`, host port `SANDBOX_METRICS_HOST_PORT`) arrives from `world` and was dropped (`Policy denied`). The suite (T-25)
  reads the metrics from the host, so the metrics policy of `kind.policies` is an additive sandbox-only policy that admits
  `world`, `host` and `remote-node` on the status port and nothing else; the base policy stays untouched. The alternative, an
  in-cluster read of the metrics, would need a pod in the suite and would not use the same path as the other tests.
- Admission webhook: a managed control plane reaches the controller's webhook (port 8080) through the konnectivity agent,
  which the base `kong-controller` policy admits. On kind the API server calls the pod directly; the base policy drops the call
  (`Policy denied`, identity `kube-apiserver`) and every create or update of a Service, Gateway, HTTPRoute or Kong plugin
  waits for the 10 s webhook timeout (failure policy `Ignore`), which made a repeated `helm upgrade` of Kong take 50 s.
  The webhook policy of `kind.policies` is an additive sandbox-only policy that admits the API server on port 8080 and nothing else.
- Kong answers 503 for a few seconds after the Gateway is Programmed; `kong-ready` and the suite's readiness wait retry.
- The CORS origins and `ticket_allowed_origins` are port-less, as a deployment on port 443 has them. The suite sends
  that origin (T-08, T-20), so the checks do not depend on the host port. A browser on a forwarder fallback port sends
  an origin with that port; an identity provider module with `browserSignIn: true` adds it (`sandbox.browserOrigins`).
- A variant behind an external load balancer (`KONG_REAL_IP_*`, `KONG_TRUSTED_IPS`, ClusterIP Service) is
  not part of this module; a separate gateway module would carry it.

## Differences from production and coverage gaps

The module is modelled on a typical production setup, not a copy of one. What matches, what differs on purpose and what
the suite therefore cannot show:

### Aligned with production

| Area | Same as production |
| --- | --- |
| Images and charts | the Kong version, the `ingress` chart version, the plugin chart version, Gateway API standard CRDs, cert-manager version |
| Gateway and controller | controller replicas and PodDisruptionBudget, gateway PodDisruptionBudget, grace periods, priority class, resource requests and limits, DB-less mode, controller flags and feature gates |
| Service | `LoadBalancer` with `externalTrafficPolicy: Local`, TLS-only proxy listeners, nginx environment (timeouts, buffers, body size) |
| Gateway API objects | GatewayClass, HTTPS listeners that terminate TLS, one Secret each |
| Plugins | the same plugin code from the plugin chart (ConfigMaps, no custom image), the global and per-route plugin set and the JWT, ticket and CORS configuration shape |
| Network policy | the rules of the Kong policies (the sandbox keeps its own copy of the chart that ships them, so they can drift) |

### Intentional differences

| Area | Sandbox | Why |
| --- | --- | --- |
| Load balancer | Cilium L2 announcement on a pinned address, plus a forwarder container on macOS | no cloud load balancer on kind |
| Client address | the backend sees the forwarder, not the client | the forwarder terminates the host's connection |
| Gateway scaling | two replicas, no autoscaler | kind has no metrics server |
| Gateway placement | one pod per worker, `maxSurge: 0` | [Pod placement](#pod-placement) |
| Controller placement | pinned to worker 1 | keeps the node-level tests away from the leader |
| Images | public images, no pull secret | public images, no pull secret needed |
| Certificates | one Certificate per listener from a local CA | ACME cannot reach kind; no Gateway shim |
| Names | `*.nip.io` hosts, the Gateway named by `GATEWAY_REF` | no public DNS |
| Config reload | checksum annotation on the pod template | no Reloader on kind |
| Secrets | dummy Secrets | no secret operator on kind |
| Redis | one node, a primary with a replica, or a cluster of three primaries (`TICKET_REDIS`, [Ticket store](../../README.md#ticket-store)), all on worker 1 | no replication operator, no automatic failover |
| Identity provider | the mock, or one Zitadel with machine users | federation, e-mail and MFA are not modelled |
| Backends | mock services and about six routes | no real services |
| Metrics | read through a NodePort, no ServiceMonitor, alerts or dashboards | no Prometheus Operator |
| Network policy | no default-deny policy; two additive policies for the API server and the metrics read | see below |

### Not covered

| Gap | Why | What it hides |
| --- | --- | --- |
| Traffic spread over the replicas, rolling restart, pod kill with the other replica's streams, node drain (T-35 traffic, T-36, T-37 other replica, T-38) | skipped on the L2 ingress: the lease holder's pod is the only one that serves, and a lease move drops requests ([BASELINE.md](BASELINE.md)) | zero-downtime rollout and drain on this ingress |
| Real client address and the proxy trust chain | the forwarder hides the peer (T-24) | severity of a spoofed `X-Forwarded-For` |
| Cloud load balancer behaviour | none on kind | health probes, idle timeout against WebSockets, source address preservation |
| Default-deny policy in the namespaces | not installed | a missing allow rule from Kong to a backend, the identity provider, Redis or the app repository |
| Autoscaling, resource pressure, load and soak | no metrics server, tests run minutes | throttling at the CPU limit, out-of-memory kills, slow leaks |
| Upgrades | the sandbox always installs fresh | in-place upgrade, CRD replacement, webhook certificate rotation |
| Certificate issuance and renewal | local CA | ACME failures, renewal, wildcard and exact listener precedence |
| TLS versions and ciphers | no test | clients on older TLS, compliance |
| Redis failover and `redis_timeout` | no Sentinel or operator promotes a replica | ticket flows during a master change |
| Reload and secret rotation | no Reloader, no secret operator | configuration changes without a restart |
| Real services | mocks | route count and sync time, backend keep-alive, streaming headers, request sizes, API keys against the real app repository |
| Observability pipeline | not installed | alert and dashboard correctness |
| Controller hand-over and Cilium identity propagation for a new gateway pod | controllers pinned, no churn with real policies | 5xx during rollouts and drains: a 21 s controller hand-over measured here, dropped controller connections have been observed on real clusters |
| Zones | kind has none | the controller's zone spread is a no-op |
| Listener set | a handful of exact-host listeners and one wildcard, with no route behind most of them; a real gateway can serve the same names under more than one hostname (an alias listener per name) and the sandbox models none of them | precedence between wildcard, apex and exact listeners and the certificate each presents, and the routes and certificates of the alias names |
| Cluster admission policies | not installed | a policy that blocks a Kong or plugin change |
| Identity provider features | mock or one Zitadel | federation, MFA, e-mail, real claim shapes, key rotation timing |

## E2E tests

`e2e.env` names `GATEWAY_WORKLOAD` and `GATEWAY_POD_SELECTOR` for the node-level tests (the Tiltfile fails when they
disagree with its `KONG_RELEASE`),
`GATEWAY_METRICS_PATH` and the known findings. Each finding in `E2E_KNOWN_FINDINGS` has its reason next to it in
`e2e.env` and here; the suite keeps asserting the secure behaviour, so another gateway still has to pass these tests.
The measured result per test is in `BASELINE.md`.
T-15 (SSE streaming) is not a finding: Kong buffers an event stream unless the backend sends `X-Accel-Buffering: no`, which
streaming services behind Kong send and the sandbox backend copies; without the header the events arrive together at the end.

| Test | Known finding of the sandbox Kong configuration | Reason |
| --- | --- | --- |
| T-05 | client copies of identity headers reach the backend | the JWT plugin clears them only on JWT routes; on the API-key route the client's `x-company-name` and `x-company-domain` arrive unchanged (the app-repository plugin clears `x-user-roles`), on the scoped and frontend routes all five |
| T-10 | an idle WebSocket closes after 60 s | the route has Kong's default 60 s read timeout, which also ends a WebSocket without traffic; the test wants it open beyond 15 minutes (the long call route of `sandbox-stream` raises the timeout on its Service, the WebSocket route of `sandbox-echo` does not) |
| T-22 | a websocket `Upgrade` reaches the web app over HTTP/1.1 | Kong 3.9.5 sets `upstream_upgrade` and `upstream_connection` from the client's `Upgrade` header in the router phase (`kong/runloop/handler.lua`), before plugins run, so `unique-strip-upgrade` cannot strip it; the same holds over HTTP/2 when a client sends the header there (measured with a raw HTTP/2 request: the web app got `Upgrade: websocket` with and without the plugin) |
| T-24 | spoofed leftmost `X-Forwarded-For` | Kong appends the peer address to a client's `X-Forwarded-For`, so the leftmost entry at the backend is the client's value; `X-Real-IP` is the real peer |
| T-28 | a request waits beyond 10 s while the key set or the app repository is black-holed | neither `unique-jwt-auth` nor `unique-app-repo-auth` sets a timeout on its HTTP call, so it waits for nginx's socket default; a stopped dependency (connection refused) is refused at once |
| T-43 | an alternative spelling gets past a rule that names the exact one, in three ways | (a) the identity headers are removed by their dash spelling only, so a client's `x_user_id`, `X_USER_ID` or `x-user_id` (and the same for the other identity headers and `x-service-id`) reaches the backend on the JWT and API-key routes: 24 forms; (b) the block list is a route on a path prefix, so a form of the blocked path that continues its last segment (`;x=1`, `#fragment`, `%23fragment`) falls to the JWT route and is served to a caller with a valid token: 3 forms; (c) the open routes (SCIM, webhook, `.well-known`) forward `..%2f` and `..;/` unresolved, so a backend that resolves them serves a protected path without credentials: 4 forms from each of the three prefixes, 12 in all |
