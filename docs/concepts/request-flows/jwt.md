# JWT mode

The default for a route without the annotation `gateway.envoyproxy.io/unique-auth` or with the value `jwt`: the
gateway asks the authorization service about each request, and the service lets it through only with exactly one valid
token of the configured identity provider. The service verifies the token itself against the provider's published
[key set](../../reference/glossary.md#key-set-jwks); why it does not leave that to Envoy Gateway is in the
[decision record on key sets](../../decisions/0009-keep-the-key-set-handling-in-the-service.md).

> [!TIP]
> **In short**
>
> - For application teams whose clients hold a token from the identity provider and whose route is in the default mode.
> - The service checks the token's signature and claims, then passes the user's identity to the backend as headers.
> - A client with no token, a refused token or two different tokens gets 401 `{"message":"Unauthorized"}`; when the key
>   set cannot be fetched and the token's key is not cached, it gets 403.

## Try it

```sh
curl -i https://gateway.example.com/my-service/items \
  -H "Authorization: Bearer $TOKEN"
```

The backend's answer comes back, and the backend sees `x-user-id`, `x-company-id` and the other identity headers taken from
the token ([header trust](header-trust.md)). Without the header the client gets:

```text
# status 401
content-type: application/json
cache-control: no-store

{"message":"Unauthorized"}
```

The configuration keys named below are in the service's
[configuration reference](../../../services/envoy-gateway-ext-authz/README.md#configuration).

## Allowed request

![Sequence of an allowed JWT request: client, Envoy proxy, authorization service on port 9001, identity provider key set, backend, eleven numbered steps](img/jwt-allowed.svg)

<details>
<summary>The steps, with the configuration keys</summary>

1. The client sends the token as `Authorization: Bearer <token>` (the scheme's first letter in either case) or in the
   `token` query parameter.
2. The proxy removes the spoofable headers before routing ([overview, hop 1](README.md#the-hops)).
3. The proxy sends a `Check` to port 9001 with the method, path, headers and the metadata of the matched route; the
   service reads the route's mode from it ([overview, hop 3](README.md#the-hops)).
4. The service collects the distinct tokens of the header and the query: the same token twice counts once, two
   different ones are refused. The token's `alg` must be one of `jwt.algorithms` (RS256 unless set), its `iss` must be
   `jwt.issuer`, and its key is looked up by `kid` in the cached key set.
5. The service fetches `jwt.jwksUrl` only when it holds no key set yet, when the key set is older than an hour, or when
   the token names a key ID it does not know and the cached copy is older than `jwt.refetchGrace` (10s). One fetch runs
   at a time, bounded by `timeouts.dependency` (2s), also when the request that started it is cancelled.
6. The key set is cached; a failed fetch keeps the keys already cached.
7. The service checks the signature with a key that fits the algorithm, `exp` (required) and `nbf` with
   `jwt.allowedSkew` (0s), and the audience when `jwt.audience` is set. It reads the identity from the claims named by
   `jwt.claims`; the user ID claim is required.
8. The service answers OK. It sets `x-user-id`, `x-company-id`, `x-company-name`, `x-company-domain` and `x-user-roles`
   from the claims, replacing any client value, and removes every identity header it does not set, together with
   `x-service-id`. A header it sets is never also in the remove list.
9. The proxy forwards the request with those headers. The `Authorization` header and the `token` query parameter reach
   the backend unchanged: the service removes no credential in this mode.
10. The backend answers.
11. The proxy passes the answer back to the client.

</details>

| Outcome | Status and body | Identity headers at the backend | Backend reached |
| --- | --- | --- | --- |
| Valid token | the backend's answer | the five headers from the claims; a claim that is missing or not a string leaves its header unset, and so removed | yes |
| Token with roles | the backend's answer | `x-user-roles`: the roles sorted, without repeats, comma-separated; no roles claim, no header | yes |

## Refused requests and key rotation

![Sequence of refused JWT requests and of a key rotation: a refusal answered 401 without reaching the backend, a fetch of the key set for an unknown key ID, and 403 when the key set is unreachable](img/jwt-refused.svg)

<details>
<summary>The steps, with the configuration keys</summary>

1. A request arrives with no token, two different tokens, or a token that fails a check.
2. The proxy sends the `Check`.
3. The service records the reason in `ext_authz_denials_total` and in the debug log. The answer never names it and never
   echoes the credential.
4. The service answers 401 with `{"message":"Unauthorized"}`, `content-type: application/json` and
   `cache-control: no-store`.
5. The proxy sends exactly that answer to the client; beyond Envoy's own `content-length` and `date`, no other header is
   added. The backend is not reached.
6. A token signed by a key the service has not seen yet arrives, for example after the identity provider rotated its
   signing key.
7. The proxy sends the `Check`.
8. The cached key set is older than `jwt.refetchGrace`, so the service fetches it again.
9. With the new key in it, the request goes on as steps 7 to 11 of the allowed request. A key set without the key gives
   401.
10. When the fetch fails and the key is not cached, the service answers 403 with `{"message":"Forbidden"}`, so
    the client cannot tell an outage from a refusal and retry into it.
11. The proxy passes that answer to the client.

</details>

What a client sees around a rotation:

- **Within `jwt.refetchGrace` after the last fetch** an unknown key ID is not fetched: it is refused with 401 when the
  last fetch succeeded, and with 403 when it failed. So a token of a new key passes at the latest one grace period
  after the key set was last fetched.
- **Tokens of a key still in the set** keep passing; a key withdrawn from the set stops passing at the next successful
  fetch, which an unknown key ID or the hourly refresh starts; while the key set cannot be fetched, the cached keys stay.
- **Key set unreachable**: a token whose key is cached keeps passing, also when the hourly fetch fails; only a key that
  is not cached is refused with 403 ([failure paths](failure-paths.md) has the timing).

| Outcome | Status and body | Reason label | Backend reached |
| --- | --- | --- | --- |
| No token | 401 `{"message":"Unauthorized"}` | `missing_credential` | no |
| Two different tokens (header and query, or two query values) | 401 | `multiple_credentials` | no |
| Not a JWT, over 16 KiB, empty `kid` | 401 | `malformed_token` | no |
| Algorithm not allowed (`alg: none`, HS256, any `alg` outside `jwt.algorithms`, or one that does not fit the key) | 401 | `unexpected_algorithm` | no |
| Unknown issuer | 401 | `disallowed_issuer` | no |
| Unknown key ID, after a fetch or within the grace period | 401 | `unknown_key` | no |
| Bad signature | 401 | `invalid_signature` | no |
| Expired, not yet valid, wrong audience | 401 | `invalid_claims` | no |
| No user ID claim, a claim with a control character, a role with a comma | 401 | `invalid_identity` | no |
| Key set unreachable or failing, key not cached | 403 `{"message":"Forbidden"}` | `key_set_unavailable` | no |
| Any other failure inside the service, a panic included | 403 | `internal_error` | no |

Every refusal carries `content-type: application/json` and `cache-control: no-store`. The suite's own check accepts 401
or 403 for a bad token, because Kong answers 403 for an HS256 token signed with the public key; this
service answers 401 for all of them (T-02 in the
[Envoy Gateway results](../../../dev/sandbox/gateways/envoy-gateway/BASELINE.md)).

<details>
<summary>Where this lives in the code</summary>

- The SecurityPolicy on the Gateway:
  [`securitypolicies.yaml`](../../../charts/envoy-gateway-extensions/templates/securitypolicies.yaml).
- The decision: [`jwt.go`](../../../services/envoy-gateway-ext-authz/internal/authz/jwt/jwt.go) (credentials, identity,
  headers), [`verify.go`](../../../services/envoy-gateway-ext-authz/internal/authz/jwt/verify.go) (checks and reasons),
  [`jwks.go`](../../../services/envoy-gateway-ext-authz/internal/authz/jwt/jwks.go) (cache, grace period, hourly
  refresh), [`request.go`](../../../services/envoy-gateway-ext-authz/internal/authz/request.go) (the bearer header and
  the query) and [`response.go`](../../../services/envoy-gateway-ext-authz/internal/authz/response.go) (bodies, headers
  set and removed).
- Unit tests: `TestJWTMode` and `TestKeySetDown` in
  [`jwt_test.go`](../../../services/envoy-gateway-ext-authz/internal/authz/jwt/jwt_test.go); `TestRotation`,
  `TestOutages` and `TestMaxKeyAge` in [`jwks_test.go`](../../../services/envoy-gateway-ext-authz/internal/authz/jwt/jwks_test.go).
- Through a real Envoy: the identity at the backend, the refusals with their exact body and headers (missing, expired,
  bad signature, wrong audience, not a token) and two different tokens in
  [`envoy_test.go`](../../../services/envoy-gateway-ext-authz/test/envoy/envoy_test.go).
- Through the sandbox: T-01 to T-06 in [`jwt_test.go`](../../../test/e2e/jwt/jwt_test.go), the rotation T-27 and the
  outages T-28 in [`dependencies_test.go`](../../../test/e2e/nodelevel/dependencies_test.go). Failures of the key set
  and of the service itself are on [failure paths](failure-paths.md).

</details>
