# 0009 Keep the key-set handling in the service, without a JWKS library or the gateway's JWT validation

## Status

Accepted

## Context

The JWT mode needs the identity provider's key set: fetch it, cache it, pick the key a token names and refuse keys and
tokens that do not fit. `golang-jwt` parses a token and checks its signature and registered claims. The key set, the
choice of key and the mapping of claims to identity headers are the service's own code (the
[JWT mode](../../services/envoy-gateway-ext-authz/README.md#jwt-mode) describes the behaviour). Two ways would remove
that code:

- a JWKS library
- the JWT validation of an Envoy Gateway SecurityPolicy, which
  [decision 0004](0004-the-service-decides-the-gateway-attaches.md) set aside without comparing it in detail

The JWKS libraries found fetch and cache a key set, but none makes the checks around it. These would stay in the
service:

- the algorithm allow-list, and the check that a key's type fits the token's algorithm
- RSA keys of at least 2048 bits
- the host override of the key-set request, https only and the redirect rules
- a size cap on the key set
- the cached keys kept when a refresh fails
- one fetch at a time, and a grace period before an unknown key ID fetches again

The hand-written part is about 470 lines, and its tests pin each of these rules. A library in the
authentication path brings its own releases and supply chain to follow, for little removed code.

The native validation was assessed by reading the source of Envoy Gateway v1.10.1 and Envoy v1.40.2; none of it was run
on a cluster.

- Not available or not enforceable:
  - an algorithm allow-list (only on Envoy's unreleased main branch, and not exposed by Envoy Gateway)
  - a minimum RSA key size
  - a size cap on the key set
  - a refresh when a token names an unknown key ID (the keys refresh every `cacheDuration`, 300 s by default)
  - https only for the key-set URI (Envoy Gateway accepts an http URI)
- `claimToHeaders` copies strings, numbers and booleans; an array or an object arrives as base64-encoded JSON, so the
  identity provider's roles object cannot become `x-user-roles` without a Lua script.
- Envoy Gateway always forwards the verified token to the backend
  ([envoyproxy/gateway#10497](https://github.com/envoyproxy/gateway/issues/10497), a fix proposed in
  [#10595](https://github.com/envoyproxy/gateway/pull/10595)), and separate policies would have to remove the identity
  headers a client sends.
- The fixed refusal bodies need a `responseOverride` and a policy that strips headers, and a Lua runtime error lets the
  request continue (read from the source, not tested).
- Several policies selected by label would have to stay in step for every route, and the decision would be split
  between the proxy and the service, which decision 0004 avoids.

The native validation would save the call to the service on every JWT route, whose measured cost is in the
[evidence table](../reference/evidence.md), and the key-set code in the service.

Sources: the [Envoy Gateway API reference](https://gateway.envoyproxy.io/v1.10/api/extension_types/) (`JWT`,
`RemoteJWKS`, `ClaimToHeader`), the Envoy
[JWT authentication filter](https://www.envoyproxy.io/docs/envoy/v1.40.2/configuration/http/http_filters/jwt_authn_filter)
and its [configuration](https://www.envoyproxy.io/docs/envoy/v1.40.2/api-v3/extensions/filters/http/jwt_authn/v3/config.proto).

## Decision

The service verifies the tokens of the JWT mode itself: it fetches and caches the key set, chooses and checks the key,
and maps the claims to the identity headers. The key-set handling stays hand-written; no JWKS library is added, and
Envoy Gateway's JWT validation is not used.

## Consequences

- Every rule about keys and tokens lives in one package with its tests, and changes and ships with the service.
- Every JWT route pays for the call to the service.
- A JWKS library is worth another look once it makes the checks above itself.
- A new look at the native validation starts from what was not tested:
  - what a Lua runtime error does
  - the Host header and TLS of the key-set fetch through a backend reference
  - whether stale keys survive a failed refresh, and what an oversized key set does
  - whether weak RSA or HMAC keys are accepted
  - the shape of a refusal
  - whether a client can spoof the identity headers where routes of different modes meet
