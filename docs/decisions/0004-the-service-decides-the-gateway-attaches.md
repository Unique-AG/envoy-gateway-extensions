# 0004 The service decides every request, Envoy Gateway resources attach, strip, limit and answer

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

Envoy Gateway's own resources never decide who a caller is. They only:

- attach: a policy names a route or selects it by label, and names the service
- strip: client copies of the headers only the service sets are removed before routing
- limit: header sizes, timeouts, rate limits
- answer directly: a blocked route is denied by its own policy, without a call to the service

The mode of a route is chosen by the policy that applies to it, not by a setting in the service. The service listens
on one port per mode, and the port a SecurityPolicy names is the mode. The policy on the Gateway names the JWT port, so
a route that no label and no list names is protected.

An application chart chooses another mode with a label on its HTTPRoute. The umbrella chart renders one policy per mode
in each namespace it is given, selecting routes by the label:

- a route in API-key mode gets a policy with the API-key port
- a route in no-auth mode gets a policy without `extAuth`
- a blocked route gets a policy that denies every request

The umbrella chart's route lists, which name routes centrally, stay as a second input for the same policies. The
extension is configured through the label and the umbrella chart, never by editing the service.

## Consequences

- One place answers "who is this caller". A gateway module for another proxy needs only the policy that points it at
  the service.
- A new route needs no central change: its chart sets the label. The gateway team keeps control of what each mode does.
- A route takes its mode from the label or from a list, never both. The chart cannot see a second policy on the same
  route when it renders. Envoy Gateway would then pick one of the two by the policies' age and names.
- A route policy replaces the Gateway's. So the chart repeats the settings every route needs, CORS and the connection
  timeouts, in each policy it writes.
- A call to the service adds latency. The measured cost is in the [evidence table](../reference/evidence.md).
- The proxy fails closed: the chart does not allow `failOpen`. The proxy's timeout stays above the service's dependency
  timeout, so the service refuses a slow dependency before the proxy gives up.
- `x-user-id` and `x-company-id` are inputs of API-key mode, so they cannot be removed before routing. The service
  replaces or removes them on every request it decides.
- A no-auth route reaches no service. A client's copies of those headers reach its backend, unless the route removes
  them with a `RequestHeaderModifier` filter, as the sandbox routes do.
- Gaps that come from the proxy remain known findings of the module (the Envoy Gateway
  [results](../../dev/sandbox/gateways/envoy-gateway/BASELINE.md)). A gateway-level resource must not grow a second
  decision path to close them.

See also the [request flows](../concepts/request-flows/README.md), which follow a request through each mode. Later,
[decision 0010](0010-choose-the-auth-mode-by-an-annotation-on-the-teams-httproute.md) moved the choice of a route's
mode from the labels, lists and ports to an annotation the service reads.
