# Authorization service behaviour

How the [authorization service](authorization-service.md) decides a request in each route mode, which identity headers
it sets and how it keeps its dependencies safe. Its keys are in the [configuration reference](authorization-service-configuration.md).

## Route modes

The SecurityPolicy on the Gateway sends every request to the service, with the metadata of the matched route. A team
chooses the mode of its route with an annotation on its own HTTPRoute:

```yaml
metadata:
  annotations:
    gateway.envoyproxy.io/unique-auth: api-key
```

| Value | The service |
| --- | --- |
| `jwt`, or no annotation | checks the bearer token or WebSocket ticket ([JWT mode](#jwt-mode)) |
| `api-key` | checks the API key ([API-key mode](#api-key-mode)) |
| `public` | lets the request through without an identity, removing every client copy of the headers it vouches for |
| `blocked` | refuses every request that matches the route with 403 ([limit](#what-blocked-does-not-cover)) |

Envoy Gateway forwards only annotations whose key starts with `gateway.envoyproxy.io/`, so the key needs that prefix.
Labels never reach the service. The prefix belongs to Envoy Gateway: check its own route annotations on every upgrade.

A GRPCRoute chooses its mode with the same annotation and gets the same decision. A refusal ends the call with
`UNAUTHENTICATED` for 401 and `PERMISSION_DENIED` for 403.

Any route may choose any of the four modes. Kubernetes RBAC on HTTPRoutes decides who may edit a route, and so choose
its mode. The rules fail closed:

| Route metadata | Status | Reason (`ext_authz_denials_total`) |
| --- | --- | --- |
| none, or a route without the annotation | JWT mode | |
| a value that is not one of the four, in another case, with blanks or empty | 403 | `invalid_route_mode` |
| more than one route, no route, or a field of another type than Envoy Gateway writes | 403 | `invalid_route_metadata` |
| `blocked` | 403 | `route_blocked` |

A refused mode never falls back to a weaker mode, nor silently to JWT mode. The body is `{"message":"Forbidden"}`,
and the debug log names the route. The metadata comes from the proxy's configuration, not the request, but the service
still parses it as unchecked input. [Decision 0010](../decisions/0010-choose-the-auth-mode-by-an-annotation-on-the-teams-httproute.md)
records why the mode is an annotation.

### What `blocked` does not cover

The service refuses a request only when Envoy Gateway matched it to the blocked route. Envoy matches the path as the
client wrote it. A path with a matrix parameter (`;x=1`) or a percent-encoded character such as `%23` may match no
blocked route. It then falls to the next route, usually the JWT catch-all, and a valid token reaches the backend.
The chart sets no path normalisation. The backend must refuse a path that must never be served. The
[Envoy Gateway test results](../../dev/sandbox/gateways/envoy-gateway/BASELINE.md) list this as a known finding.

<details><summary>Details</summary>

The service reads `unique-auth` from
`attributes.route_metadata_context.filter_metadata["envoy-gateway"].resources[0].annotations`. Envoy Gateway strips the
prefix before it forwards the annotation.

</details>

## Decisions

Every request the service cannot positively authenticate is refused. Nothing falls through to the backend. A Check
always succeeds at the gRPC level, so Envoy always applies the service's answer. The
[request flows](../concepts/request-flows/README.md) follow a request through each mode, with diagrams.

| Situation | Status | Body |
| --- | --- | --- |
| Accepted | request goes on | backend answers |
| Missing, duplicate, malformed, expired or refused credential | 401 | `{"message":"Unauthorized"}` |
| Token of the trusted issuer signed with an algorithm that is not allowed | 403 | `{"message":"Forbidden"}` |
| API key validator unreachable, slow or answering a 5xx | 401 | `{"message":"Unauthorized"}` |
| Key set unreachable, slow or answering an unexpected status | 403 | `{"message":"Forbidden"}` |
| Ticket store unreachable on mint or redeem | 503 | `{"message":"Service Unavailable"}` |

- Refusals are JSON with `cache-control: no-store`.
- A refusal never carries the reason or any part of the credential. The reason goes to the metrics and the debug log.
- A dependency outage answers 401 or 403, not 503, so a client cannot tell it from a refusal and retry into it.
- Only the ticket store answers 503, because a browser retries the WebSocket ticket flow on its own.

On an accepted request the service sets the identity headers. It removes every client copy of them, and
`x-service-id`, which only callers behind the gateway may set. A header it sets is never also in the remove list, so the
order Envoy applies them in does not matter.

| Header | JWT mode | API-key mode | Public |
| --- | --- | --- | --- |
| `x-user-id` | claim `jwt.claims.userId`, `sub` unless set | the request's `x-user-id`, when present | removed |
| `x-company-id` | claim `jwt.claims.companyId`, `urn:zitadel:iam:user:resourceowner:id` unless set | the request's `x-company-id` | removed |
| `x-company-name` | claim `jwt.claims.companyName`, `urn:zitadel:iam:user:resourceowner:name` unless set | removed | removed |
| `x-company-domain` | claim `jwt.claims.companyDomain`, `urn:zitadel:iam:user:resourceowner:primary_domain` unless set | removed | removed |
| `x-user-roles` | roles of claim `jwt.claims.roles`, `urn:zitadel:iam:org:project:<jwt.projectId>:roles` unless set, sorted, without repeats, comma-separated | roles of the API key validator's answer | removed |
| `x-service-id` | removed | removed | removed |

The header names are the contract with the backends. They stay the same whatever the claims
([Identity claims](#identity-claims)).

- The user ID and the three company claims are required: a token without one of them, or with one that is empty or
  not a string, is refused with 401.
- A roles claim that is missing leaves `x-user-roles` unset, and so removed.
- A value with a control character refuses the request.

### JWT mode

The token comes from `Authorization: Bearer <token>` or the `token` query parameter. Together they must hold exactly
one distinct token, else 401. The token must pass these checks:

- its `alg` is one of `jwt.algorithms` (RS256 unless set, see [Algorithms](#algorithms))
- it is signed by a key of the key set at `jwt.jwksUrl` that fits that algorithm
- it is issued by `jwt.issuer`
- it is within `exp` and `nbf`, with no clock skew
- when `jwt.audience` is set, it is for that audience

The `token` query parameter stays in the request.

The key set is fetched on the first request and cached.

- An unknown key ID fetches it again once the cached copy is older than `jwt.refetchGrace`. A key rotation needs no
  restart.
- A copy older than an hour is fetched again in any case, so a withdrawn key stops passing at the next successful
  fetch. While the key set cannot be fetched, the cached keys keep passing, a withdrawn one included: this keeps the
  gateway available during an identity provider outage.
- The key set must come over https: anyone who could change a plaintext answer could sign their own tokens.
  `jwt.allowPlaintext` permits `http`, for a network nobody else can read or write.

<details><summary>Details</summary>

- A fetch runs to `timeouts.dependency` even when the request that started it is cancelled. A dropped request never
  counts as a failed fetch.
- Only signing keys (`use` empty or `sig`) that fit an accepted algorithm are used: RSA keys of at least 2048 bits, and
  EC keys whose point lies on their curve.
- With `jwt.jwksHostHeader` set, the fetch sends `Forwarded: host=<value>`. This serves an identity provider that picks
  its keys by host name behind an in-cluster address.
- A redirect is followed only to the same host, and never from https to http.

</details>

Why the key set is handled here, and not by a JWKS library or by Envoy Gateway's own JWT validation, is in
[decision 0009](../decisions/0009-keep-the-key-set-handling-in-the-service.md).

#### Algorithms

`jwt.algorithms` lists the signature algorithms a token may use. The default is RS256 alone. Each key verifies only
the algorithms that fit its type and curve:

| Key in the key set | Algorithms |
| --- | --- |
| RSA, at least 2048 bits | RS256, RS384, RS512 |
| EC on P-256, P-384, P-521 | ES256, ES384, ES512 in that order, one per curve |

A key that names its own `alg` verifies only that one, and only when it is listed. A token whose `alg` does not fit
its key is refused as `unexpected_algorithm`. The issuer is checked first, so only a token of the trusted issuer
gets 403 for its algorithm; an unsigned token is malformed and gets 401.

To move the identity provider to another algorithm, list both the old and the new one. Remove the old one once its
tokens have expired.

The list is closed; any other value stops the start. HMAC (HS256 and its kin) is not offered: it would turn the
published key set into a signing secret. `none` is no signature at all. RSASSA-PSS and EdDSA are left out until an
identity provider needs them.

#### Identity claims

`jwt.claims` names the token claims the identity headers are read from. The defaults are Zitadel's claims. Set it only
for an identity provider with another layout.

- `jwt.claims.roles` is the full name of the roles claim. `{projectId}` in it stands for `jwt.projectId`. While
  `jwt.projectId` is unset, a roles claim with the placeholder sets no `x-user-roles`.
- The roles claim may be an object whose keys are the roles, or an array of strings. Both give the same header: sorted,
  without repeats. Any other type sets no roles.
- An empty role, or one with a comma or a control character, refuses the token.
- A claim name is never empty and has no blank or control character. Only the roles claim takes the placeholder. Any
  other value stops the start.
- A WebSocket ticket stores the identity at the mint, so a redeem needs no claim names.

#### Audience

Set `jwt.audience` to the audience the identity provider writes into the tokens of the applications behind the
gateway. Without it, the service accepts every token the issuer signs. ID tokens, and tokens for any other client of the
same identity provider, then pass on the protected routes.

The check is optional, and off by default, so that a deployment that never checked the audience keeps working.

### WebSocket tickets

A browser cannot send an `Authorization` header with a WebSocket upgrade. It trades its token for a short-lived,
single-use ticket and puts that in the upgrade URL. Tickets are on when `ticket.redisAddr` or
`ticket.redisClusterNodes` is set.

- **Mint**: a `POST` whose path is one of `ticket.mintPaths` or ends in one of `ticket.mintPathSuffixes`, with a
  valid token. The service answers it itself,
  with status 200 and `{"ticket":"<ticket>","expires_in":<seconds>}`. It never reaches a backend. The ticket is 32
  random bytes, base64url without padding.
- **Redeem**: a request with a `ticket` query parameter is decided by the ticket alone, never by a token next to it.
  The request must meet all of these conditions:
  - the path equals one of `ticket.redeemPaths` or ends in one of `ticket.redeemPathSuffixes`
  - it is a WebSocket upgrade (`Upgrade: websocket`, `Connection` containing `upgrade`)
  - when `ticket.allowedOrigins` is set, its single `Origin` is one of them

  The ticket is taken from the store in one atomic step, so it works
  once. The request goes on with the identity of the minting token and without the `ticket` query parameter.

The store is Redis. The store never holds a usable ticket:

- A ticket is stored under `<ticket.keyPrefix><hex SHA-256 of the ticket>` with `SET ... EX <ttl> NX`.
- It is redeemed with `GETDEL`.

The connection uses TLS, because it carries the store's password and the identities. It is verified against
`ticket.redisCaFile` or the system roots. `ticket.allowPlaintext` turns TLS off.

The value is `{"r":"<record>","m":"<MAC>"}`. The record is a JSON object with these fields:

- `user_id`
- `company_id`
- `company_name`, optional
- `company_domain`, optional
- `user_roles`, optional, an array of strings
- `exp`, in Unix seconds

The MAC is the hex HMAC-SHA256 of `<hex SHA-256 of the ticket>.<record>`, keyed with the ticket record secret. A
record is refused when its MAC is bad, it is past its `exp`, a field has the wrong type, or it names a consumer
(`consumer_id`).

#### Store topologies

The service logs at start which topology it uses (`ticket store`), never the password.

- **One endpoint** (`ticket.redisAddr`): a single node, or the Service that always points at the primary of a
  replication. During a failover, tickets fail with 503 until that address reaches the new primary.
- **Redis Cluster** (`ticket.redisClusterNodes`): the seed nodes; one reachable node is enough. Every command goes to
  the primary of the key's slot. A primary that does not answer fails the tickets of its slots with 503; other slots
  keep working.

<details><summary>Details</summary>

- In a cluster, TLS is verified per node for the name the node announces, so its certificate must carry that name.
- Every node takes the same password and user. A cluster has database 0 only.
- The client follows `MOVED` and `ASK` redirects.

</details>

Not supported: Sentinel and reads from replicas, because a ticket must be taken exactly once, from its primary. For
Sentinel, point `ticket.redisAddr` at the primary-following Service instead.

### API-key mode

The key comes from `Authorization: Bearer <key>` or the `apiKey` query parameter; together they hold exactly one key.
The request must carry exactly one `x-app-id`, one `x-company-id` and at most one `x-user-id`, else 401. An empty
value or a comma counts as not exactly one, so an empty `x-user-id` is refused too; a client without a user leaves the
header out. The service
then asks the API key validator:

```text
GET <apiKey.validatorUrl>/api-keys/validate?company-id=<x-company-id>&app-id=<x-app-id>&api-key=<key>[&user-id=<x-user-id>]
Accept: application/json
```

The query carries the caller's key, so `apiKey.validatorUrl` must be https unless `apiKey.allowPlaintext` is set. The
validator's answer is read like this:

- 200 accepts the key
- any other status below 500 refuses the key (401): the validator answers 422 for a wrong key and 404 for an app
  without a key
- a 5xx, a timeout or a transport error is an outage, answered 401 as well but counted as one

The `roles` field of a 200 answer becomes `x-user-roles`:

- a string, as it is
- an array of non-empty strings without commas, joined with commas
- missing, `null` or empty: no header
- any other shape: no header, and a warning in the log

By default the service removes the `apiKey` query parameter, so the backend does not see the key in its URL or logs.
This is on purpose: a key in a URL ends up in access logs, browser histories and the backend's traces. A backend that
reads the key from its own query needs `apiKey.stripQueryKey: false`.

The validator call has its own timeout, `apiKey.timeout`, because the validator may answer slower than the key set
and the ticket store. It defaults to `timeouts.dependency`.

<details><summary>Details</summary>

The service sets the request target (`:path`) of an allowed request without every `apiKey` parameter. The path and the
other parameters stay as the client wrote them, and a `?` that would end up empty is dropped. A key in the header leaves
the target alone. The switch touches no other mode and no refused request.

</details>

### Transport security

Every connection to a dependency is encrypted by default: the key set and the API key validator over https, the
ticket store over TLS. Each has an opt-out: `jwt.allowPlaintext`, `apiKey.allowPlaintext` and `ticket.allowPlaintext`.
A connection without TLS sends these unencrypted:

- the API keys
- the ticket store's password
- the identities in the ticket records
- a key set that anyone on the path could replace with keys of their own

Use an opt-out only on a trusted, isolated network, or in a local development cluster. Everywhere else, use TLS or an
encrypted tunnel. At start the service logs a warning for each connection without TLS.

An installation whose dependencies all run in-cluster without TLS sets the opt-outs once, in the values every
environment shares. An environment does not repeat them, so none drops TLS by accident or keeps it by mistake.

## Metrics

No metric carries a credential, user or company.

| Metric | Labels | Meaning |
| --- | --- | --- |
| `ext_authz_decisions_total` | `mode` (`jwt`, `api_key`, `public`, `blocked`, `invalid`), `outcome` (`allowed`, `denied`, `unavailable`, `ticket_minted`, `ticket_redeemed`) | Check decisions |
| `ext_authz_denials_total` | `mode`, `reason` | refused requests by a fixed reason, such as `invalid_signature` or `key_set_unavailable` |
| `ext_authz_check_duration_seconds` | `mode` | time to answer a Check |
| `ext_authz_dependency_errors_total` | `dependency` (`key_set`, `api_key_validator`, `ticket_store`) | failed dependency calls |

A refused request also hands its reason to the proxy, which writes it into its access log as `authz_reason`.

The `mode` label is the mode a request was decided in. `invalid` labels a request whose route names no valid mode. The
Go runtime and process metrics are exported as well.

## Contracts the service keeps

The service can run next to another gateway, against the same identity provider, API key validator and ticket store.
It keeps a contract that does not depend on the gateway in front of it:

- The `Authorization` header is read with optional spaces, and the scheme's first letter in either case.
- A query parameter with a malformed escape keeps its raw text, so a credential in it still counts.
- The `token` query parameter stays in the request.
- With the default `jwt.algorithms`, a token must be RS256 and signed by an RSA key.
- Tickets work across both gateways when they share the store, the key prefix, the record layout and the ticket record
  secret ([WebSocket tickets](#websocket-tickets)). The bounds of `ticket.ttl` are the same, so both can share one
  setting.
- An API key validator outage answers 401, like a refused key. A key-set outage answers 403, a ticket store outage
  503. The reasons stay out of the body.
- The ticket mint is a direct answer of the authorization service (status 200), so it needs a route but no backend.
- An empty or missing roles claim sets no `x-user-roles` header rather than an empty one, and the roles are sorted.
- A ticket record that names a consumer is refused: this service has no consumers.
