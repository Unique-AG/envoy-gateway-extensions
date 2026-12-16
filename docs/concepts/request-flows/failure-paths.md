# Failure paths

A request is checked by the authorization service, which may ask other parts: the API key validator, the identity
provider's key set or the ticket store. Any of them can fail. When the service cannot decide, the request is refused.
It never reaches the backend unchecked.

> [!TIP]
> **In short**
>
> - A request the service cannot decide is refused. Nothing is let through unchecked.
> - The service down or too slow: the client gets 503 from the proxy.
> - The API key validator down: the client gets 401, like a rejected key.
> - The key set down: the client gets 403.
> - The ticket store down: ticket requests get 503; all other requests work as usual.

![Sequences of five failures: service unreachable, service too slow, a dependency down, the ticket store down, and the key set down with the key cached](img/failure-paths.svg)

## What the client gets

| Failure | Client gets | Backend reached |
| --- | --- | --- |
| Service unreachable | 503 from the proxy, at once, on every route | no |
| Service too slow | 503 from the proxy after 3 s | no |
| API key validator down or answering a 5xx | 401 `{"message":"Unauthorized"}`, at once or after 2 s | no |
| Key set down, and the token's key not cached | 403 `{"message":"Forbidden"}`, at once or after 2 s | no |
| Key set down, and the token's key cached | the backend's answer | yes |
| Ticket store down, ticket mint or redeem | 503 `{"message":"Service Unavailable"}` | no |
| Ticket store down, any other request | the backend's answer | yes |

Why each row looks the way it does:

- **Service unreachable.** The proxy cannot ask anyone, so it answers 503 itself. Public routes fail too, because
  every request is checked. The chart allows no setting that lets requests through instead.
- **Service too slow.** The proxy waits 3 s, then answers 503. The service gives up on a slow dependency sooner, so this
  means the service itself is stuck.
- **API key validator down.** The service answers 401, the same as for a rejected key. A client cannot tell the outage
  from a refusal, so it does not retry into it.
- **Key set down.** The service answers 403, the same as for a token with an unexpected algorithm. A bad token gets
  401.
- **Key cached.** The service keeps the keys it already has when a fetch fails. Tokens signed with those keys still
  pass.
- **Ticket store down.** This is the one outage answered with 503, because a browser retries the WebSocket ticket flow
  on its own. Only tickets use the store.

Each refusal of the service is JSON and is not cached. The proxy's own 503 has an empty body.

<details><summary>Details</summary>

The timeouts, set in the gateway chart and the service configuration:

| Setting | Default | Bounds |
| --- | --- | --- |
| `extAuth.timeout` (gateway chart) | 3 s | the proxy's wait for the service, retries included |
| `timeouts.dependency` (service) | 2 s, at most 5 s | each key-set and ticket-store call, and a whole JWT check |
| `apiKey.timeout` (service) | `timeouts.dependency`, at most 5 s | the validator call, and a whole API-key check |

The chart refuses to render unless `extAuth.timeout` is longer than both service timeouts. That way the service
answers with its own refusal before the proxy gives up.

- The proxy retries a check once, only when it never reached the service, so a ticket redeem is never replayed.
- Active and passive health checks keep the proxy away from a stopping or broken replica.
- The key set is fetched again when it is an hour old, or when a token names an unknown key, at most once per 10 s.

The signals, per failure:

| Failure | Signal |
| --- | --- |
| Service unreachable or too slow | the proxy's 5xx to clients (dashboard panel "Status codes to clients"); none from the service |
| API key validator | `ext_authz_denials_total{reason="api_key_validator_unavailable"}`, `ext_authz_dependency_errors_total{dependency="api_key_validator"}`, warning "API key validator unavailable" |
| Key set | `reason="key_set_unavailable"`, `dependency="key_set"`, warning "key set unavailable"; with the key cached, the request counts as allowed |
| Ticket store | `reason="ticket_store_unavailable"`, `dependency="ticket_store"`, warning "ticket mint failed" or "ticket redeem failed" |

Each dependency error counts once per refused request, not once per outage.

</details>

## Measured in the sandbox

- A stopped identity provider or API key validator: refused within 20 ms. One that does not answer: refused after 2 s.
- One ticket store primary paused: 10 of 24 mints answered 503 after 2 s, the other 14 answered 200.
- A rolling restart of the service, or a deleted pod, under load: no request failed.

The [evidence](../../reference/evidence.md) page lists what the sandbox has shown.

> [!NOTE]
> **Open observation.** When both service pods were force-deleted at once, a few requests got 500 for under a second.
> The chart's settings do not explain the 500s.
