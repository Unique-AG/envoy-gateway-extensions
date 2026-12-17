# Kong and Envoy Gateway compared

The sandbox runs both gateways against the same backends and the same end-to-end suite: a Kong configuration with the
JWT, API-key and ticket plugins, and the Envoy Gateway module with this repository's charts. The biggest difference is
the default. On Kong a route is open unless it carries a plugin annotation; with the
[gateway chart](../../../charts/envoy-gateway-extensions/README.md) a route is in the JWT mode unless its HTTPRoute is
annotated otherwise.

> [!TIP]
> **In short**
>
> - For operators and for application teams who move a route from Kong to Envoy Gateway.
> - Each Kong plugin annotation has an Envoy Gateway equivalent: the annotation `gateway.envoyproxy.io/unique-auth`
>   with `jwt`, `api-key`, `public` or `blocked`. A route nobody annotated is open on Kong and checked as JWT here.
> - A client sees 401 for a refused token, key or ticket and 403 for a blocked route, on both gateways. An HS256
>   token signed with the public key gets 403 on both. An `apiKey` query parameter no longer reaches the backend by
>   default.

![Side by side: on Kong a route without an annotation has no authentication and each mode needs an annotation; on Envoy Gateway a route nobody annotated gets the JWT mode and the annotation picks api-key, public or blocked](img/kong-comparison.svg)

## How a route gets its authentication

| | Kong | Envoy Gateway with the service |
| --- | --- | --- |
| A route nobody marked | no authentication: only the global plugins run, CORS and the removal of `x-service-id` | the JWT mode, from the Gateway's SecurityPolicy |
| JWT | annotation `konghq.com/plugins: unique-jwt-auth` on the route | no mark needed |
| API key | annotation `unique-app-repo-auth` | annotation `gateway.envoyproxy.io/unique-auth: api-key` |
| No authentication | no annotation | annotation `public`: the service allows the request and removes the identity headers |
| Blocked | annotation `unique-block-route`: a request termination with 403 and the message "This route is blocked." | annotation `blocked`: 403 `{"message":"Forbidden"}` from the service |
| WebSocket tickets | inside `unique-jwt-auth`, with the same redeem paths and mint suffix as the sandbox's service | the service in the JWT mode ([WebSocket tickets](websocket-ticket.md)) |
| The `apiKey` query parameter | forwarded to the backend | removed by default (`apiKey.stripQueryKey`); see the warning below |
| Where the decision runs | Lua plugins inside each gateway pod | a separate service, one gRPC [Check](../../reference/glossary.md#check) per request ([overview](README.md)) |

> [!WARNING]
> **The `apiKey` query parameter is removed on Envoy Gateway.** The service strips it by default, so the key stays out of
> the backend's URL and logs, while Kong forwards it with the rest of the query. A backend that reads the key from the
> query needs `apiKey.stripQueryKey: false`, set in `extAuthz.config.apiKey` of the gateway chart, to get Kong's behaviour
> back.

A forgotten annotation on Kong leaves a route open; on Envoy Gateway a forgotten annotation leaves the route in the JWT
mode, and a misspelled one is refused with 403, so each mistake fails closed. How a route's mode is found on the Envoy side is on
[public and blocked routes](public-and-blocked.md).

## Requests the two gateways answer differently

| Request | Kong | Envoy Gateway with the service |
| --- | --- | --- |
| Verified token without the company claims, or without `sub` | 500, read from the plugin's source, not run | 401 |
| API key with two `x-app-id` headers | 500 | 401 |
| API key with an empty `x-user-id` | served as a request without a user | 401 |
| Upload that pauses for 60 s | timed by a separate upload timeout of 60 s; not measured | 408 `stream timeout` |
| Backend silent for 60 s before its headers | 504 with Kong's own message | 504 `stream timeout` |

The proxy's access log marks both timeouts with the flag `SI`, the stream idle timeout.

## Metrics and alerts

Dashboards and alerts written for Kong's counters go silent after the move. The service counts every refusal in
`ext_authz_denials_total`, with the mode and a fixed reason. Kong counts only the refusals its plugins log as
warnings. The service chart ships alert rules with Kong's default thresholds and waits; they are off until
`prometheusRule.enabled` is set ([service chart values](../../reference/service-chart-values.md)).

Kong logs each refusal as a warning with the client address. On Envoy Gateway the proxy's access log has a line for
every request, with the client address and the service's reason for a refusal.

<details><summary>Details: Kong's reasons and the service's reasons</summary>

| Kong plugin and reason | Service mode and reason | Alert of the service chart |
| --- | --- | --- |
| JWT, `disallowed_issuer` | `jwt`, `disallowed_issuer` | `ExtAuthzJwtDisallowedIssuer` |
| JWT, `unexpected_algorithm` | `jwt`, `unexpected_algorithm` | `ExtAuthzJwtUnexpectedAlgorithm` |
| JWT, `malformed_jwt` | `jwt`, `malformed_token` | `ExtAuthzJwtMalformedToken` |
| JWT, `multiple_tokens` | `jwt`, `multiple_credentials` | `ExtAuthzJwtMultipleCredentials` |
| JWT, `claims_validation_failed`, `token_expired` | `jwt`, `invalid_claims` | `ExtAuthzJwtInvalidClaims`, off by default as on Kong |
| JWT, `max_expiration_exceeded` | none: the service sets no upper bound on a token's lifetime | none |
| JWT or API key, `unrecognizable_token_type` | `missing_credential`: a credential of another scheme is ignored | none, the reason also counts requests without any credential |
| API key, `api_key_validation_failed` | `api_key`, `api_key_rejected` | `ExtAuthzApiKeyRejected` |
| API key, `multiple_tokens` | `api_key`, `multiple_credentials` | `ExtAuthzApiKeyMultipleCredentials` |
| API key, `missing_required_headers` | `api_key`, `missing_required_headers` | `ExtAuthzApiKeyMissingHeaders` |

The service also counts reasons Kong has no counter for, such as `invalid_signature`, `unknown_key` and
`key_set_unavailable`. The [authorization service behaviour](../../reference/authorization-service-behaviour.md#metrics)
lists the metrics.

</details>

## Measured differences

Every number comes from the results files of the two modules, taken on one laptop in a kind cluster; they show the
order of magnitude, not production figures ([evidence](../../reference/evidence.md)). Kong's rows were taken on a
NodePort ingress, not the one the sandbox uses.

| Test | Kong | Envoy Gateway with the service |
| --- | --- | --- |
| T-10 idle WebSocket | closed after 60 s, Kong's default read timeout | open beyond 15 minutes on a route with a longer `streamIdleTimeout`; closed after 60 s on any other |
| T-41 latency of the JWT check, p50 / p99 | +0.18 ms / +0.25 ms | +0.80 ms / +1.93 ms against a route that skipped the service; +0.11 ms / -0.07 ms against a public `Check` |
| T-42 header of 140 KiB | 400 | 431 |
| T-47 restart of the authorization under load | not applicable: the plugins run inside the gateway | no failed request in a rolling restart or a deleted pod |

The extra latency is the price of the separate service: a gRPC round trip per request instead of a plugin call in the
same process. The failure modes it adds, a service that is down or slow, are on [failure paths](failure-paths.md).

The sandbox found differences in header and path handling of the current gateway; they are tracked separately and listed
in the repository's e2e findings.

## What the sandbox measured on Envoy Gateway

| Test | Result |
| --- | --- |
| T-05 spoofed identity headers | pass: removed before routing or replaced by the service, which also removes `x-user-id` and `x-company-id` on public routes |
| T-24 client address | pass: the client's `X-Forwarded-For` and `X-Real-IP` are removed |
| T-28 dependency black-holed | pass: refused after the service's 2 s dependency timeout, 401 for the API key validator and 403 for the key set |
| T-43 header and path tricks | known finding: 2 forms of the blocked path served with a valid token; no header spelling reaches the backend |
| T-22 `Upgrade` on a frontend route | refused with 403 by the route's BackendTrafficPolicy, before any filter; not measured on this branch yet |

## Where this lives

- Envoy Gateway: the module's [test results](../../../dev/sandbox/gateways/envoy-gateway/BASELINE.md) and the
  [gateway chart](../../../charts/envoy-gateway-extensions/README.md).
- Both: the [evidence](../../reference/evidence.md) page and the [test catalogue](../../../test/e2e/README.md).
