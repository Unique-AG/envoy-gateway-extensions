# Put your route behind the gateway

For application teams that want a service reachable through the gateway. Every route is checked by the gateway's
authorization service; you choose how with one annotation on your HTTPRoute, ask the gateway team to allow it for your
namespace, and test it with `curl`. The sections follow that order.

## 1. Pick a mode

A [mode](../reference/glossary.md#mode) says how the gateway treats the requests of one route.

| Mode | The gateway | Choose it when |
| --- | --- | --- |
| `jwt` (the default) | lets a request through only with one valid bearer token of the identity provider | your clients are people or services that hold a token; browsers that open a WebSocket trade the token for a [ticket](../concepts/request-flows/websocket-ticket.md) |
| `api-key` | lets a request through only when the API key validator accepts its API key, app ID and company ID | your callers authenticate with an API key, for example another service or an integration |
| `public` | lets every request through and removes any identity header the client sent | the route must work without credentials |
| `blocked` | refuses every request with 403 | a path must not be reachable through the gateway at all |

A route without the annotation is in the `jwt` mode, so you only annotate to leave the default.

## 2. Annotate the HTTPRoute

Set the annotation `gateway.envoyproxy.io/unique-auth` on your own HTTPRoute. The prefix is needed: Envoy Gateway passes
no other annotation to the service.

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

The parent Gateway, its namespace and the hostname are the ones the gateway team gives you. The values, in lower case, are:

- `jwt`
- `api-key`
- `public`
- `blocked`

Any other value, a typo or an empty one included, is refused with 403
and never falls back to another mode. A change of the annotation takes effect as soon as Envoy Gateway has pushed the
route again; nothing is restarted.

> [!WARNING]
> Do not attach a SecurityPolicy of your own to the route. It replaces the gateway's policy for that route, and the
> authorization service then never checks it.

## 3. Get the namespace granted

The `jwt` mode needs nothing. `api-key`, `public` and `blocked` work only in a namespace the gateway team has
[granted](../reference/glossary.md#grant) that mode. The gateway team keeps the grants in the configuration of the
authorization service (`extAuthz.config.routes.allowedModes` in the values of the
[gateway chart](../../charts/envoy-gateway-extensions/README.md#annotate-your-httproute)), for example
`{apps: [api-key, public]}`. Ask them for the mode in your namespace before you annotate; with no grant, the client gets
403 for every request to the route.

## 4. Test it

Replace the host and the path with yours. Every refusal of the gateway has `content-type: application/json` and
`cache-control: no-store`; the examples show the status and the body. The answers come from the authorization
service's code and the [end-to-end tests](../../test/e2e/README.md), which cover each of them.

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

If the identity provider's key set cannot be
reached and the token's key is not known yet, it gets `403` and `{"message":"Forbidden"}`
([JWT mode](../concepts/request-flows/jwt.md)).

### `api-key`

```sh
curl -i https://gateway.example.com/my-service/items \
  -H "Authorization: Bearer $API_KEY" -H "x-app-id: my-app" -H "x-company-id: my-company"
```

The backend's answer comes back. The key can also be sent in the `apiKey` query parameter, which the gateway removes
before the request reaches your backend. The client gets `401` and `{"message":"Unauthorized"}`:

- without a key
- with two different keys
- without `x-app-id` or `x-company-id`
- with a key the validator rejects

When the validator is down
or too slow, it gets `403` and `{"message":"Forbidden"}` ([API-key mode](../concepts/request-flows/api-key.md)).

### `public`

```sh
curl -i https://gateway.example.com/my-service/status
```

The backend's answer comes back, with or without a token. The backend receives no identity headers, whatever the client
sent ([public and blocked routes](../concepts/request-flows/public-and-blocked.md)).

### `blocked`

```sh
curl -i https://gateway.example.com/my-service/internal
```

The client gets `403` and `{"message":"Forbidden"}`, with or without a credential, and the backend is not reached.

### A mode that is refused

A typo in the annotation, or a mode the namespace is not granted, answers `403` and `{"message":"Forbidden"}` like a
blocked route: the response does not say why. The gateway team can see the reason (`invalid_route_mode` or
`mode_not_granted`) in the service's metrics and debug log.

## 5. What your backend receives

On a `jwt` or `api-key` route the backend gets the identity of the caller as headers:

- `x-user-id`
- `x-company-id`
- `x-company-name`
- `x-company-domain`
- `x-user-roles`

On an API-key route these are `x-company-id`, `x-user-id` when the client sent one, and `x-user-roles`. A copy a client
sends is removed or replaced, so the backend can trust them. On a `public` route it gets none of them. Which header comes from where, and what stays unchanged, is in
[Header trust](../concepts/request-flows/header-trust.md).
