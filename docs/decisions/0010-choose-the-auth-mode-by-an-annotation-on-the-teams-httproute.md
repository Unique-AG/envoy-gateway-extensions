# 0010 Choose the auth mode by an annotation on the team's HTTPRoute, under one SecurityPolicy

## Status

Accepted

## Context

[Decision 0004](0004-the-service-decides-the-gateway-attaches.md) let the service decide every request but chose the
mode outside it: the service listened on one port per mode, and the umbrella chart rendered one SecurityPolicy per mode
and namespace, selecting HTTPRoutes by a label, plus one per entry of central route lists. In use that had costs. A
route's policy replaces the Gateway's, so every policy repeated CORS and the timeouts. A route both labelled and listed
got two policies, and Envoy Gateway kept one by age and name, not by intent. A misspelt label fell silently into the JWT
mode. A route without authentication never reached the service, so each of its rules had to remove a client's
`x-user-id` and `x-company-id` with a filter of its own, and a blocked route answered with Envoy's body instead of the
fixed one.

Envoy Gateway v1.10 can send the matched route's identity with each `Check`: with `extAuth.includeRouteMetadata`, the
filter metadata `envoy-gateway` carries `resources: [{kind, namespace, name, annotations}]`. Only annotations whose key
starts with `gateway.envoyproxy.io/` are included, with that prefix removed; labels and other annotations never reach
the service.

## Decision

One SecurityPolicy on the Gateway sends every request to the service's one gRPC port (9001, named `grpc`), with the
route metadata. A team chooses the mode of its route with the annotation `gateway.envoyproxy.io/unique-auth` on its
own HTTPRoute: `jwt` (also without the annotation), `api-key`, `public` or `blocked`. The service reads the annotation
and decides; the gateway keeps only attaching, stripping, limiting and the CORS preflight.

The key carries Envoy Gateway's prefix because no other prefix is forwarded. The prefix belongs to Envoy Gateway, which
could define the same key later, so an upgrade checks its route annotations.

The rules fail closed and never fall back to a weaker mode:

- no route metadata, or a route without the annotation: the JWT mode;
- a value outside the four, in another case or empty: 403, reason `invalid_route_mode`;
- more than one route, no route, or fields of another shape: 403, reason `invalid_route_metadata`;
- a mode the route's namespace is not granted: 403, reason `mode_not_granted`.

The service's configuration `routes.allowedModes` grants `api-key`, `public` and `blocked` per namespace; `jwt` needs no
grant, an empty map allows the JWT mode alone, and an unknown mode name stops the service at start. A public route is a
`Check` that the service allows after removing every identity header it vouches for and `x-service-id`; a blocked route
is a `Check` it refuses with the fixed 403.

## Consequences

- The trust boundary is the Kubernetes RBAC on HTTPRoutes: whoever may edit a team's HTTPRoute chooses its mode, within
  the modes the gateway team granted its namespace. A SecurityPolicy that targets a route still replaces the Gateway's
  and leaves the route unchecked; Envoy Gateway lists such routes in the condition `Overridden` of the Gateway's
  policy, and only the gateway team should be allowed to create SecurityPolicies.
- One CORS block and one set of settings, because no route policy replaces the Gateway's; the ReferenceGrant is needed
  only when the Gateway lives outside the release namespace.
- Every request calls the service, public and blocked ones included: one gRPC round trip more on those routes, and a
  service outage answers 503 there too. In exchange, client copies of the identity headers are removed on every route
  without a filter, and every refusal has the same body and a metric.
- A change of the annotation takes effect when Envoy Gateway pushes the route again, without a change to the umbrella
  chart or a restart of the service.
- The route lists, the label selectors, the per-mode policies and the API-key port are removed, not deprecated: the
  umbrella chart's schema refuses the old keys, so an upgrade fails at render time instead of silently changing a
  route's mode.
- The timeouts per route stay a list in the umbrella chart: the annotations reach only the `Check`, not a
  BackendTrafficPolicy.
- The metadata comes from the proxy's configuration, not the request, but the service parses it as untrusted input
  and fuzzes the parser.
