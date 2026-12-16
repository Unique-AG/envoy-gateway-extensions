# API-key mode

A route uses this mode when its HTTPRoute has the annotation `gateway.envoyproxy.io/unique-auth: api-key`. The service
does not judge the key itself. It asks the API key [validator](../../reference/glossary.md#validator), which also
returns the key's roles.

> [!TIP]
> **In short**
>
> - For callers that authenticate with an API key, such as another service or an integration.
> - The service sends the key, the app ID and the company ID to the validator.
> - When the validator accepts, the request goes on with the company, the user (if sent) and the roles as headers.
> - A missing or rejected key gets 401. Any validator answer other than 200 rejects the key.
> - When the validator cannot be reached, is too slow or fails, the client gets 401 too.

## Try it

```sh
curl -i https://gateway.example.com/my-service/items \
  -H "Authorization: Bearer $API_KEY" -H "x-app-id: my-app" -H "x-company-id: my-company"
```

The key can also travel in the `apiKey` query parameter. The backend's answer comes back. A key the validator
rejects gets:

```text
# status 401
content-type: application/json
cache-control: no-store

{"message":"Unauthorized"}
```

![Sequence of an API-key request: client, Envoy proxy, authorization service on port 9001, API key validator, backend; an allowed request in ten steps and a refusal in two](img/api-key.svg)

## What the client sends

| Header | Required |
| --- | --- |
| `Authorization: Bearer <key>`, or the `apiKey` query parameter | yes, exactly one key |
| `x-app-id` | yes, exactly once |
| `x-company-id` | yes, exactly once |
| `x-user-id` | no, at most once |

Each value must be non-empty and contain no comma. The same key in the header and the query counts once.

## What the backend receives

- `x-company-id`: the value the validator accepted.
- `x-user-id`: the value the validator accepted, when the client sent one.
- `x-user-roles`: the roles from the validator, comma-separated. No roles, no header.
- `Authorization` and `x-app-id` reach the backend unchanged.
- The service removes every other identity header, such as `x-company-name`.

> [!WARNING]
> **The `apiKey` query parameter does not reach the backend.** The service removes it, so the key stays out of the
> backend's URL and logs. A backend that needs it sets `apiKey.stripQueryKey: false` under `extAuthz.config.apiKey`
> of the gateway chart.

<details><summary>Details</summary>

- The service calls the validator with `GET <validator URL>/api-keys/validate` and the company ID, app ID, key and
  user ID as query parameters.
- It follows no redirect, so the key never goes to another host.
- The call ends after 2 s by default.
- The roles can be a string or an array of strings. Any other shape sets no roles header and logs a warning.
- The key is removed from the query without decoding the rest. A key name sent percent-encoded is removed too.
- The configuration keys are in the [service's configuration reference](../../reference/authorization-service-configuration.md).

</details>

## Refused requests

A refused request never reaches the backend. The answer never says why, and never echoes the key.

| Outcome | Status | Reason label |
| --- | --- | --- |
| No key | 401 | `missing_credential` |
| Two different keys | 401 | `multiple_credentials` |
| `x-app-id` or `x-company-id` missing or repeated, `x-user-id` empty or repeated | 401 | `missing_required_headers` |
| The validator answers any status other than 200 below 500, such as 422 for a wrong key or 404 for an app without a key | 401 | `api_key_rejected` |
| The validator is down, too slow, or answers a 5xx | 401 | `api_key_validator_unavailable` |

The body is `{"message":"Unauthorized"}`. An outage answers the same 401 as a rejected key, so a client cannot tell
them apart and does not retry into the outage. Only the reason label and a warning in the log tell an outage apart.
[Failure paths](failure-paths.md) has the timing.
