# WebSocket tickets

A browser cannot send an `Authorization` header with a WebSocket upgrade, so it trades its token for a short-lived,
single-use ticket and puts that in the upgrade URL. Both steps run in the JWT mode, on routes without the mode
annotation or with `jwt`.

> [!TIP]
> **In short**
>
> - For application teams with a browser app that opens WebSockets through the gateway.
> - The app sends a `POST` with its token to the ticket path and gets a [ticket](../../reference/glossary.md#ticket) that
>   works once and expires after 20 seconds by default. It then opens the WebSocket with `?ticket=<ticket>`.
> - A ticket that is unknown, used, expired or sent from another `Origin` gets 401; when the ticket store is down the
>   client gets 503.

## Try it

The ticket path and the WebSocket paths belong to the deployment; the sandbox uses `/auth/ticket` and
`/browser-bridge/ws`.

```sh
curl -i -X POST https://gateway.example.com/my-service/auth/ticket \
  -H "Authorization: Bearer $TOKEN"
```

```text
# status 200
content-type: application/json
cache-control: no-store

{"ticket":"<ticket>","expires_in":20}
```

Within `expires_in` seconds the browser opens the WebSocket; the proxy forwards the upgrade without the ticket and with the
identity of the user who minted it:

```sh
curl -i -N "https://gateway.example.com/browser-bridge/ws?ticket=$TICKET" \
  -H "Origin: https://app.example.com" -H "Connection: Upgrade" -H "Upgrade: websocket" \
  -H "Sec-WebSocket-Version: 13" -H "Sec-WebSocket-Key: $(openssl rand -base64 16)"
```

The backend answers `101 Switching Protocols`. The same ticket a second time gets
`401` with `{"message":"Unauthorized"}`. Tickets are on when `ticket.redisAddr` or `ticket.redisClusterNodes` is set. The record layout,
the key layout and the store topologies are in the service README's
[WebSocket tickets](../../../services/envoy-gateway-ext-authz/README.md#websocket-tickets); this page follows the
requests. The sandbox values are the mint suffix `/auth/ticket`, the redeem paths `/browser-bridge/ws` and `/speech/ws/`
and the redeem suffix `/graphql`.

![Sequence of the WebSocket ticket flow: client, Envoy proxy, authorization service on port 9001, Redis ticket store, backend; mint in seven steps, redeem and upgrade in nine, refusal in two](img/websocket-ticket.svg)

<details>
<summary>The steps, with the configuration keys and the store commands</summary>

1. Mint: the client sends a `POST` whose path ends in `ticket.mintPathSuffix`, with its token as in the
   [JWT mode](jwt.md). A `GET` on that path is an ordinary JWT request and goes to the backend.
2. The proxy sends the `Check` to port 9001.
3. The service verifies the token exactly as for any JWT request. The `Origin` is not checked here; it is checked when
   the ticket is redeemed.
4. The service creates 32 random bytes, base64url without padding, and stores a record signed with the ticket record
   secret under `<ticket.keyPrefix><hex SHA-256 of the ticket>` with `SET … EX <ticket.ttl> NX`. The store never holds
   the ticket itself.
5. Redis confirms.
6. The service answers the request itself: status 200 with `{"ticket":"<ticket>","expires_in":<ticket.ttl in seconds>}`,
   `content-type: application/json`, `cache-control: no-store`. `ticket.ttl` is 20s unless set, whole seconds from 5s to
   60s.
7. The client gets the answer; no backend is involved, so the mint path needs a route but no backend of its own.
8. Redeem and upgrade: within the lifetime the client opens the WebSocket with a request whose `ticket` query parameter carries the ticket,
   with `Upgrade: websocket`, `Connection: Upgrade` and its `Origin`.
9. The proxy sends the `Check`. A request with a `ticket` parameter is decided by the ticket alone, never by a token next
   to it.
10. The path must equal one of `ticket.redeemPaths` or end in one of `ticket.redeemPathSuffixes`; the request must be a
    WebSocket upgrade; when `ticket.allowedOrigins` is set, its single `Origin` must be one of them; and it must carry
    exactly one ticket. These checks run before the store is asked, so a request refused here leaves the ticket usable.
11. The service takes the record with `GETDEL`, one atomic step, so the ticket works once.
12. Redis returns the record and has deleted it; an unknown, used or expired ticket returns nothing.
13. The service checks the record's MAC, its `exp` and its fields, and takes the identity stored at the mint, so the
    redeem needs no token and no claim names.
14. The service answers OK with the identity headers of the minting user and removes the `ticket` query parameter.
15. The proxy forwards the upgrade to the backend with those headers and without the ticket.
16. The backend answers `101 Switching Protocols` and the connection carries WebSocket frames. How long an idle
    connection stays open is the route's `streamIdleTimeout` (`backendTraffic.routes`), not the ticket's lifetime or the
    token's expiry.
17. A refused redeem or mint is answered by the service, 401 or 503, and never reaches the backend.
18. The proxy passes that answer to the client.

</details>

| Outcome | Status and body | Reason label | Backend reached |
| --- | --- | --- | --- |
| Mint with a valid token | 200 `{"ticket":…,"expires_in":20}`, no-store | outcome `ticket_minted` | no |
| Mint without a token or with a refused token | 401 `{"message":"Unauthorized"}` | as in the JWT mode | no |
| Mint for a token without a company ID | 401 | `ticket_invalid_identity` | no |
| Redeem, first use within the lifetime | 101 from the backend, identity headers of the minting user, no `ticket` in the query | outcome `ticket_redeemed` | yes |
| Replay of a used ticket, unknown ticket, ticket past its lifetime (Redis dropped it) | 401 | `ticket_unknown` | no |
| Record past its `exp` | 401 | `ticket_expired` | no |
| Record with a bad MAC; record with a field of the wrong type or naming a consumer | 401 | `ticket_forged`; `ticket_invalid_identity` | no |
| `Origin` missing, repeated or not in `ticket.allowedOrigins` | 401 | `ticket_origin_rejected` | no |
| Not a WebSocket upgrade on a redeem path | 401 | `ticket_not_upgrade` | no |
| Path that is no redeem path | 401 | `ticket_unexpected_path` | no |
| Two `ticket` values | 401 | `multiple_credentials` | no |
| Ticket store unreachable or failing, on mint or redeem | 503 `{"message":"Service Unavailable"}` | `ticket_store_unavailable` | no |

The ticket store is the only dependency whose outage answers 503 rather than 403, because a browser retries the ticket
flow on its own. Every refusal carries `content-type: application/json` and `cache-control: no-store`. With tickets off,
the mint path and `?ticket=` are ordinary JWT requests that need a token. A Socket.IO polling start, which carries the
ticket without an upgrade, is refused with 401 at the gateway, and the same ticket then still opens the upgrade (T-45).

A ticket minted through another gateway that shares the store, the key prefix and the record secret is redeemed here,
and the other way round (T-39); the sandbox's combined module runs this.

<details>
<summary>Where this lives in the code</summary>

- The decision: `mint` and `redeem` in [`jwt.go`](../../../services/envoy-gateway-ext-authz/internal/authz/jwt/jwt.go),
  the ticket and its record in [`ticket.go`](../../../services/envoy-gateway-ext-authz/internal/authz/jwt/wsticket/ticket.go),
  the store commands in [`redis.go`](../../../services/envoy-gateway-ext-authz/internal/authz/jwt/wsticket/redis.go), the
  defaults and bounds of `ticket.*` in [`config.go`](../../../services/envoy-gateway-ext-authz/internal/config/config.go).
- The sandbox's ticket settings: `_authz_config` in the Envoy Gateway module's
  [`Tiltfile`](../../../dev/sandbox/gateways/envoy-gateway/Tiltfile).
- Unit tests: `TestTickets`, `TestTicketsOff` and `TestTicketStoreDown` in
  [`jwt_test.go`](../../../services/envoy-gateway-ext-authz/internal/authz/jwt/jwt_test.go), and the record tests in
  [`ticket_test.go`](../../../services/envoy-gateway-ext-authz/internal/authz/jwt/wsticket/ticket_test.go).
- Through a real Envoy: mint (200, `expires_in` 20, not forwarded), first redeem (101, the upgrade at the backend without
  the ticket, the identity), second redeem (401), and `GET` on the mint path in
  [`envoy_test.go`](../../../services/envoy-gateway-ext-authz/test/envoy/envoy_test.go).
- Through the sandbox: T-07 to T-10 and T-45 in [`ticket_test.go`](../../../test/e2e/ticket/ticket_test.go), the store
  topologies T-48 and T-49 in [`store_test.go`](../../../test/e2e/ticket/store_test.go), tickets across gateways T-39 in
  [`coexistence_test.go`](../../../test/e2e/coexistence/coexistence_test.go).

</details>
