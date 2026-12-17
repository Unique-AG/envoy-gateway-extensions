# 0010 Choose the auth mode by an annotation on the team's HTTPRoute, under one SecurityPolicy

## Status

Accepted

## Context

[Decision 0004](0004-the-service-decides-the-gateway-attaches.md) lets the service decide every request. The service
also needs to know which mode a route is in: `jwt`, `api-key`, `public` or `blocked`.

Choosing the mode in the gateway's own resources has costs. A policy that targets a route replaces the Gateway's, so each
one would repeat CORS and the timeouts. A route matched by two policies gets one of them by age and name, not by
intent. A misspelt label would fall silently into the JWT mode.

Envoy Gateway v1.10 can send the matched route's identity with each `Check`: with `extAuth.includeRouteMetadata`, the
filter metadata `envoy-gateway` carries `resources: [{kind, namespace, name, annotations}]`. Only annotations whose key
starts with `gateway.envoyproxy.io/` are included, with that prefix removed. Labels and other annotations never reach
the service.

## Decision

One SecurityPolicy on the Gateway sends every request to the service's one gRPC port (9001, named `grpc`), with the
route metadata. A team chooses the mode of its route with the annotation `gateway.envoyproxy.io/unique-auth` on its
own HTTPRoute: `jwt` (also without the annotation), `api-key`, `public` or `blocked`. The service reads the annotation
and decides. The gateway keeps only attaching, stripping, limiting and the CORS preflight.

The key carries Envoy Gateway's prefix because no other prefix is forwarded. The prefix belongs to Envoy Gateway, which
could define the same key later, so an upgrade checks its route annotations.

The rules fail closed and never fall back to a weaker mode:

- no route metadata, or a route without the annotation: the JWT mode;
- a value outside the four, in another case or empty: 403, reason `invalid_route_mode`;
- more than one route, no route, or fields of another shape: 403, reason `invalid_route_metadata`.

A public route is a `Check` that the service allows after removing every identity header, `x-service-id` included. A
blocked route is a `Check` it refuses with the fixed 403.

## Consequences

- The trust boundary is the Kubernetes RBAC on HTTPRoutes: whoever may edit a team's HTTPRoute chooses its mode. No
  per-namespace restriction exists on purpose, because the application runs in a few trusted namespaces. A
  SecurityPolicy that targets a route still replaces the Gateway's and leaves the route unchecked. Envoy Gateway lists
  such routes in the condition `Overridden` of the Gateway's policy. Only the gateway team should be allowed to create
  SecurityPolicies.
- One CORS block and one set of settings, because no route policy replaces the Gateway's.
- Every request calls the service, public and blocked ones included: one gRPC round trip more on those routes, and a
  service outage answers 503 there too. In exchange, client copies of the identity headers are removed on every route
  without a filter, and every refusal has the same body and a metric.
- A change of the annotation takes effect when Envoy Gateway pushes the route again, without a change to the umbrella
  chart or a restart of the service.
- A blocked route is refused by the service, so a path the route does not match is not blocked. Paths with matrix
  parameters or percent-encoded characters can fall to the JWT catch-all route, where a valid token passes.
- The timeouts per route are not an annotation: the annotations reach only the `Check`, not a BackendTrafficPolicy, so
  a route that needs other timeouts ships its own.
- The metadata comes from the proxy's configuration, not the request, but the service parses it as untrusted input
  and fuzzes the parser.
