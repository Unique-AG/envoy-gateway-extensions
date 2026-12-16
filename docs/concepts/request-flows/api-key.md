# API-key mode

A route enters this mode with the annotation `gateway.envoyproxy.io/unique-auth: api-key` on its HTTPRoute, in a
namespace the gateway team has [granted](../../reference/glossary.md#grant) `api-key`. The service does not judge the
key itself: the API key [validator](../../reference/glossary.md#validator) does, and also answers the key's roles.

> [!TIP]
> **In short**
>
> - For application teams whose callers authenticate with an API key, for example another service or an integration.
> - The service sends the key, the app ID and the company ID to the validator. When it accepts, the request goes on
>   with `x-company-id`, `x-user-id` when the client sent one, and `x-user-roles`.
> - A missing, incomplete or rejected key gets 401 `{"message":"Unauthorized"}`; when the validator cannot decide, the
>   client gets 403 `{"message":"Forbidden"}`.

The key can travel in the query, which has one consequence for your backend:

> [!WARNING]
> **The `apiKey` query parameter does not reach the backend.** The service removes it by default
> (`apiKey.stripQueryKey`), so the key stays out of the backend's URL and logs. A backend that reads the key from the
> query needs `apiKey.stripQueryKey: false`, set under `extAuthz.config.apiKey` of the gateway chart.

## Try it

```sh
curl -i https://gateway.example.com/my-service/items \
  -H "Authorization: Bearer $API_KEY" -H "x-app-id: my-app" -H "x-company-id: my-company"
```

The key can also travel in the `apiKey` query parameter. The backend's answer comes back; the backend sees `x-company-id`
(the value the validator accepted) and `x-user-roles` (from the validator's answer). A key the validator rejects gets:

```text
# status 401
content-type: application/json
cache-control: no-store

{"message":"Unauthorized"}
```

A validator that is down or does not answer in time gives the same headers with status 403 and
`{"message":"Forbidden"}`. The configuration keys named below are in the service's
[configuration reference](../../../services/envoy-gateway-ext-authz/README.md#configuration); how the route's mode is
found is on [public and blocked routes](public-and-blocked.md#how-a-routes-mode-is-found).

![Sequence of an API-key request: client, Envoy proxy, authorization service on port 9001, API key validator, backend; an allowed request in ten steps and a refusal in two](img/api-key.svg)

<details>
<summary>The steps, with the configuration keys</summary>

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
7. The service answers OK. It sets these headers:
   - `x-company-id`, to the value the validator accepted
   - `x-user-id`, to the value the validator accepted, when the client sent one
   - `x-user-roles`, from the answer

   It removes these:
   - `x-company-name`
   - `x-company-domain`
   - `x-service-id`
   - every identity header it does not set

   With `apiKey.stripQueryKey` on (the default) and an `apiKey`
   parameter in the query, it also sets the request target (`:path`) without every such parameter.
8. The proxy forwards the request, with the target the service set.
9. The backend answers.
10. The proxy passes the answer back to the client.
11. A refused request is answered by the service and never reaches the backend: 401 with
    `{"message":"Unauthorized"}` for a missing or refused credential, 403 with `{"message":"Forbidden"}` when the
    validator cannot decide.
12. The proxy passes that answer to the client.

</details>

**What the backend receives besides the identity.** The credential itself is forwarded unchanged: the service never
removes the `Authorization` header, and `x-app-id` reaches the backend as the client sent it. The `apiKey` query
parameter is removed unless `apiKey.stripQueryKey` is `false` (see the warning above).

<details>
<summary>How the key is removed from the query</summary>

The service sets the `:path` header of its answer, which Envoy applies to the request it forwards, and the path and the
other parameters keep the bytes the client sent; a key in the header leaves the target untouched. Envoy's own removal of
a query parameter by name is not used for this, because it does not match a name sent percent-encoded (`api%4Bey`),
which the backend decodes to `apiKey`. The only query parameter the service removes by name is `ticket`, after a
WebSocket ticket redeem in the JWT mode. The suite logs whether the backend saw the key (T-11, T-12) and checks the
backend's URL (T-53) with the switch the sandbox was started with; the Envoy-in-the-loop test asserts the target with the
switch unset, on and off.

</details>

| Outcome | Status and body | Headers at the backend | Backend reached |
| --- | --- | --- | --- |
| Validator answers 200 with roles | the backend's answer | `x-company-id`, `x-user-id` when sent, `x-user-roles`; `Authorization` and `x-app-id` unchanged, `?apiKey=` removed unless `apiKey.stripQueryKey` is `false` | yes |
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

<details>
<summary>Where this lives in the code</summary>

- The choice of the mode: the routing in
  [`authmode.go`](../../../services/envoy-gateway-ext-authz/internal/authz/authmode/authmode.go) and the grants in
  `extAuthz.config.routes.allowedModes` of the umbrella chart; the early removal
  that keeps `x-user-id` and `x-company-id` in [`values.yaml`](../../../charts/envoy-gateway-extensions/values.yaml)
  (`clientTraffic.removeRequestHeaders`).
- The decision: [`apikey.go`](../../../services/envoy-gateway-ext-authz/internal/authz/apikey/apikey.go) (credentials,
  required headers, headers set), [`client.go`](../../../services/envoy-gateway-ext-authz/internal/authz/apikey/client.go)
  (the validator call, the status mapping, the roles), [`request.go`](../../../services/envoy-gateway-ext-authz/internal/authz/request.go)
  (the query rewriting) and
  [`response.go`](../../../services/envoy-gateway-ext-authz/internal/authz/response.go) (what is removed).
- Unit tests: `TestAPIKeyMode`, `TestStripQueryKey` and `TestAPIKeyOutages` in
  [`apikey_test.go`](../../../services/envoy-gateway-ext-authz/internal/authz/apikey/apikey_test.go); `TestValidateOutages`
  and `TestFormatRoles` in [`client_test.go`](../../../services/envoy-gateway-ext-authz/internal/authz/apikey/client_test.go).
- Through a real Envoy: the key from the header and the query, `?apiKey=` at the backend with
  `apiKey.stripQueryKey` unset, `true` and `false`, spoofed headers, two keys and a validator answering 503 in [`envoy_test.go`](../../../services/envoy-gateway-ext-authz/test/envoy/envoy_test.go).
- Through the sandbox: T-11 to T-13 in [`apikey_test.go`](../../../test/e2e/apikey/apikey_test.go), the spoofed headers of
  T-04 and T-05 in [`jwt_test.go`](../../../test/e2e/jwt/jwt_test.go), the validator outages of T-28 in
  [`dependencies_test.go`](../../../test/e2e/nodelevel/dependencies_test.go).

</details>
