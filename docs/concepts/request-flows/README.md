# Request flows

How a request travels from a client through Envoy Gateway and the external authorization service to a backend: which
resource acts at which hop, what each hop adds or removes, and what the client sees when a step refuses or fails. The
pages describe the defaults of the umbrella chart [`charts/envoy-gateway-extensions`](../../../charts/envoy-gateway-extensions/README.md)
and of the service [`services/envoy-gateway-ext-authz`](../../../services/envoy-gateway-ext-authz/README.md); the
sandbox's [Envoy Gateway module](../../../dev/sandbox/gateways/envoy-gateway/README.md) runs them, and the e2e suite and
the Envoy-in-the-loop tests assert what the pages state. Why the service decides and the gateway only attaches is
[decision 0004](../../decisions/0004-the-service-decides-the-gateway-attaches.md).

![Topology: a client sends HTTPS to the Envoy proxy fleet, which removes spoofable headers, answers CORS, asks the authorization service on port 9001 with the route's metadata, then routes to the backends; the service calls the identity provider key set, the API key validator and the Redis ticket store](img/topology.svg)

## The hops

The numbers match the stages inside the proxy in the diagram.

1. **Early header removal.** The ClientTrafficPolicy on the Gateway removes `clientTraffic.removeRequestHeaders`
   (`x-company-name`, `x-company-domain`, `x-user-roles`, `x-service-id`) from every request before routing, and, with
   `clientTraffic.trustedHops: 0`, a client's `X-Forwarded-For` and `X-Real-IP`. The same policy refuses request headers
   above `clientTraffic.maxRequestHeaderLimit` (128 KiB, answered with 431 before any Check) and drops header names with
   an underscore. `x-user-id` and `x-company-id` stay, because the API-key mode reads them from the client;
   [header trust](header-trust.md) follows each header through every hop.
2. **CORS.** The one SecurityPolicy carries `extAuth.cors`. A preflight is answered by the proxy and never reaches the
   service or the backend, on routes of every mode (T-20, T-50). Without `extAuth.cors.allowOrigins` no CORS filter is
   rendered.
3. **Decision.** The SecurityPolicy on the Gateway sends an ext_authz `Check` over gRPC to the service for every route,
   with the metadata of the route the request matched (`includeRouteMetadata`). The service reads the route's mode from
   its annotation `gateway.envoyproxy.io/unique-auth` and either lets the request go on with the identity headers it
   sets (none on a public route), or answers the client directly with a fixed status and body (always on a blocked
   route). When the service cannot be reached or does not answer within `extAuth.timeout` (3s), the proxy answers
   `extAuth.statusOnError` (503); `extAuth.failOpen` can only be `false`.
4. **Route and timeouts.** The HTTPRoute picks the backend; the BackendTrafficPolicy on the Gateway sets
   `backendTraffic.requestTimeout` (60s), `connectTimeout` (10s) and `upstreamIdleTimeout` (60s), and a route entry of
   `backendTraffic.routes` overrides them for one route.

The service listens on one gRPC port (9001, named `grpc`) for every mode. Its metrics port (9090, `/metrics`) and
health port (8081, `/healthz` and `/readyz`) are not on the request path; the proxies also probe the gRPC health service
on the gRPC port and take a pod that reports `NOT_SERVING` out within one interval
(`extAuth.backendSettings.healthCheck`).

## What attaches where

| Resource | Target | Effect on a request |
| --- | --- | --- |
| SecurityPolicy on the Gateway | the Gateway | `extAuth` to port 9001 with the route's metadata, and CORS: every route, in the mode its annotation chooses |
| Annotation `gateway.envoyproxy.io/unique-auth` | the team's own HTTPRoute | `jwt` (or none), `api-key`, `public` or `blocked`, read by the service |
| ClientTrafficPolicy | the Gateway | early header removal, client address handling, header size limit, underscore headers |
| BackendTrafficPolicy | the Gateway, and HTTPRoutes of `backendTraffic.routes` | request, connect and upstream idle timeouts |

A route takes its mode from its annotation, within the modes the service's `routes.allowedModes` grants its
namespace; how a route's mode is found and what a typo or a missing grant answers is on
[public and blocked routes](public-and-blocked.md). The service answers every `Check` with gRPC status OK at the transport level, so the proxy always applies the service's
answer; it applies its own `statusOnError` only when no answer arrives (see [failure paths](failure-paths.md)).

## Pages

| Page | Flow |
| --- | --- |
| Request flows (this page) | topology, hops, what attaches where |
| [JWT mode](jwt.md) | the default: a bearer token checked against the identity provider key set, refusals, key rotation |
| [API-key mode](api-key.md) | a key the API key validator vouches for, the roles it answers, what reaches the backend |
| [WebSocket tickets](websocket-ticket.md) | mint a single-use ticket with a token, redeem it on the upgrade |
| [Public and blocked routes](public-and-blocked.md) | routes without authentication and blocked routes, how a route's mode is found |
| [Failure paths](failure-paths.md) | what a client gets when the service, a dependency or the ticket store is down, and the signal |
| [Header trust](header-trust.md) | which headers the proxy removes, which the service sets, what each backend receives |
| [Kong compared](kong-comparison.md) | the default of each gateway, how a route gets its mode, the measured differences |

## Where this lives in the code

- The policies: [`securitypolicies.yaml`](../../../charts/envoy-gateway-extensions/templates/securitypolicies.yaml),
  [`clienttrafficpolicy.yaml`](../../../charts/envoy-gateway-extensions/templates/clienttrafficpolicy.yaml),
  [`backendtrafficpolicy.yaml`](../../../charts/envoy-gateway-extensions/templates/backendtrafficpolicy.yaml), the
  timeout check in [`_helpers.tpl`](../../../charts/envoy-gateway-extensions/templates/_helpers.tpl), the defaults in
  [`values.yaml`](../../../charts/envoy-gateway-extensions/values.yaml).
- The service's port: [service chart values](../../../charts/envoy-gateway-ext-authz/values.yaml)
  (`service`); the routing by the annotation in
  [`routemode.go`](../../../services/envoy-gateway-ext-authz/internal/authz/routemode/routemode.go), and the decision
  core in [`server.go`](../../../services/envoy-gateway-ext-authz/internal/authz/server.go) and
  [`response.go`](../../../services/envoy-gateway-ext-authz/internal/authz/response.go).
- What Envoy does with the answers, in the shape Envoy Gateway renders the chart:
  [`envoy_test.go`](../../../services/envoy-gateway-ext-authz/test/envoy/envoy_test.go) with its
  [`bootstrap.yaml`](../../../services/envoy-gateway-ext-authz/test/envoy/testdata/bootstrap.yaml).
- The CORS preflight answered before the decision: T-20 in [`noauth_test.go`](../../../test/e2e/noauth/noauth_test.go)
  and on each mode T-50 in [`routemode_test.go`](../../../test/e2e/routemode/routemode_test.go);
  the header limit: T-42 in [`limits_test.go`](../../../test/e2e/limits/limits_test.go).
