# WebSocket tickets

A browser cannot send an `Authorization` header when it opens a WebSocket. Instead it trades its token for a
[ticket](../../reference/glossary.md#ticket) and puts the ticket in the WebSocket URL. Both steps run on routes in JWT
mode.

> [!TIP]
> **In short**
>
> - The app sends a `POST` with its token to the ticket path and gets a ticket.
> - A ticket works once and expires after 20 seconds by default.
> - The app opens the WebSocket with `?ticket=<ticket>`. The backend sees the identity of the user who got the ticket.
> - A ticket that is unknown, used, expired or sent from another origin gets 401. When the ticket store is down, the
>   client gets 503.

## Try it

The ticket path and the WebSocket paths are set per deployment. The sandbox uses `/auth/ticket` and
`/browser-bridge/ws`.

Get a ticket:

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

Open the WebSocket within `expires_in` seconds:

```sh
curl -i -N "https://gateway.example.com/browser-bridge/ws?ticket=$TICKET" \
  -H "Origin: https://app.example.com" -H "Connection: Upgrade" -H "Upgrade: websocket" \
  -H "Sec-WebSocket-Version: 13" -H "Sec-WebSocket-Key: $(openssl rand -base64 16)"
```

The backend answers `101 Switching Protocols`. The proxy forwards the upgrade without the ticket. The same ticket a
second time gets 401.

![Sequence of the WebSocket ticket flow: client, Envoy proxy, authorization service on port 9001, Redis ticket store, backend; mint in seven steps, redeem and upgrade in nine, refusal in two](img/websocket-ticket.svg)

## How it works

1. **Get a ticket.** The service checks the token like any JWT request. It stores a signed record of the user's
   identity in the ticket store, and answers with the ticket itself. No backend is involved.
2. **Open the WebSocket.** The service checks the path, the upgrade and the `Origin`. Then it takes the record out of
   the store in one step, so the ticket works only once.
3. **Forward.** The service sets the identity headers of the user who got the ticket. The proxy forwards the upgrade
   without the ticket.

A request with a `ticket` parameter is decided by the ticket alone, never by a token next to it. A request refused
before the store is asked, for example for a wrong path, leaves the ticket usable.

<details><summary>Details</summary>

- Tickets are on when the service has a ticket store configured. With tickets off, the ticket path and `?ticket=` are
  ordinary JWT requests.
- A `GET` on the ticket path is an ordinary JWT request that goes to the backend.
- The ticket's lifetime is 20 s by default, whole seconds from 5 s to 60 s.
- The store holds a hash of the ticket, never the ticket itself.
- How long an idle WebSocket stays open is set per route, in the route's BackendTrafficPolicy. The ticket's lifetime and the token's
  expiry do not end it.
- A Socket.IO polling start carries the ticket without an upgrade. It gets 401, and the same ticket still opens the
  upgrade afterwards.
- Another gateway that shares the store, the key prefix and the record secret can redeem the same tickets.
- The settings, the record and the store topologies are in the service's
  [WebSocket tickets](../../reference/authorization-service-behaviour.md#websocket-tickets) section.

</details>

## Refused requests

A refused request never reaches the backend.

| Outcome | Status | Reason label |
| --- | --- | --- |
| Get a ticket without a token, or with a refused token | 401 | as in [JWT mode](jwt.md#refused-requests) |
| Get a ticket for a token without a company ID | 401 | `ticket_invalid_identity` |
| Ticket unknown, already used, or past its lifetime | 401 | `ticket_unknown` or `ticket_expired` |
| Ticket record forged or malformed | 401 | `ticket_forged` or `ticket_invalid_identity` |
| `Origin` missing, repeated or not allowed | 401 | `ticket_origin_rejected` |
| Not a WebSocket upgrade | 401 | `ticket_not_upgrade` |
| Not a WebSocket path | 401 | `ticket_unexpected_path` |
| Two `ticket` values | 401 | `multiple_credentials` |
| Ticket store down | 503 | `ticket_store_unavailable` |

A 401 body is `{"message":"Unauthorized"}`. The 503 body is `{"message":"Service Unavailable"}`. The ticket store is
the only dependency whose outage answers 503, because a browser retries the ticket flow on its own.
