# Routes without authentication and blocked routes

Two route modes never call the authorization service. A route labelled `none` has a SecurityPolicy without `extAuth`,
which replaces the Gateway's JWT policy, so the proxy forwards its requests unchecked. A route labelled `blocked` has a
SecurityPolicy whose `authorization.defaultAction` is `Deny`, so the proxy refuses every request itself. Both policies
repeat the CORS block, because a route's policy replaces the Gateway's.

![Sequence of a route labelled none, forwarded to the backend without a Check, and of a route labelled blocked, answered 403 by the proxy](img/no-auth-and-blocked.svg)

1. A client sends a request to a route labelled `none`, with or without a token.
2. The proxy removes the spoofable headers before routing, as on every route (see
   [header trust](header-trust.md)), and applies CORS. The route's policy carries no `extAuth`, so there is no `Check`.
3. The proxy forwards the request. A token, if the client sent one, reaches the backend as sent and is not verified. A
   client's `x-user-id` and `x-company-id` reach the backend too, unless each rule of the HTTPRoute removes them with a
   `RequestHeaderModifier` filter: the early removal leaves them in place because the API-key mode reads them.
4. The backend answers.
5. The proxy passes the answer to the client unchanged.
6. A client sends a request to a route labelled `blocked`, with or without a token.
7. The proxy's authorization filter denies it by default.
8. The proxy answers 403 itself. The body is Envoy's own; no test fixes it, only the status.

## How a route's mode is found

| Source | Where it is set | What the chart renders |
| --- | --- | --- |
| Label `unique-ag.github.io/auth-mode` on the HTTPRoute, value `api-key`, `none` or `blocked` | the application's chart; read only in the namespaces of `extAuth.selectors.namespaces` | one SecurityPolicy per mode and namespace, selecting the labelled HTTPRoutes by `targetSelectors` |
| Lists `extAuth.apiKeyRoutes`, `extAuth.noAuthRoutes`, `extAuth.blockedRoutes` | the umbrella chart's values, for the migration | one SecurityPolicy per entry, naming the HTTPRoutes in `targetRefs` |
| Neither, or a label with any other value | | nothing: the Gateway's SecurityPolicy applies, the JWT mode |

There is no lookup order between the label and the lists. A route policy, from either source, takes precedence over the
Gateway's, which is why a typo in the label fails closed into the JWT mode. A route that is both labelled and listed is
targeted by two SecurityPolicies; Envoy Gateway applies one and marks the other `Conflicted`, and which one wins does not
follow the mechanism. The umbrella chart README records the measurement in
[Choosing the auth mode of a route](../../../charts/envoy-gateway-extensions/README.md#choosing-the-auth-mode-of-a-route);
use one mechanism per route.

## Outcomes

| Route and request | Status and body | Headers at the backend | Backend reached |
| --- | --- | --- | --- |
| `none`, any request | the backend's answer | everything the client sent minus the early removal; `x-user-id` and `x-company-id` only if the route does not remove them | yes |
| `blocked`, with or without a valid token | 403, Envoy's body | | no |
| `blocked`, the path with a path parameter (`;x=1`) or an encoded `#` appended | falls through to the default JWT route: 401 without a token, the backend's answer with a valid one | as on a JWT route | with a valid token |

The last row is the known finding T-43 of the sandbox's Envoy Gateway module: the block route is a path prefix that
matches whole segments, so such a form of the blocked path is not blocked, and a valid token opens it through the JWT
route ([BASELINE](../../../dev/sandbox/gateways/envoy-gateway/BASELINE.md), `e2e.env` of the module). The service sees
neither route, so neither counts in its metrics: the proxy's status codes to clients are the only signal.

## Where this lives in the code

- The policies: [`securitypolicies.yaml`](../../../charts/envoy-gateway-extensions/templates/securitypolicies.yaml) (the
  Gateway's policy, one per list entry, one per mode and namespace for the label) and `egx.modeSpec` in
  [`_helpers.tpl`](../../../charts/envoy-gateway-extensions/templates/_helpers.tpl) (no `extAuth` for `none`,
  `defaultAction: Deny` for `blocked`, CORS for both).
- The values: `extAuth.noAuthRoutes`, `extAuth.blockedRoutes` and `extAuth.selectors` in
  [`values.yaml`](../../../charts/envoy-gateway-extensions/values.yaml).
- Through a real Envoy: "blocked route answers without calling the service" in
  [`envoy_test.go`](../../../services/envoy-gateway-ext-authz/test/envoy/envoy_test.go).
- Through the sandbox: the routes without authentication (T-14), CORS (T-20) and the block list (T-21) in
  [`noauth_test.go`](../../../test/e2e/noauth/noauth_test.go); the path forms of T-43 in
  [`bypass_test.go`](../../../test/e2e/bypass/bypass_test.go).
