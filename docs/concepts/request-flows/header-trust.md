# Header trust

A backend behind the gateway can trust the identity headers it receives. A client cannot set them: the gateway removes
or replaces every copy a client sends.

> [!TIP]
> **In short**
>
> - The proxy and the authorization service remove the identity headers a client sent.
> - The service then sets the ones it vouches for.
> - A backend can trust these headers on every route that is not public.
> - On an API-key route the client sends `x-user-id` and `x-company-id`. The validator must accept them with the key.

The identity headers are:

- `x-user-id`
- `x-company-id`
- `x-company-name`
- `x-company-domain`
- `x-user-roles`
- `x-service-id`, from internal callers

![Header trust: the client is left of the trust boundary; the proxy's early removal applies on every route, the service's decision on every route sets the vouched headers on JWT, API-key and ticket routes and removes them all on public routes; a blocked route ends at the service](img/header-trust.svg)

## Two places remove headers

1. **The proxy, on every request.** It removes `x-company-name`, `x-company-domain`, `x-user-roles`, `x-service-id`,
   `X-Forwarded-For` and `X-Real-IP`. It drops any header whose name has an underscore, so `x_user_id` cannot stand in
   for `x-user-id`. It keeps `x-user-id` and `x-company-id`, because API-key mode reads them from the client.
2. **The service, on every route.** It sets the identity headers of its decision and removes all others. On a public
   route it removes all six.

A blocked route is answered by the service; nothing reaches a backend.

## What the backend receives

| Header | JWT route | API-key route | WebSocket ticket | Public route |
| --- | --- | --- | --- | --- |
| `x-user-id` | from the token | the client's value, accepted by the validator | from the ticket | removed |
| `x-company-id` | from the token | the client's value, accepted by the validator | from the ticket | removed |
| `x-company-name`, `x-company-domain` | from the token | removed | from the ticket | removed |
| `x-user-roles` | from the token | from the validator | from the ticket | removed |
| `x-service-id` | removed | removed | removed | removed |
| `Authorization` | unchanged | unchanged | unchanged | unchanged |
| `x-app-id` | unchanged | unchanged | unchanged | unchanged |
| Query parameters | unchanged | `apiKey` removed | `ticket` removed | unchanged |

A header is removed when its value is missing from the token or the validator's answer.

<details><summary>Details</summary>

- The service never removes a credential. `Authorization` and a token in the `token` query parameter reach the backend
  as sent.
- `apiKey` stays in the query only with `apiKey.stripQueryKey: false` ([API-key mode](api-key.md)).
- A repeated `x-app-id`, `x-company-id` or `x-user-id` counts as two values. API-key mode refuses it with 401.
- The backend sees the connection peer's address in `X-Forwarded-For`, not the client's copy.
- With `clientTraffic.trustedHops` above 0 in the gateway chart, `X-Forwarded-For` and `X-Real-IP` are kept. The client
  address is then read that many entries from the right. Set it to the number of proxies in front of the gateway.
- The sandbox sends spoofed identity headers in dozens of forms (case, underscores, repeats). None reaches a backend as
  written ([Envoy Gateway test results](../../../dev/sandbox/gateways/envoy-gateway/BASELINE.md)).

</details>
