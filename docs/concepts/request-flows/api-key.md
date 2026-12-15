# API-key mode

A route enters this mode with the annotation `gateway.envoyproxy.io/unique-auth: api-key` on its HTTPRoute, in a
namespace the service's `routes.allowedModes` grants `api-key`; the service reads the annotation from the route
metadata of each `Check` ([public and blocked routes](public-and-blocked.md#how-a-routes-mode-is-found)). The service
does not judge the key itself: the API key validator does, and also answers the key's roles. The
configuration keys named below are in the service's
[configuration reference](../../../services/envoy-gateway-ext-authz/README.md#configuration).

![Sequence of an API-key request: client, Envoy proxy, authorization service on port 9001, API key validator, backend; an allowed request in ten steps and a refusal in two](img/api-key.svg)

1. The client sends the key as `Authorization: Bearer <key>` or in the `apiKey` query parameter, with `x-app-id`,
   `x-company-id` and, optionally, `x-user-id`.
2. The proxy removes the spoofable headers before routing. `x-user-id` and `x-company-id` are not among them: they are
   inputs of the key check, so the early removal must leave them
   ([overview, hop 1](README.md#the-hops)).
3. The proxy sends a `Check` with the route's metadata to port 9001; the service finds `api-key` in the route's
   annotations and that the route's namespace is granted it.
4. The service collects the distinct keys of the header and the query: none or two different ones are refused, the same
   key twice counts once. The request must carry exactly one `x-app-id`, exactly one `x-company-id` and at most one
   `x-user-id`, each non-empty and without a comma.
5. The service calls the validator:
   `GET <apiKey.validatorUrl>/api-keys/validate?company-id=…&app-id=…&api-key=…[&user-id=…]` with
   `Accept: application/json`, and `Authorization: Bearer <token>` when `ENVOY_GATEWAY_EXT_AUTHZ_API_KEY_VALIDATOR_TOKEN`
   is set. The call ends after `apiKey.timeout` (the value of `timeouts.dependency`, 2s, unless set) and follows no
   redirect, so the key never travels to another host.
6. A 200 accepts the key. Its `roles` field becomes `x-user-roles`: a string as it is, an array of non-empty strings
   without commas joined with commas. A missing, `null` or empty value, or any other shape, sets no roles header; the
   other shapes are logged as a warning.
7. The service answers OK: it sets `x-company-id` and, when the client sent one, `x-user-id` to the values the
   validator accepted, sets `x-user-roles` from the answer, and removes `x-company-name`, `x-company-domain`,
   `x-service-id` and every identity header it does not set.
8. The proxy forwards the request.
9. The backend answers.
10. The proxy passes the answer back to the client.
11. A refused request is answered by the service and never reaches the backend: 401 with
    `{"message":"Unauthorized"}` for a missing or refused credential, 403 with `{"message":"Forbidden"}` when the
    validator cannot decide.
12. The proxy passes that answer to the client.

**What the backend receives besides the identity.** The credential itself is forwarded unchanged today: the service
removes neither the `Authorization` header nor the `apiKey` query parameter, and `x-app-id` reaches the backend as the
client sent it. The only query parameter the service ever removes is `ticket`, after a WebSocket ticket redeem in the
JWT mode. This is a known and documented choice, not an oversight: the suite logs whether the backend saw the key
(T-11, T-12) because the contract does not decide yet whether a backend may receive it, and the Envoy-in-the-loop test
asserts that the backend gets `?apiKey=` as sent.

| Outcome | Status and body | Headers at the backend | Backend reached |
| --- | --- | --- | --- |
| Validator answers 200 with roles | the backend's answer | `x-company-id`, `x-user-id` when sent, `x-user-roles`; `Authorization` or `?apiKey=` and `x-app-id` unchanged | yes |
| Validator answers 200 without roles, or roles of another shape | the backend's answer | as above, without `x-user-roles`; a client copy of it is removed | yes |
| No key | 401 `{"message":"Unauthorized"}`, reason `missing_credential` | | no |
| Two different keys | 401, `multiple_credentials` | | no |
| `x-app-id` or `x-company-id` missing or repeated, `x-user-id` empty or repeated | 401, `missing_required_headers` | | no |
| Validator answers a 4xx other than 408 and 429 (unknown, revoked, another company's key) | 401, `api_key_rejected` | | no |
| Validator answers 408, 429, 5xx or a redirect, times out after `apiKey.timeout`, or cannot be reached | 403 `{"message":"Forbidden"}`, `api_key_validator_unavailable` | | no |

Every refusal carries `content-type: application/json` and `cache-control: no-store` and never names the reason or
echoes the key. An outage answers 403 rather than 503, so that a client cannot tell it from a refusal and retry into it;
each one also counts in `ext_authz_dependency_errors_total{dependency="api_key_validator"}` and logs a warning
([failure paths](failure-paths.md) has the timing).

## Where this lives in the code

- The choice of the mode: the routing in
  [`routemode.go`](../../../services/envoy-gateway-ext-authz/internal/authz/routemode/routemode.go) and the grants in
  `extAuthz.config.routes.allowedModes` of the umbrella chart; the early removal
  that keeps `x-user-id` and `x-company-id` in [`values.yaml`](../../../charts/envoy-gateway-extensions/values.yaml)
  (`clientTraffic.removeRequestHeaders`).
- The decision: [`apikey.go`](../../../services/envoy-gateway-ext-authz/internal/authz/apikey/apikey.go) (credentials,
  required headers, headers set), [`client.go`](../../../services/envoy-gateway-ext-authz/internal/authz/apikey/client.go)
  (the validator call, the status mapping, the roles) and
  [`response.go`](../../../services/envoy-gateway-ext-authz/internal/authz/response.go) (what is removed).
- Unit tests: `TestAPIKeyMode` and `TestAPIKeyOutages` in
  [`apikey_test.go`](../../../services/envoy-gateway-ext-authz/internal/authz/apikey/apikey_test.go); `TestValidateOutages`
  and `TestFormatRoles` in [`client_test.go`](../../../services/envoy-gateway-ext-authz/internal/authz/apikey/client_test.go).
- Through a real Envoy: the key from the header and the query, `?apiKey=` at the backend, spoofed headers, two keys and
  a validator answering 503 in [`envoy_test.go`](../../../services/envoy-gateway-ext-authz/test/envoy/envoy_test.go).
- Through the sandbox: T-11 to T-13 in [`apikey_test.go`](../../../test/e2e/apikey/apikey_test.go), the spoofed headers of
  T-04 and T-05 in [`jwt_test.go`](../../../test/e2e/jwt/jwt_test.go), the validator outages of T-28 in
  [`dependencies_test.go`](../../../test/e2e/nodelevel/dependencies_test.go).
