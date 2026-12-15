# Kong and Envoy Gateway compared

The sandbox runs both gateways against the same backends and the same e2e suite: the
[Kong module](../../../dev/sandbox/gateways/kong/README.md), a Kong configuration modelled on a typical production setup
with the JWT, API-key and ticket plugins, and the Envoy Gateway module with this repository's charts. The biggest
difference is the default. On Kong a route is open unless it carries a plugin annotation; with the umbrella chart a
route is in the JWT mode unless its HTTPRoute is annotated otherwise.

![Side by side: on Kong a route without an annotation has no authentication and each mode needs an annotation; on Envoy Gateway a route nobody annotated gets the JWT mode and the annotation picks api-key, public or blocked](img/kong-comparison.svg)

## How a route gets its authentication

| | Kong | Envoy Gateway with the service |
| --- | --- | --- |
| A route nobody marked | no authentication: only the global plugins run, CORS and the removal of `x-service-id` | the JWT mode, from the Gateway's SecurityPolicy |
| JWT | annotation `konghq.com/plugins: unique-jwt-auth` on the route | no mark needed |
| API key | annotation `unique-app-repo-auth` | annotation `gateway.envoyproxy.io/unique-auth: api-key`, in a namespace granted `api-key` |
| No authentication | no annotation | annotation `public`, in a namespace granted it: the service allows the request and removes the identity headers |
| Blocked | annotation `unique-block-route`: a request termination with 403 and the message "This route is blocked." | annotation `blocked`, in a namespace granted it: 403 `{"message":"Forbidden"}` from the service |
| WebSocket tickets | inside `unique-jwt-auth`, with the same redeem paths and mint suffix as the sandbox's service | the service in the JWT mode ([WebSocket tickets](websocket-ticket.md)) |
| The `apiKey` query parameter | forwarded to the backend with the rest of the query | removed by default (`apiKey.stripQueryKey`), so the key stays out of the backend's URL and logs; this is a behaviour difference, and a backend that reads the key from the query needs `apiKey.stripQueryKey: false`, set in `extAuthz.config.apiKey` of the umbrella chart, to get Kong's behaviour back |
| Where the decision runs | Lua plugins inside each gateway pod | a separate service, one gRPC `Check` per request ([overview](README.md)) |

A forgotten annotation on Kong leaves a route open; on Envoy Gateway a forgotten annotation leaves the route in the JWT
mode, and a misspelled one or a mode the namespace is not granted is refused with 403, so each mistake fails closed. The plugin and its annotations are in the Kong module's
[`chart/values.yaml`](../../../dev/sandbox/gateways/kong/chart/values.yaml) (`clusterPlugins`, where only the CORS and
header plugins are `global`) and its `workloads/` values; the Envoy side is in
[public and blocked routes](public-and-blocked.md).

## Measured differences

Every number comes from the results files of the two modules, taken on one laptop in a kind cluster; they show the
order of magnitude, not production figures ([evidence](../../reference/evidence.md)). Kong's rows were taken on an
ingress the sandbox no longer has, as its results file says.

| Test | Kong | Envoy Gateway with the service |
| --- | --- | --- |
| T-02 HS256 token signed with the public key | 403 | 401, like every other refused token |
| T-05 spoofed identity headers | known finding: client copies reach the backend on the API-key route (`x-company-name`, `x-company-domain`), the scoped and the frontend route (all five) | pass: removed before routing or replaced by the service, which also removes `x-user-id` and `x-company-id` on public routes |
| T-10 idle WebSocket | known finding: closed after 60 s, Kong's default read timeout | pass: open beyond 15 minutes, up to the route's `streamIdleTimeout` |
| T-24 client address | known finding: Kong appends the peer to a client's `X-Forwarded-For`, so the leftmost entry is the spoofed value | pass: the client's `X-Forwarded-For` and `X-Real-IP` are removed |
| T-28 dependency black-holed | known finding: the request waits past 10 s, no plugin sets a timeout | pass: 403 after the service's 2 s dependency timeout |
| T-41 latency of the JWT check, p50 / p99 | +0.18 ms / +0.25 ms | +0.80 ms / +1.93 ms against a route that skipped the service; +0.11 ms / -0.07 ms against a public `Check` |
| T-42 header of 140 KiB | 400 | 431 |
| T-43 header and path tricks | known finding: 15 path forms served, and underscore spellings of the identity headers reach the backend | known finding: 2 forms of the blocked path served with a valid token; no header spelling reaches the backend |
| T-47 restart of the authorization under load | not applicable: the plugins run inside the gateway | pass: no failed request in a rolling restart or a deleted pod |
| T-22 `Upgrade` on a frontend route | known finding | known finding, for the same reason: the upgrade happens before the route's filter |

The extra latency is the price of the separate service: a gRPC round trip per request instead of a plugin call in the
same process. The failure modes it adds, a service that is down or slow, are on [failure paths](failure-paths.md).

## Where this lives

- Kong: the module [README](../../../dev/sandbox/gateways/kong/README.md) (plugins, findings and their reasons) and its
  [BASELINE](../../../dev/sandbox/gateways/kong/BASELINE.md).
- Envoy Gateway: the module's [BASELINE](../../../dev/sandbox/gateways/envoy-gateway/BASELINE.md) and the
  [umbrella chart](../../../charts/envoy-gateway-extensions/README.md).
- Both: the [evidence](../../reference/evidence.md) page and the [test catalogue](../../../test/e2e/README.md).
