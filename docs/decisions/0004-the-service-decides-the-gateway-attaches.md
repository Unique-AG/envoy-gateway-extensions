# 0004 The service decides every request, Envoy Gateway resources attach, strip, limit and answer

## Status

Accepted

## Context

Envoy Gateway can do part of what the Kong plugins do with its own resources: a SecurityPolicy can validate a JWT, a
ClientTrafficPolicy can remove headers, a BackendTrafficPolicy sets timeouts. Splitting the authentication between those
resources and a service would give two places to read for one answer, two places that can disagree, and behaviour that
differs between a JWT route and an API-key route. The Kong plugins authenticate JWTs and API keys, strip the identity
headers, mint and redeem WebSocket tickets and answer refusals with one body shape; a replacement has to keep all of
it, and the identity provider and the API key validator stay the same during a migration.

The options were native JWT validation in the gateway plus a service for API keys and tickets, a service for everything,
and a Wasm or Lua extension inside the proxy. A native JWT filter cannot refuse a request the way the plugins do (status,
body, no reason given), cannot set the identity headers the backends expect, and leaves the ticket flow to a second
component. An in-proxy extension ties the logic to the proxy's release and cannot be tested without it.
[Decision 0009](0009-keep-the-key-set-handling-in-the-service.md) compares the native JWT validation in detail.

## Decision

The Go service in `services/envoy-gateway-ext-authz` owns every authentication decision, over the gRPC `ext_authz`
protocol: bearer tokens, API keys, WebSocket tickets, the identity headers it sets and the refusals it answers. Envoy
Gateway's own resources never decide who a caller is. They only attach (a policy names a route or selects it by label, and
names the service), strip (client copies of the headers only the service sets are removed before routing), limit (header
sizes, timeouts, rate limits) and answer directly (a blocked route is denied by its own policy, without a call to the
service).

The mode of a route is chosen by the policy that applies to it, not by a setting in the service: the service listens on
one port per mode, and the backend port a SecurityPolicy names is the mode. The policy on the Gateway names the JWT port,
so a route that no label and no list names is protected. An application chart chooses another mode for its route with a
label on the HTTPRoute, as it chose the gateway's plugins by annotation before, and the umbrella chart renders the
policies: in each namespace it is given, one per mode that selects the routes by the label. A route in the API-key mode
gets a policy with the API-key port, a route in the no-auth mode a policy without `extAuth`, and a blocked route a policy
that denies every request. The umbrella chart's route lists, which name routes centrally, stay as a second input for the
same policies during the migration. The extension is configured through the label and the umbrella chart, never by
editing the service.

## Consequences

- One place answers "who is this caller"; a gateway module for another proxy needs only the policy that points it at the
  service.
- A new route needs no central change: its chart sets the label, and the gateway team keeps control of what each mode
  does. A route takes its mode from the label or from a list, never both: the chart cannot see a second policy on the
  same route when it renders, and Envoy Gateway then gives the route to one of the two by the policies' age and names,
  not by the mechanism (measured in the umbrella chart's README).
- A route policy replaces the Gateway's, so the chart repeats the settings every route needs (CORS and the connection
  timeouts) in each policy it writes.
- A call to the service adds latency: the measured cost is in the [evidence table](../reference/evidence.md).
- The proxy fails closed: the chart does not allow `failOpen`, and the proxy's timeout stays above the service's
  dependency timeout, so a slow dependency is refused by the service before the proxy gives up.
- `x-user-id` and `x-company-id` are inputs of the API-key mode, so they cannot be removed before routing; the service
  replaces or removes them on every request it decides. A no-auth route reaches no service, so a client's copies reach
  its backend unless the route itself removes them with a `RequestHeaderModifier` filter, as the sandbox routes do.
- Gaps that come from the proxy, not from the service, remain known findings of the module (the Envoy Gateway
  [results](../../dev/sandbox/gateways/envoy-gateway/BASELINE.md)); a gateway-level resource must not grow a second
  decision path to close them.

See also the [request flows](../concepts/request-flows/README.md), which follow a request through each mode, each
failure and each header this decision puts in place, and [decision 0010](0010-choose-the-auth-mode-by-an-annotation-on-the-teams-httproute.md),
which moves the choice of a route's mode from the labels, lists and ports to an annotation the service reads.
