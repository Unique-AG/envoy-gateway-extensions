# Put your route behind the gateway

Make your service reachable through the gateway in three steps: pick a mode, annotate your HTTPRoute, test it with
`curl`. The gateway checks every request of the route in the mode you pick. A last section says what your backend
receives.

## 1. Pick a mode

A [mode](../reference/glossary.md#mode) says how the gateway treats the requests of one route.

| Mode | The gateway | Choose it when |
| --- | --- | --- |
| `jwt` (the default) | needs one valid token from the identity provider | your clients are people or services with a token |
| `api-key` | needs an API key that the API key validator accepts | your callers are other services or integrations |
| `public` | lets every request through, without identity headers | the route must work without credentials |
| `blocked` | refuses every request that matches the route with 403 | the route's own paths must not be reachable through the gateway |

A route without the annotation is in `jwt` mode. You only annotate to leave the default. A browser that opens a
WebSocket trades its token for a [ticket](../concepts/request-flows/websocket-ticket.md).

> [!WARNING]
> **`blocked` is not a guarantee that a path is unreachable.** It refuses a request only when the request matches your
> route. A path with a matrix parameter (`;x=1`) or a percent-encoded character (`%23`) may not match. It then falls to
> the gateway's JWT catch-all route, and a valid token reaches your backend. If a path must never be served, make the
> backend refuse it as well. See [public and blocked routes](../concepts/request-flows/public-and-blocked.md).

## 2. Annotate the HTTPRoute

Set the annotation `gateway.envoyproxy.io/unique-auth` on your own HTTPRoute. Keep the prefix: Envoy Gateway passes
only annotations with it to the service.

```yaml
apiVersion: gateway.networking.k8s.io/v1
kind: HTTPRoute
metadata:
  name: my-service
  namespace: apps
  annotations:
    gateway.envoyproxy.io/unique-auth: api-key
spec:
  parentRefs:
    - name: gateway
      namespace: gateway-system
  hostnames:
    - gateway.example.com
  rules:
    - matches:
        - path:
            type: PathPrefix
            value: /my-service
      backendRefs:
        - name: my-service
          port: 8080
```

The gateway team gives you the parent Gateway, its namespace and the hostname. The values are lower case: `jwt`,
`api-key`, `public` or `blocked`.

- Any other value, a typo included, is refused with 403. It never falls back to another mode.
- A change takes effect once Envoy Gateway has pushed the route again. Nothing restarts.

> [!WARNING]
> Do not attach a SecurityPolicy of your own to the route. It replaces the gateway's policy for that route, and the
> authorization service then never checks it.

## 3. Test it

Replace the host and the path with yours. Every refusal is JSON and is not cached. The examples show the status and
the body. The [end-to-end tests](../../test/e2e/README.md) check each answer.

### `jwt`

```sh
curl -i https://gateway.example.com/my-service/items \
  -H "Authorization: Bearer $TOKEN"
```

The backend's answer comes back. The client gets `401` and `{"message":"Unauthorized"}`:

- without a token
- with a token that is expired
- with a token signed by the wrong key
- with a token for another audience

When the identity provider cannot be reached and the token's key is new, the client gets `403` and
`{"message":"Forbidden"}` ([JWT mode](../concepts/request-flows/jwt.md)).

### `api-key`

```sh
curl -i https://gateway.example.com/my-service/items \
  -H "Authorization: Bearer $API_KEY" -H "x-app-id: my-app" -H "x-company-id: my-company"
```

The backend's answer comes back. The key can also be sent in the `apiKey` query parameter. The gateway removes it
before the request reaches your backend. The client gets `401` and `{"message":"Unauthorized"}`:

- without a key
- with two different keys
- without `x-app-id` or `x-company-id`
- with a key the validator rejects

When the validator is down or too slow, the client gets `403` and `{"message":"Forbidden"}`
([API-key mode](../concepts/request-flows/api-key.md)).

### `public`

```sh
curl -i https://gateway.example.com/my-service/status
```

The backend's answer comes back, with or without a token. The backend receives no identity headers
([public and blocked routes](../concepts/request-flows/public-and-blocked.md)).

### `blocked`

```sh
curl -i https://gateway.example.com/my-service/internal
```

The client gets `403` and `{"message":"Forbidden"}`, with or without a credential. The backend is not reached.

This holds for paths that match the route. A path with a matrix parameter or a percent-encoded character may not match
it (see the warning in [1. Pick a mode](#1-pick-a-mode)).

### A mode that is refused

A typo in the annotation answers `403` and `{"message":"Forbidden"}`, like a blocked route. The answer does not say
why. The gateway team sees the reason in the service's metrics and debug log.

## What your backend receives

On a `jwt` or `api-key` route the backend gets the identity of the caller as headers:

- `x-user-id`
- `x-company-id`
- `x-company-name`
- `x-company-domain`
- `x-user-roles`

- On an API-key route only `x-company-id`, `x-user-id` (if the client sent one) and `x-user-roles` are set.
- A copy a client sends is removed or replaced, so the backend can trust these headers.
- On a `public` route the backend gets none of them.

[Header trust](../concepts/request-flows/header-trust.md) says where each header comes from.
