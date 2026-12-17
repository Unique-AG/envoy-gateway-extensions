# JWT mode

JWT mode is the default. A route without the annotation `gateway.envoyproxy.io/unique-auth`, or with the value `jwt`,
uses it. A request passes only with exactly one valid token from the configured identity provider.

> [!TIP]
> **In short**
>
> - The client sends a token from the identity provider.
> - The service checks the token's signature and claims, then passes the user's identity to the backend as headers.
> - A missing or bad token gets 401 `{"message":"Unauthorized"}`.
> - When the identity provider's keys cannot be fetched and the token's key is not cached, the client gets 403.

The service checks the token itself, against the provider's published [key set](../../reference/glossary.md#key-set-jwks).
Why it does not leave this to Envoy Gateway is in [decision 0009](../../decisions/0009-keep-the-key-set-handling-in-the-service.md).

## Try it

```sh
curl -i https://gateway.example.com/my-service/items \
  -H "Authorization: Bearer $TOKEN"
```

The backend's answer comes back. The backend sees the user's identity in headers such as `x-user-id`
([header trust](header-trust.md)). Without a token the client gets:

```text
# status 401
content-type: application/json
cache-control: no-store

{"message":"Unauthorized"}
```

## Allowed request

![Sequence of an allowed JWT request: client, Envoy proxy, authorization service on port 9001, identity provider key set, backend, eleven numbered steps](img/jwt-allowed.svg)

1. The client sends the token in the `Authorization: Bearer` header or in the `token` query parameter.
2. The proxy removes headers a client could fake, then asks the service.
3. The service checks the token: algorithm, issuer, signature, expiry and, if set, audience.
4. The service sets the identity headers from the token's claims and answers OK.
5. The proxy forwards the request to the backend, and passes the answer back.

The token itself reaches the backend unchanged.

<details><summary>Details</summary>

| Identity header | Comes from |
| --- | --- |
| `x-user-id` | the user ID claim; required |
| `x-company-id` | the company ID claim; required |
| `x-company-name` | the company name claim; required |
| `x-company-domain` | the company domain claim; required |
| `x-user-roles` | the roles claim: sorted, without repeats, comma-separated |

- A token without the user ID or one of the three company claims is refused with 401, so no backend gets a user
  without a company. A machine user's token without the company claims is such a token.
- A roles claim that is missing leaves `x-user-roles` unset. The header is then removed.
- The service replaces any value a client sent in these headers, and removes `x-service-id`.
- The same token in the header and the query counts once. Two different tokens are refused.
- The allowed algorithms default to RS256. No clock skew is allowed for `exp` and `nbf`.
- The service fetches the key set when it has none, when it is an hour old, or when a token names an unknown key. It
  fetches at most once per 10 s, and keeps the cached keys when a fetch fails.
- The configuration keys are in the [service's configuration reference](../../reference/authorization-service-configuration.md).

</details>

## Refused requests

![Sequence of refused JWT requests and of a key rotation: a refusal answered 401 without reaching the backend, a fetch of the key set for an unknown key ID, and 403 when the key set is unreachable](img/jwt-refused.svg)

A refused request never reaches the backend. The answer never says why, and never echoes the token. The reason is in
the service's metrics and debug log.

| Outcome | Status | Reason label |
| --- | --- | --- |
| No token | 401 | `missing_credential` |
| Two different tokens | 401 | `multiple_credentials` |
| Not a JWT, larger than 16 KiB, or an empty key ID | 401 | `malformed_token` |
| Unsigned token (`alg` is `none`) | 401 | `malformed_token` |
| Unknown issuer | 401 | `disallowed_issuer` |
| Known issuer, algorithm not allowed, such as HS256 | 403 | `unexpected_algorithm` |
| Unknown key ID | 401 | `unknown_key` |
| Bad signature | 401 | `invalid_signature` |
| Expired, not yet valid, or wrong audience | 401 | `invalid_claims` |
| No user ID or company claim, a control character in a claim, or a comma in a role | 401 | `invalid_identity` |
| Key set unreachable, and the key not cached | 403 | `key_set_unavailable` |
| Any other failure inside the service | 403 | `internal_error` |

A 401 body is `{"message":"Unauthorized"}`, a 403 body `{"message":"Forbidden"}`.

## Key rotation

When the identity provider starts signing with a new key, the first token with that key makes the service fetch the
key set again.

- A token with a new key passes at the latest 10 s after the last fetch. Before that it gets 401, or 403 if the
  last fetch failed.
- Tokens with a key still in the set keep passing.
- A key removed from the set stops passing at the next successful fetch.
- While the key set cannot be fetched, cached keys keep working. Only an uncached key gets 403.

[Failure paths](failure-paths.md) has the timing of an outage.
