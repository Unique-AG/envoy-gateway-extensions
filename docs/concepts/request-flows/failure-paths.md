# Failure paths

Every part a decision depends on can fail: the authorization service itself, the API key validator, the identity
provider's key set and the ticket store. The design rule is the same for each: a request the service cannot decide is
refused and never reaches the backend. Only a JWT whose key is already cached still passes while the key-set endpoint
is down.

> [!TIP]
> **In short**
>
> - For operators, and for application teams who want to know what their clients see when a part of the gateway fails.
> - A request the service cannot decide is refused and never reaches the backend; nothing is let through unchecked.
> - A client sees 503 when the service cannot be reached or is too slow, 403 when the API key validator or the identity
>   provider's key set cannot be reached, and 503 `{"message":"Service Unavailable"}` when the ticket store is down.

The proxy's side is fixed in the [values of the gateway chart](../../../charts/envoy-gateway-extensions/values.yaml):

```yaml
extAuth:
  timeout: 3s
  # Answered to the client when the service cannot be reached or does not answer: never a pass-through.
  failOpen: false
  statusOnError: 503
```

`failOpen: false` is the only value the chart's schema accepts. A Check that fails before it reaches the service
(`connect-failure`, `refused-stream`, `reset-before-request`) is retried once, never a Check the service has
seen, so a ticket redeem is not replayed; `extAuth.timeout` bounds the attempts together. An active gRPC
health check every 2 s and a passive one (2 consecutive local-origin failures eject an endpoint for 10 s, at most 50 %
of them) keep the proxy away from a stopping or broken replica.

On the service's side, `timeouts.dependency` (2 s by default, at most 5 s) bounds each key-set and ticket-store call
and the whole JWT-mode `Check`; `apiKey.timeout` (default `timeouts.dependency`, at most 5 s) bounds the validator call
and the whole API-key `Check`. The chart refuses to render unless `extAuth.timeout` is longer than both, so a slow
dependency is answered by the service with its own refusal before the proxy gives up.

![Sequences of five failures: service unreachable, service too slow, a dependency down, the ticket store down, and the key set down with the key cached](img/failure-paths.svg)

<details>
<summary>The five failures step by step</summary>

1. A client sends a request with a credential while no replica of the service can be reached.
2. The proxy's `Check` fails to connect; it is retried once, and fails again.
3. The proxy answers `statusOnError`, 503, itself.
4. A client sends a request while the service is up but does not answer in time.
5. The proxy sends the `Check`.
6. No answer arrives within `extAuth.timeout`, 3 s.
7. The proxy answers 503 after 3 s. Since the service bounds its own work by its dependency timeouts, this means the
   service is not getting to the request at all (starved, paused, or the network to it is broken).
8. A client sends an API-key request, or a JWT whose key the service has not cached.
9. The proxy sends the `Check`.
10. The API key validator or the key-set endpoint refuses the connection, answers an error, or does not answer within
    the dependency timeout, 2 s by default.
11. The service answers 403 with `{"message":"Forbidden"}`: an outage looks like a refusal to the client, so it cannot
    tell the two apart and retry into the outage.
12. The proxy passes that answer to the client.
13. A client asks for a ticket, or opens a WebSocket with `?ticket=`, while the ticket store fails.
14. The proxy sends the `Check`.
15. The `SET` of the mint or the `GETDEL` of the redeem fails or takes longer than `timeouts.dependency`.
16. The service answers 503 with `{"message":"Service Unavailable"}`, the only dependency outage that is not a 403,
    because a browser retries the WebSocket ticket flow on its own.
17. The proxy passes that answer to the client.
18. A client sends a JWT signed with a key the service has cached, while the key-set endpoint is down.
19. The proxy sends the `Check`.
20. The service fetches the key set only when the cached one is older than an hour, or when a token names a key it
    does not have; then at most once per `jwt.refetchGrace` (10 s). A failed fetch keeps the cached keys.
21. The service answers OK with the identity headers.
22. The request reaches the backend as in the [JWT mode](jwt.md).

</details>

## Outcomes

| Failure | Status the client gets | Backend reached | Signal |
| --- | --- | --- | --- |
| Service unreachable: every replica stopped or no endpoint | 503 from the proxy (`statusOnError`), at once, on every route, public ones included | no | none from the service, which never sees the request; the proxy's 5xx to clients rise (dashboard panel Status codes to clients) |
| Service slower than `extAuth.timeout` | 503 from the proxy after 3 s, empty body | no | the proxy's 5xx to clients; the service's `ext_authz_check_duration_seconds` if it is the one that is slow |
| API key validator stopped, or answering 408, 429, 5xx or a redirect | 403 `{"message":"Forbidden"}`, at once | no | `ext_authz_decisions_total{mode="api_key",outcome="unavailable"}`, `ext_authz_denials_total{reason="api_key_validator_unavailable"}`, `ext_authz_dependency_errors_total{dependency="api_key_validator"}`, warning "API key validator unavailable" |
| API key validator not answering | 403 after `apiKey.timeout` (2 s) | no | as above |
| Ticket store down, mint or redeem | 503 `{"message":"Service Unavailable"}`, at once or after `timeouts.dependency` (2 s) | no | `outcome="unavailable"`, `reason="ticket_store_unavailable"`, `dependency="ticket_store"`, warning "ticket mint failed" or "ticket redeem failed" |
| Ticket store down, any other request | unaffected: only tickets use the store | as usual | none |
| Key-set endpoint down, no key set cached yet (a fresh replica) | 403 `{"message":"Forbidden"}`, at once or after `timeouts.dependency` (2 s) | no | `mode="jwt"`, `outcome="unavailable"`, `reason="key_set_unavailable"`, `dependency="key_set"`, warning "key set unavailable" |
| Key-set endpoint down, the token's key cached | the backend's answer; a request that waits on a refetch can take up to `timeouts.dependency` longer | yes | the dependency counter and the warning once per failed fetch; the request counts as `outcome="allowed"` |
| Key-set endpoint down, a key that is not cached | 403 `{"message":"Forbidden"}` | no | as for no key set |

Each refusal of the service carries `content-type: application/json` and `cache-control: no-store`. Each dependency
error counts once per refused request, not once per outage. The proxy's own 503 has an empty body: measured in the
sandbox when `extAuth.timeout` still equalled the dependency timeout, and a black-holed dependency got the proxy's 503
instead of the service's 403 ([Envoy Gateway test results, notes](../../../dev/sandbox/gateways/envoy-gateway/BASELINE.md#notes)); the chart
check above came from that.

## Measured in the sandbox

- A stopped identity provider or API key validator is refused with 403 within 20 ms; a black-holed one with 403 after
  the service's 2 s dependency timeout (T-28 in the
  [Envoy Gateway test results](../../../dev/sandbox/gateways/envoy-gateway/BASELINE.md)).
- With one Redis primary paused, 10 of 24 mints answered 503 after 2 s and the other 14 answered 200
  ([evidence](../../reference/evidence.md#questions-the-sandbox-answers)).
- A rolling restart of the service, and a deleted pod, under 20 JWT and 20 API-key requests a second failed no request
  (T-47).

> [!NOTE]
> **Open observation: some 500s.** Force-deleting both pods at once gave 10 failed requests per mode within 550 ms: 9
> answered 500 and 1 answered 503. The 503 is `statusOnError`; the 500s are not explained by the chart's settings, so
> a client can see a 500 for a moment when every replica of the service disappears at once.

<details>
<summary>Where this lives in the code</summary>

- The proxy's side: `egx.checkTimeouts` in
  [`_helpers.tpl`](../../../charts/envoy-gateway-extensions/templates/_helpers.tpl); `extAuth.timeout`, `failOpen`,
  `statusOnError` and `backendSettings` in [`values.yaml`](../../../charts/envoy-gateway-extensions/values.yaml); the
  schema in [`values.schema.json`](../../../charts/envoy-gateway-extensions/values.schema.json); the panels named above in
  the chart's [dashboard](../../../charts/envoy-gateway-extensions/dashboards/envoy-gateway-ext-authz.json).
- The service's bounds: `Check` in [`server.go`](../../../services/envoy-gateway-ext-authz/internal/authz/server.go);
  `timeouts.dependency` and `apiKey.timeout` in [`config.go`](../../../services/envoy-gateway-ext-authz/internal/config/config.go).
- The refusals: `Forbidden` and `Unavailable` in
  [`response.go`](../../../services/envoy-gateway-ext-authz/internal/authz/response.go); the key set in
  [`jwks.go`](../../../services/envoy-gateway-ext-authz/internal/authz/jwt/jwks.go); the ticket store and key-set errors
  in [`jwt.go`](../../../services/envoy-gateway-ext-authz/internal/authz/jwt/jwt.go); the validator in
  [`apikey.go`](../../../services/envoy-gateway-ext-authz/internal/authz/apikey/apikey.go) and
  [`client.go`](../../../services/envoy-gateway-ext-authz/internal/authz/apikey/client.go).
- Unit tests: `TestTicketStoreDown` and `TestKeySetDown` in
  [`jwt_test.go`](../../../services/envoy-gateway-ext-authz/internal/authz/jwt/jwt_test.go); `TestOutages` and
  `TestMaxKeyAge` in [`jwks_test.go`](../../../services/envoy-gateway-ext-authz/internal/authz/jwt/jwks_test.go);
  `TestAPIKeyOutages` in [`apikey_test.go`](../../../services/envoy-gateway-ext-authz/internal/authz/apikey/apikey_test.go);
  `TestRedisStoreDown` in [`redis_test.go`](../../../services/envoy-gateway-ext-authz/internal/authz/jwt/wsticket/redis_test.go).
- Through a real Envoy: the validator answering 503, the service stopped and the service slower than the timeout in
  [`envoy_test.go`](../../../services/envoy-gateway-ext-authz/test/envoy/envoy_test.go).
- Through the sandbox: T-28 in [`dependencies_test.go`](../../../test/e2e/nodelevel/dependencies_test.go) and T-47 in
  [`authz_test.go`](../../../test/e2e/nodelevel/authz_test.go). No test of the suite stops the ticket store.

</details>
