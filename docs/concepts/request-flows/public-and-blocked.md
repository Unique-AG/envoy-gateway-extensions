# Public and blocked routes

A `public` route needs no login. A `blocked` route refuses every request. The proxy still asks the authorization
service about both, like on every other route.

> [!TIP]
> **In short**
>
> - A public route is let through. Any identity header a client sent is removed first.
> - A blocked route is refused with 403, whatever the client sends.
> - A typo in the mode annotation is also refused with 403. Nothing falls back to a weaker mode.

![Sequence of a public route, allowed by the service without an identity and forwarded with the client's identity headers removed, and of a blocked route, refused 403 by the service](img/public-and-blocked.svg)

## Public routes

The service allows the request without an identity. It removes every identity header, such as `x-user-id`, so a
client cannot fake one. A token the client sends reaches the backend as sent, and is not checked.
[Header trust](header-trust.md) lists the headers.

## Blocked routes

The service answers 403 `{"message":"Forbidden"}`. The backend is not reached.

> [!WARNING]
> **A blocked path has a known gap.** A blocked path with a path parameter (`;x=1`) or an encoded `#` appended does
> not match the block. It falls through to the default JWT route: a valid token then reaches the backend, and no token
> gets 401. This is a known finding of the sandbox, listed in the
> [Envoy Gateway test results](../../../dev/sandbox/gateways/envoy-gateway/BASELINE.md).

## How a route's mode is found

The team sets the annotation `gateway.envoyproxy.io/unique-auth` on its own HTTPRoute. Any route may choose any mode.
[Put your route behind the gateway](../../how-to/put-a-route-behind-the-gateway.md) shows how.

| Annotation | Result |
| --- | --- |
| none | JWT mode |
| `jwt` | JWT mode |
| `api-key`, `public` or `blocked` | that mode |
| anything else: a typo, another case, an empty value | 403 |

A change of the annotation takes effect once Envoy Gateway has pushed the route again.
[Decision 0010](../../decisions/0010-choose-the-auth-mode-by-an-annotation-on-the-teams-httproute.md) records why the
mode is an annotation.

<details><summary>Details</summary>

- A typo counts as `invalid_route_mode` in the service's denial metric. Route metadata in an unexpected shape counts as
  `invalid_route_metadata`.
- A request with no Envoy Gateway metadata at all is in JWT mode.
- A SecurityPolicy that targets one route replaces the Gateway's. The service then does not check that route at all.
  Envoy Gateway shows this in the `Overridden` condition of the Gateway's policy.
- A CORS preflight is answered by the proxy on every route, before the service is asked.
- The trust boundary of the annotation is described in the gateway chart's
  [Annotate your HTTPRoute](../../../charts/envoy-gateway-extensions/README.md#annotate-your-httproute).

</details>
