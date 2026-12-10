# Gateway module: Kong

A sandbox Kong configuration modelled on a typical production setup (the versions are `KONG_CHART_VERSION` and
`KONG_PLUGINS_CHART_VERSION` in `settings.env`, and the images in `base/kong/values.yaml`): two controller replicas, an autoscaled gateway behind a `LoadBalancer`
Service with `externalTrafficPolicy: Local`, Cilium network policies, the JWT and app-repository plugins of `kong-plugins`,
CORS, WebSocket tickets in Redis and 14 HTTPS listeners. Everything runs from public images and charts; no registry login
is needed.

The base configuration sits in `base/`. The changes kind needs live in `overlays/kind/` and are passed after it (Helm values) or
applied next to it (additive policies), so `base/` reads like a deployable setup and `overlays/kind/` lists every deviation.

| Path | Content |
| --- | --- |
| `Tiltfile` | `setup(cfg, deps)` of the module contract ([sandbox README](../../README.md#module-contract)) |
| `e2e.env` | the e2e keys of this gateway and its known findings, each with its reason |
| `base/plugins/` | values of the `kong-plugins` chart, which ships the plugin code |
| `base/kong/` | the Kong release: chart values, environment ConfigMaps, GatewayClass, network policies |
| `base/routing/` | what Kong serves: Gateway `sandbox-gateway`, routes and plugin configuration |
| `overlays/kind/` | the kind changes: Helm values for both modes and per mode, the metrics NodePort, two additive policies |
| `BASELINE.md` | the measured result of every e2e test |

The folders carry no install order: the `Tiltfile` sets it through `resource_deps`, in the order of the table below.

## Resources

| Tilt resource | What it does |
| --- | --- |
| `kong-plugins` | OCI chart `kong-plugins` (`KONG_PLUGINS_CHART_VERSION`), release in `system`, values `base/plugins/values.yaml` |
| `kong-env` | the two environment ConfigMaps; they must exist before the Kong pods start, or `helm --wait` never finishes |
| `kong` | chart `kong/ingress` (`KONG_CHART_VERSION`), release `kong` in `system`: base values, `overlays/kind/values-kind.yaml`, `overlays/kind/values-<mode>.yaml`, `gateway.replicaCount` |
| `kong-config` | GatewayClass, network policy, Gateway `sandbox-gateway`, routes, plugins, `overlays/kind/metrics-nodeport.yaml`, the two additive policies `overlays/kind/networkpolicy-webhook.yaml` and `overlays/kind/networkpolicy-metrics.yaml` |
| `forwarder` | `cilium-l2` mode only, started through `cfg.host_path` |
| `kong-ready` | curl with retries until `docs.<NIP_DOMAIN>` answers 301 through the mode's host port (no DNS: `--connect-to`, `--insecure` because it only checks readiness) |

`GATEWAY_REPLICAS` is capped at `WORKER_NODES` with a log line: required anti-affinity would leave a Pending pod and
`helm --wait` would time out.
With one replica the gateway PodDisruptionBudget of the base values is switched off (`gateway.podDisruptionBudget.enabled=false`):
the chart refuses a budget on a single replica.

Gateway pods: required node affinity to workers (nodes with a pool label), required pod anti-affinity on
`kubernetes.io/hostname`, rolling update `maxSurge: 0` / `maxUnavailable: 1`, so there is exactly one replica per worker.
Controller pods: required node affinity to worker 1 (`sandbox.unique.test/ingress=true`), which the node-level tests
never disrupt. A drain that evicts the leader together with a backend pod leaves Kong on the gone pod's address until a
new leader syncs (see BASELINE.md, Notes), and T-38 would measure that hand-over instead of the drain.

## Delta table (base configuration to kind)

| Base file | Setting in `base/` | Changed for kind and why |
| --- | --- | --- |
| `base/plugins/values.yaml` (chart `kong-plugins`, `KONG_PLUGINS_CHART_VERSION` in `settings.env`) | `prometheus.enabled: false` | The chart's PrometheusRule needs the Prometheus Operator CRDs, which kind does not have. Plugin Lua code comes from the chart's ConfigMaps (no custom Kong image). |
| chart `kong/ingress` from `charts.konghq.com` (`KONG_CHART_VERSION` in `settings.env`) | release `kong` in `system` | none; the Kong CRDs come with the chart. |
| `base/kong/values.yaml` | public images `docker.io/kong/kong` and `docker.io/kong/kubernetes-ingress-controller`, each pinned to its upstream multi-arch index digest; no pull secret; `serviceMonitor`, gateway autoscaling, `LoadBalancer` Service with `externalTrafficPolicy: Local` | Overlay `overlays/kind/values-kind.yaml`: `serviceMonitor.enabled: false`; `gateway.autoscaling.enabled: false` with `gateway.replicaCount` from `GATEWAY_REPLICAS` (no metrics-server on kind); required node affinity to workers, required anti-affinity on hostname, `maxSurge: 0` / `maxUnavailable: 1`; controller pods pinned to worker 1 by a required node affinity. Overlay `overlays/kind/values-nodeport.yaml`: `proxy.type: NodePort`, TLS node port 30443, `externalTrafficPolicy: Cluster` (the host port reaches worker 1 only and kind has no load balancer health check that would steer around a restarting local pod). Overlay `overlays/kind/values-cilium-l2.yaml`: `proxy.type: LoadBalancer` and `externalTrafficPolicy: Local` as in the base values, the address is pinned by `--set-string` of the annotation `lbipam.cilium.io/ips` from `LB_IP`. Everything else unchanged (controller spread constraints, PDBs, grace period, priority class). |
| `base/kong/config-maps.yaml`, `base/kong/gateway-class.yaml` | environment ConfigMaps without a namespace, GatewayClass `kong` | none (the ConfigMaps get the namespace `system` when Tilt applies them) |
| Secret `ws-ticket-record-secret` | read by the gateway pods (`customEnv`) | From `dummySecrets` of `dev/sandbox/platform/base/values.yaml`: namespace `system`, key `secret`, dummy value. A deployment would create it with a password generator such as External Secrets, which kind does not run. |
| Secret `redis-replication-auth` | read by the gateway pods (`customEnv`) | From `dummySecrets` of `dev/sandbox/platform/base/values.yaml`: keys `username` and `password`, in `system` and in `cache`; the sandbox Redis reads its password from the same Secret. |
| listener Secrets `*-gateway-tls` | referenced by the Gateway listeners | `listeners` of `dev/sandbox/platform/base/values.yaml`: one Certificate per listener from the sandbox CA, see `dev/sandbox/platform/README.md`. |
| `base/kong/kong-extras-networkpolicy.yaml` | Cilium policies `kong-gateway` and `kong-controller` | none; the two additive policies in `overlays/kind/` cover what kind needs (see below). |
| `base/routing/global-plugins.yaml` | header clean-up, app-repository auth, route blocking, route metrics, `unique-strip-upgrade` | none (`app_repository_url` points at the mock service `node-app-repository` in `apps`). |
| `base/routing/cluster-plugins.yaml` | CORS origins, `unique-jwt-auth` with issuer, JWKS, project ID, WebSocket tickets and Redis | none; hostnames use the sandbox suffix `127.0.0.1.nip.io`, the JWKS and Redis endpoints are mock services, `zitadel_project_id` is a neutral sandbox value. |
| `base/routing/gateway.yaml` | Gateway `sandbox-gateway`, 14 HTTPS listeners | No `cert-manager.io/cluster-issuer` annotation: ACME cannot reach kind, so the sandbox creates explicit Certificates with the same Secret names from its CA issuer. |
| `base/routing/routes.yaml` | `docs-redirect` in namespace `ops`, 301 to an external documentation site | none; it doubles as the `kong-ready` check. `dev/sandbox/platform/base/` creates `ops`. |
| Gateway API CRDs | standard channel, `GATEWAY_API_VERSION` in `settings.env` | The CRD stage applies the upstream standard-install release file of that version by URL. |

Listeners (hostname with the sandbox suffix, Secret name): `next` `web-gateway-tls`, `gateway` `services-gateway-tls`,
`api.sandbox` `api-gateway-tls`, `api` `api-extra-gateway-tls`, `id` `zitadel-gateway-tls`, `s` `shorturl-gateway-tls`,
`www.sandbox` `www-gateway-tls`, `sandbox` `root-gateway-tls`, `www` `www-extra-gateway-tls`, the apex `root-extra-gateway-tls`,
`sidebar-backend` `sidebar-backend-gateway-tls`, `sidebar` `sidebar-gateway-tls`, `docs` `docs-gateway-tls`,
`*.mcp` `wildcard-mcp-gateway-tls`.

## Known behaviour on kind

- Network policy and NodePort: the base `kong-gateway` network policy admits `world` and `cluster` on the proxy ports
  8443 and 8543 only and port 8100 only from an in-cluster Prometheus pod. A request through the metrics NodePort
  30100 (host port `SANDBOX_METRICS_HOST_PORT`) arrives from `world` and was dropped (`Policy denied`). The suite (T-25)
  reads the metrics from the host, so `overlays/kind/networkpolicy-metrics.yaml` is an additive sandbox-only policy that admits
  `world`, `host` and `remote-node` on port 8100 and nothing else; the base policy stays untouched. The alternative, an
  in-cluster read of the metrics, would need a pod in the suite and would not use the same path as the other tests.
- Admission webhook: a managed control plane reaches the controller's webhook (port 8080) through the konnectivity agent,
  which the base `kong-controller` policy admits. On kind the API server calls the pod directly; the base policy drops the call
  (`Policy denied`, identity `kube-apiserver`) and every create or update of a Service, Gateway, HTTPRoute or Kong plugin
  waits for the 10 s webhook timeout (failure policy `Ignore`), which made a repeated `helm upgrade` of Kong take 50 s.
  `overlays/kind/networkpolicy-webhook.yaml` is an additive sandbox-only policy that admits the API server on port 8080 and nothing else.
- Kong answers 503 for a few seconds after the Gateway is Programmed; `kong-ready` and the suite's readiness wait retry.
- The CORS origins and `ticket_allowed_origins` are port-less, as a deployment on port 443 has them. The suite sends
  that origin (T-08, T-20), so the checks do not depend on the host port. A browser on the `nodeport` URL
  (`:8443`) sends `Origin: https://next.127.0.0.1.nip.io:8443`, which both refuse; the sandbox has no browser client.
- A variant behind an external load balancer (`KONG_REAL_IP_*`, `KONG_TRUSTED_IPS`, ClusterIP Service) is
  not part of this module; a separate gateway module would carry it.

## E2E tests

`e2e.env` names `GATEWAY_WORKLOAD` (`system/kong-gateway`) and `GATEWAY_POD_SELECTOR` for the node-level tests,
`GATEWAY_METRICS_PATH` and the known findings. Each finding in `E2E_KNOWN_FINDINGS` has its reason next to it in
`e2e.env` and here; the suite keeps asserting the secure behaviour, so another gateway still has to pass these tests.
The measured result per test is in `BASELINE.md`.
T-15 (SSE streaming) is not a finding: Kong buffers an event stream unless the backend sends `X-Accel-Buffering: no`, which
streaming services behind Kong send and the sandbox backend copies; without the header the events arrive together at the end.

| Test | Known finding of the sandbox Kong configuration | Reason |
| --- | --- | --- |
| T-05 | client copies of identity headers reach the backend | the JWT plugin clears them only on JWT routes; on the API-key, scoped and frontend routes `x-user-id`, `x-company-*` and `x-user-roles` from the client arrive unchanged |
| T-10 | an idle WebSocket closes after 60 s | the route has Kong's default 60 s read timeout, which also ends a WebSocket without traffic; the test wants it open beyond 15 minutes (the long call route of `sandbox-stream` raises the timeout on its Service, the WebSocket route of `sandbox-echo` does not) |
| T-22 | a websocket `Upgrade` reaches the web app over HTTP/1.1 | Kong 3.9.5 sets `upstream_upgrade` and `upstream_connection` from the client's `Upgrade` header in the router phase (`kong/runloop/handler.lua`), before plugins run, so `unique-strip-upgrade` cannot strip it; over HTTP/2 the header is dropped and the backend answers 426 |
| T-24 | spoofed leftmost `X-Forwarded-For` | Kong appends the peer address to a client's `X-Forwarded-For`, so the leftmost entry at the backend is the client's value; `X-Real-IP` is the real peer |
