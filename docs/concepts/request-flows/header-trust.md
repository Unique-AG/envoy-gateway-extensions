# Header trust

> [!TIP]
> **In short**
>
> - For application teams whose backend reads identity headers such as `x-user-id` or `x-company-id`.
> - The proxy and the authorization service remove every copy of these headers a client sent. The service then sets the
>   ones it vouches for, so a backend can trust them on every route that is not public.
> - A client cannot choose its identity by sending a header: a fake copy is removed or replaced. On an API-key route the
>   client does send `x-user-id` and `x-company-id`, and the validator has to accept them together with the key.

A backend behind the gateway trusts the identity headers it receives:

- `x-user-id`
- `x-company-id`
- `x-company-name`
- `x-company-domain`
- `x-user-roles`
- `x-service-id`, from internal callers

A client can send any of them, so two places make sure that what arrives is vouched for: the proxy removes a fixed list of headers from every request before
routing, and the service, on every route, sets the identity headers it vouches for and removes the rest. A public
route is a decision without an identity: the service removes them all.

![Header trust: the client is left of the trust boundary; the proxy's early removal applies on every route, the service's decision on every route sets the vouched headers on JWT, API-key and ticket routes and removes them all on public routes; a blocked route ends at the service](img/header-trust.svg)

1. Early removal, on every route: the ClientTrafficPolicy on the Gateway removes these headers:
   - `x-company-name`
   - `x-company-domain`
   - `x-user-roles`
   - `x-service-id`
   - `X-Forwarded-For` and `X-Real-IP`, with `clientTraffic.trustedHops: 0`

   It drops any header whose name contains an underscore
   (`withUnderscoresAction: DropHeader`), so `x_user_id` cannot stand in for `x-user-id`. `x-user-id` and
   `x-company-id` stay, because the API-key mode reads them from the client.
2. The service's decision, on the JWT, API-key and ticket-redeem routes: it sets the identity headers of the decision,
   replacing any client value, and removes every identity header it does not set, together with `x-service-id`.
3. On a route annotated `public` the service sets no identity and removes all six:
   - `x-user-id`
   - `x-company-id`
   - `x-company-name`
   - `x-company-domain`
   - `x-user-roles`
   - `x-service-id`

   The last four are already gone before routing; the first two are the reason the public route calls the service at all, because the early removal must keep
   them for the API-key mode. No HTTPRoute needs a filter for them.
4. A route annotated `blocked` is answered 403 by the service; no header reaches a backend.

## What the backend receives

| Header | JWT route | API-key route | WebSocket ticket redeem | Public route |
| --- | --- | --- | --- | --- |
| `x-user-id` | from the token's user ID claim | the client's value, if sent, after the validator accepted it with the key | the minting token's | removed |
| `x-company-id` | from the token's claim; removed if the token has none | the client's value, which the validator accepted with the key | the minting token's | removed |
| `x-company-name`, `x-company-domain` | from the token's claims; removed if absent | removed | the minting token's; removed if absent | removed before routing |
| `x-user-roles` | from the token's roles, sorted, comma-separated; removed if none | the validator's `roles`; removed if absent or of another shape | the minting token's; removed if none | removed before routing |
| `x-service-id` | removed | removed | removed | removed before routing |
| `X-Forwarded-For`, `X-Real-IP` (`trustedHops: 0`) | the client's removed; the backend sees the connection peer's address in `X-Forwarded-For` | same | same | same |
| `Authorization` | unchanged | unchanged | unchanged | unchanged |
| Query parameters | `token` unchanged | `apiKey` removed (kept only with `apiKey.stripQueryKey: false`), the rest unchanged | `ticket` removed, the rest unchanged | unchanged |
| `x-app-id` | unchanged | unchanged | unchanged | unchanged |
| A name with an underscore | dropped | dropped | dropped | dropped |

The service never removes a credential header: any `Authorization` header, and a JWT in the `token` query parameter,
reach the backend as sent. Besides the identity headers it removes two query parameters: `apiKey` on an API-key route
(on by default; `apiKey.stripQueryKey: false` keeps it, see [API-key mode](api-key.md)) and `ticket` after a WebSocket
ticket redeem (see [WebSocket tickets](websocket-ticket.md)). A repeated `x-app-id`, `x-company-id` or `x-user-id` counts as two values, which the API-key mode refuses with
401.

With `trustedHops` above 0, `X-Forwarded-For` and `X-Real-IP` are kept and the client address is read that many entries
from the right of `X-Forwarded-For`; the setting must match the number of proxies in front of the gateway.

<details>
<summary>Measured in the sandbox</summary>

- T-04: a spoofed `x-service-id` is removed before routing on the JWT, API-key, scoped and frontend routes.
- T-05: no client copy of an identity header reaches the backend, on the public scoped and frontend routes of the
  sandbox too, which carry no route filter.
- T-50: on a route switched to `public` at runtime, spoofed identity headers and a valid token give the backend no
  identity at all.
- T-24: a client's `X-Forwarded-For` and `X-Real-IP` are removed; the backend sees the forwarder's address and no
  `X-Real-IP`.
- T-43: the identity headers a client sends in 36 forms on the JWT route and 12 on the API-key route (case, underscores,
  repeats) never reach the backend as written.

The results are in the [Envoy Gateway test results](../../../dev/sandbox/gateways/envoy-gateway/BASELINE.md).

</details>

<details>
<summary>Where this lives in the code</summary>

- The early removal: [`clienttrafficpolicy.yaml`](../../../charts/envoy-gateway-extensions/templates/clienttrafficpolicy.yaml)
  and `clientTraffic` in [`values.yaml`](../../../charts/envoy-gateway-extensions/values.yaml).
- The decision's headers: `vouchedHeaders`, `alwaysRemoved` and `AllowWith` in
  [`response.go`](../../../services/envoy-gateway-ext-authz/internal/authz/response.go); `identityHeaders` and the
  redeem in [`jwt.go`](../../../services/envoy-gateway-ext-authz/internal/authz/jwt/jwt.go); the API-key headers in
  [`apikey.go`](../../../services/envoy-gateway-ext-authz/internal/authz/apikey/apikey.go).
- The public routes' contract: [Contract](../../../charts/envoy-gateway-extensions/README.md#contract) in the umbrella
  chart README, and the removal in `allow` of
  [`authmode.go`](../../../services/envoy-gateway-ext-authz/internal/authz/authmode/authmode.go).
- Through a real Envoy: spoofed headers, the early header mutation and `?apiKey=` at the backend in
  [`envoy_test.go`](../../../services/envoy-gateway-ext-authz/test/envoy/envoy_test.go).
- Through the sandbox: T-04 and T-05 in [`jwt_test.go`](../../../test/e2e/jwt/jwt_test.go), T-24 in
  [`gatewaywide_test.go`](../../../test/e2e/gatewaywide/gatewaywide_test.go), T-43 in
  [`bypass_test.go`](../../../test/e2e/bypass/bypass_test.go).

</details>
