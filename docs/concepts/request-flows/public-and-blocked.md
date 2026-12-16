# Public and blocked routes

Every route calls the authorization service, also a route without authentication and a blocked one: the one
SecurityPolicy on the Gateway sends each request with the metadata of the route it matched, and the service reads the
route's mode from its annotation `gateway.envoyproxy.io/unique-auth`. A `public` route is a `Check` the service allows
after removing every identity header a client could have sent; a `blocked` route is a `Check` it refuses with 403.

> [!TIP]
> **In short**
>
> - For application teams whose route needs no login (`public`) or must stay shut (`blocked`).
> - The gateway still asks the service about these routes. A public route is let through with every identity header a
>   client sent removed; a blocked route is refused whatever the client sends.
> - A client sees 403 on a blocked route, and also when the annotation has a typo or the namespace may not use the mode.
>   A public route has no refusals of its own.

![Sequence of a public route, allowed by the service without an identity and forwarded with the client's identity headers removed, and of a blocked route, refused 403 by the service](img/public-and-blocked.svg)

1. A client sends a request to a route annotated `public`, with or without a token.
2. The proxy removes the spoofable headers before routing, as on every route (see [header trust](header-trust.md)),
   applies CORS, and sends a `Check` with the route's metadata.
3. The service finds `public` in the route's annotations, checks that the route's namespace is granted it, and allows
   the request without an identity. Whatever the client sent, it removes:
   - `x-user-id`
   - `x-company-id`
   - `x-company-name`
   - `x-company-domain`
   - `x-user-roles`
   - `x-service-id`
4. The proxy forwards the request. A token, if the client sent one, reaches the backend as sent and is not verified.
5. The backend answers, and the proxy passes the answer to the client unchanged.
6. A client sends a request to a route annotated `blocked`, with or without a credential.
7. The proxy sends a `Check` with the route's metadata, as for every route.
8. The service refuses it with 403 and `{"message":"Forbidden"}`, reason `route_blocked`; the proxy passes the answer to
   the client, and the backend is not reached.

## How a route's mode is found

| Route metadata in the `Check` | Mode or answer | Reason (`ext_authz_denials_total`) |
| --- | --- | --- |
| no Envoy Gateway metadata at all, or a route without the annotation | the JWT mode | |
| `jwt` | the JWT mode | |
| `api-key`, `public` or `blocked`, granted to the route's namespace | that mode | |
| `api-key`, `public` or `blocked`, not granted to the route's namespace | 403 `{"message":"Forbidden"}` | `mode_not_granted` |
| any other value: a typo, another case, an empty value | 403 `{"message":"Forbidden"}` | `invalid_route_mode` |
| the metadata is there but names more than one route or none, or its fields have another shape | 403 `{"message":"Forbidden"}` | `invalid_route_metadata` |

The annotation is set by the application's chart on its own HTTPRoute; the grants are the service's configuration
`routes.allowedModes`, set by the gateway team in the umbrella chart (`extAuthz.config.routes.allowedModes`). Nothing
falls back to a weaker mode, and a typo is refused instead of silently checked as JWT. A change of the annotation takes
effect once Envoy Gateway has pushed the route again. [Put your route behind the gateway](../../how-to/put-a-route-behind-the-gateway.md) shows how a team annotates its
HTTPRoute, and the gateway chart's [Annotate your HTTPRoute](../../../charts/envoy-gateway-extensions/README.md#annotate-your-httproute)
says what remains the trust boundary; [decision 0010](../../decisions/0010-choose-the-auth-mode-by-an-annotation-on-the-teams-httproute.md)
records why.

A SecurityPolicy that targets a route replaces the Gateway's, so that route is not checked by the service at all.
Envoy Gateway lists it in the condition `Overridden` of the Gateway's policy.

## Outcomes

| Route and request | Status and body | Headers at the backend | Backend reached |
| --- | --- | --- | --- |
| `public`, any request | the backend's answer | everything the client sent minus the early removal and minus `x-user-id` and `x-company-id` | yes |
| `blocked`, with or without a valid credential | 403 `{"message":"Forbidden"}` | | no |
| `blocked`, the path with a path parameter (`;x=1`) or an encoded `#` appended | falls through to the default JWT route: 401 without a token, the backend's answer with a valid one | as on a JWT route | with a valid token |
| a CORS preflight on any route | answered by the proxy from the policy's CORS settings, before the `Check` | | no |
| service down or slower than `extAuth.timeout` | 503, as on every route ([failure paths](failure-paths.md)) | | no |

> [!WARNING]
> **A blocked path has a known gap.** The block route is a path prefix that matches whole segments, so a blocked path
> with a path parameter (`;x=1`) or an encoded `#` appended does not match it and falls through to the default JWT
> route. A client with a valid token then reaches the backend; without a token the answer is 401. This is the known
> finding T-43 of the sandbox's Envoy Gateway module, listed with its reason in the module's `e2e.env` and in the
> [Envoy Gateway test results](../../../dev/sandbox/gateways/envoy-gateway/BASELINE.md).

Both modes count in the service's metrics: `ext_authz_decisions_total{mode="public"}` and `{mode="blocked"}`.

<details>
<summary>Where this lives in the code</summary>

- The policy: [`securitypolicies.yaml`](../../../charts/envoy-gateway-extensions/templates/securitypolicies.yaml)
  (`includeRouteMetadata`, one CORS block) and the grants in
  [`values.yaml`](../../../charts/envoy-gateway-extensions/values.yaml) (`extAuthz.config.routes.allowedModes`).
- The routing: [`authmode.go`](../../../services/envoy-gateway-ext-authz/internal/authz/authmode/authmode.go), with
  its unit and fuzz tests next to it.
- Through a real Envoy: the public, blocked, misspelt and ungranted routes in
  [`envoy_test.go`](../../../services/envoy-gateway-ext-authz/test/envoy/envoy_test.go).
- Through the sandbox: the routes without authentication (T-14), CORS (T-20) and the block list (T-21) in
  [`noauth_test.go`](../../../test/e2e/noauth/noauth_test.go); a mode changed at runtime, a misspelt mode and a missing
  grant (T-50 to T-52) in [`authmode_test.go`](../../../test/e2e/authmode/authmode_test.go); the path forms of T-43 in
  [`bypass_test.go`](../../../test/e2e/bypass/bypass_test.go).

</details>
