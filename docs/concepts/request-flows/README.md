# Request flows

How a request travels from a client through the gateway to a backend. Each step can add or remove headers, and each
can refuse the request.

> [!TIP]
> **In short**
>
> - The proxy removes headers a client could fake.
> - Then it asks the authorization service about the request: a [Check](../../reference/glossary.md#check).
> - The service lets the request go on with a verified identity, or answers the client itself.
> - A client sees 401 for a missing or refused credential or an API key validator outage, 403 for a blocked route or
>   a key-set outage, and 503 when the service or the ticket store cannot be reached.

To put your route behind the gateway, follow [Put your route behind the gateway](../../how-to/put-a-route-behind-the-gateway.md).
Why the service decides and the gateway only attaches is in
[decision 0004](../../decisions/0004-the-service-decides-the-gateway-attaches.md).

![Topology: a client sends HTTPS to the Envoy proxy fleet, which removes spoofable headers, answers CORS, asks the authorization service on port 9001 with the route's metadata, then routes to the backends; the service calls the identity provider key set, the API key validator and the Redis ticket store](img/topology.svg)

## The steps

The numbers match the stages inside the proxy in the diagram.

1. **Remove headers.** The proxy removes headers that only the gateway may set, such as `x-user-roles`. It also
   refuses very large headers with 431. [Header trust](header-trust.md) lists every header.
2. **Answer CORS.** The proxy answers a browser's CORS preflight itself. The preflight never reaches the service or
   the backend.
3. **Decide.** The proxy asks the service about every request, on every route. The service reads the route's
   [mode](../../reference/glossary.md#mode) from an annotation on the route. A route without the annotation is in JWT
   mode. The service then lets the request go on, or answers the client with a status and a body.
4. **Route.** The route picks the backend. A request has no total time limit, but 60 s without a byte in either
   direction end it.

When the service cannot be reached or does not answer in 3 s, the proxy answers 503. It never lets the request through
unchecked. [Failure paths](failure-paths.md) has every case.

<details><summary>Details</summary>

What each Envoy Gateway resource of the [gateway chart](../../../charts/envoy-gateway-extensions/README.md) does:

| Resource | Attached to | Effect on a request |
| --- | --- | --- |
| SecurityPolicy | the Gateway | the Check to the service with the route's metadata, and CORS |
| Annotation `gateway.envoyproxy.io/unique-auth` | the team's HTTPRoute | the mode: `jwt` (or none), `api-key`, `public` or `blocked` |
| ClientTrafficPolicy | the Gateway | header removal, client address handling, header size limit (128 KiB) |
| BackendTrafficPolicy | the Gateway, or one route or rule | no total limit, 60 s without a byte, connect (10 s) and upstream keep-alive (60 s) timeouts |

- If the route metadata arrives in an unexpected shape, the service refuses with 403.
- Every answer carries `Strict-Transport-Security`, also the proxy's own refusals and preflight answers. A browser
  then never falls back to plain HTTP for the host.
- Without allowed origins in the chart, no CORS filter is rendered.
- An allowed origin may send any request header. `Authorization` is named next to the wildcard, because a browser
  never lets `*` cover it. Credentials stay off, and a browser caches the preflight answer for 1 h.
- The service listens on one gRPC port, 9001, for every mode. The
  [authorization service](../../reference/authorization-service.md) page lists all its ports.
- The proxies probe the service's health and take a pod that reports not serving out of rotation.

</details>

## Pages

| Page | What it covers |
| --- | --- |
| [JWT mode](jwt.md) | the default: a bearer token checked against the identity provider's keys |
| [API-key mode](api-key.md) | a key the API key validator vouches for, and the roles it carries |
| [WebSocket tickets](websocket-ticket.md) | trade a token for a single-use ticket to open a WebSocket |
| [Public and blocked routes](public-and-blocked.md) | routes without authentication, routes that refuse everything, how the mode is found |
| [Header trust](header-trust.md) | which headers the proxy removes, which the service sets, what a backend receives |
| [Failure paths](failure-paths.md) | what a client gets when the service or a dependency is down |
