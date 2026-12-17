# 0004 The service decides every request, Envoy Gateway resources attach, strip and limit

## Status

Accepted

## Context

Envoy Gateway can do part of the authentication with its own resources. A SecurityPolicy can validate a JWT, a
ClientTrafficPolicy can remove headers, a BackendTrafficPolicy sets timeouts. Splitting the authentication between
those resources and a service has costs:

- two places to read for one answer
- two places that can disagree
- different behaviour on a JWT route and on an API-key route

The authentication has to:

- cover JWTs and API keys
- strip the identity headers
- mint and redeem WebSocket tickets
- answer refusals with one body shape

The identity provider and the API key validator stay the same.

The options were:

- native JWT validation in the gateway, plus a service for API keys and tickets
- a service for everything
- a Wasm or Lua extension inside the proxy

A native JWT filter cannot refuse with the contract's status and body without giving a reason. It cannot set the
identity headers the backends expect, and it leaves the ticket flow to a second component. An in-proxy extension ties
the logic to the proxy's release, and cannot be tested without it.
[Decision 0009](0009-keep-the-key-set-handling-in-the-service.md) compares the native JWT validation in detail.

## Decision

The Go service in `services/envoy-gateway-ext-authz` owns every authentication decision, over the gRPC `ext_authz`
protocol:

- bearer tokens
- API keys
- WebSocket tickets
- the identity headers it sets
- the refusals it answers
- the public and blocked routes

Envoy Gateway's own resources never decide who a caller is. They only:

- attach: one policy on the Gateway sends every request to the service
- strip: client copies of the headers only the service sets are removed before routing
- limit: header sizes, timeouts, rate limits

Which mode a route is in is not a setting of the service or of a policy. A team chooses it on its own route, as
[decision 0010](0010-choose-the-auth-mode-by-an-annotation-on-the-teams-httproute.md) records. The extension is
configured through that annotation and the umbrella chart, never by editing the service.

## Consequences

- One place answers "who is this caller". A gateway module for another proxy needs only the policy that points it at
  the service.
- A new route needs no central change. The gateway team keeps control of what each mode does.
- One policy on the Gateway applies to every route, so CORS and the connection timeouts are set once.
- Every request calls the service, public and blocked routes included. That adds latency; the measured cost is in the
  [evidence table](../reference/evidence.md). A service outage answers 503 on every route.
- The proxy fails closed: the chart does not allow `failOpen`. The proxy's timeout stays above the service's dependency
  timeout, so the service refuses a slow dependency before the proxy gives up.
- `x-user-id` and `x-company-id` are inputs of API-key mode, so they cannot be removed before routing. The service
  replaces or removes them on every request it decides.
- Gaps that come from the proxy remain known findings of the module (the Envoy Gateway
  [results](../../dev/sandbox/gateways/envoy-gateway/BASELINE.md)). A gateway-level resource must not grow a second
  decision path to close them.

See also the [request flows](../concepts/request-flows/README.md), which follow a request through each mode.
