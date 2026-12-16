# envoy-gateway-ext-authz

The authorization service decides every request on the Gateway. Envoy Gateway asks it over gRPC, with the
`ext_authz` API. For each request the service:

- reads the auth mode of the matched route
- checks a bearer token (JWT mode, with WebSocket tickets) or an API key (API-key mode)
- lets a public route through without an identity, or refuses a blocked one
- hands the backend the caller's identity as request headers

It can share the identity provider, the API key validator and the ticket store with another gateway
([Contracts the service keeps](#contracts-the-service-keeps)).

The image holds one static binary on a distroless base, without a shell. It runs as user 65532 with a read-only root
file system.

## Ports

| Port | Protocol | Serves |
| --- | --- | --- |
| 9001 | gRPC | ext_authz of every mode, and the gRPC health service |
| 9090 | HTTP | `GET /metrics` (Prometheus) |
| 8081 | HTTP | `GET /healthz` (liveness), `GET /readyz` (readiness) |

Each address is a flag; `envoy-gateway-ext-authz --help` lists them.

On shutdown the service first turns unready, so the gateway stops sending it requests. It keeps answering for
`--shutdown-delay` (5 s), then gives the calls in flight at most 10 s. The pod's termination grace period must be
longer than the delay plus 10 s.

<details><summary>Details</summary>

- Unready means `/readyz` answers 503 and the gRPC health service reports `NOT_SERVING`.
- A gRPC connection that has not finished its HTTP/2 setup within 5 s is closed. A client that connects and sends
  nothing cannot hold the shutdown longer.

</details>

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
| `blocked` | refuses every request with 403 |

Envoy Gateway forwards only annotations whose key starts with `gateway.envoyproxy.io/`, so the key needs that prefix.
Labels never reach the service. The prefix belongs to Envoy Gateway: check its own route annotations on every upgrade.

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
still parses it as unchecked input. [Decision 0010](../../docs/decisions/0010-choose-the-auth-mode-by-an-annotation-on-the-teams-httproute.md)
records why the mode is an annotation.

<details><summary>Details</summary>

The service reads `unique-auth` from
`attributes.route_metadata_context.filter_metadata["envoy-gateway"].resources[0].annotations`. Envoy Gateway strips the
prefix before it forwards the annotation.

</details>

## Decisions

Every request the service cannot positively authenticate is refused. Nothing falls through to the backend. A Check
always succeeds at the gRPC level, so Envoy always applies the service's answer. The
[request flows](../../docs/concepts/request-flows/README.md) follow a request through each mode, with diagrams.

| Situation | Status | Body |
| --- | --- | --- |
| Accepted | request goes on | backend answers |
| Missing, duplicate, malformed, expired or refused credential | 401 | `{"message":"Unauthorized"}` |
| Key set or API key validator unreachable, slow or answering 5xx | 403 | `{"message":"Forbidden"}` |
| Ticket store unreachable on mint or redeem | 503 | `{"message":"Service Unavailable"}` |

- Refusals are JSON with `cache-control: no-store`.
- A refusal never carries the reason or any part of the credential. The reason goes to the metrics and the debug log.
- A dependency outage answers 403, not 503, so a client cannot tell it from a refusal and retry into it.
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

- A claim that is missing or not a string leaves its header unset, and so removed.
- A token without a user ID is refused.
- A value with a control character refuses the request.

### JWT mode

The token comes from `Authorization: Bearer <token>` or the `token` query parameter. Together they must hold exactly
one distinct token, else 401. The token must pass these checks:

- its `alg` is one of `jwt.algorithms` (RS256 unless set, see [Algorithms](#algorithms))
- it is signed by a key of the key set at `jwt.jwksUrl` that fits that algorithm
- it is issued by `jwt.issuer`
- it is within `exp` and `nbf` (with `jwt.allowedSkew`)
- when `jwt.audience` is set, it is for that audience

The `token` query parameter stays in the request.

The key set is fetched on the first request and cached.

- An unknown key ID fetches it again once the cached copy is older than `jwt.refetchGrace`. A key rotation needs no
  restart.
- A copy older than an hour is fetched again in any case, so a withdrawn key stops passing.
- A failed fetch keeps the cached keys.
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
[decision 0009](../../docs/decisions/0009-keep-the-key-set-handling-in-the-service.md).

#### Algorithms

`jwt.algorithms` lists the signature algorithms a token may use. The default is RS256 alone. Each key verifies only
the algorithms that fit its type and curve:

| Key in the key set | Algorithms |
| --- | --- |
| RSA, at least 2048 bits | RS256, RS384, RS512 |
| EC on P-256, P-384, P-521 | ES256, ES384, ES512 in that order, one per curve |

A key that names its own `alg` verifies only that one, and only when it is listed. A token whose `alg` does not fit
its key is refused as `unexpected_algorithm`.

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

The check is optional only so that a deployment that never checked the audience keeps working. The service logs a
warning at start while it is not set.

### WebSocket tickets

A browser cannot send an `Authorization` header with a WebSocket upgrade. It trades its token for a short-lived,
single-use ticket and puts that in the upgrade URL. Tickets are on when `ticket.redisAddr` or
`ticket.redisClusterNodes` is set.

- **Mint**: a `POST` whose path ends in `ticket.mintPathSuffix`, with a valid token. The service answers it itself,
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
The request must carry exactly one `x-app-id`, one `x-company-id` and at most one `x-user-id`, else 401. The service
then asks the API key validator:

```text
GET <apiKey.validatorUrl>/api-keys/validate?company-id=<x-company-id>&app-id=<x-app-id>&api-key=<key>[&user-id=<x-user-id>]
Accept: application/json
Authorization: Bearer <ENVOY_GATEWAY_EXT_AUTHZ_API_KEY_VALIDATOR_TOKEN>    (only when set)
```

The query carries the caller's key, so `apiKey.validatorUrl` must be https unless `apiKey.allowPlaintext` is set. The
validator's answer is read like this:

- 200 accepts the key
- 408 and 429 are an outage (403)
- any other 4xx refuses the key (401)
- anything else, a timeout or a redirect is an outage (403)

The `roles` field of a 200 answer becomes `x-user-roles`:

- a string, as it is
- an array of non-empty strings without commas, joined with commas
- missing, `null` or empty: no header
- any other shape: no header, and a warning in the log

By default the service removes the `apiKey` query parameter, so the backend does not see the key in its URL or logs. A
backend that reads the key from its own query needs `apiKey.stripQueryKey: false`.

<details><summary>Details</summary>

The service sets the request target (`:path`) of an allowed request without every `apiKey` parameter. The path and the
other parameters stay as the client wrote them, and a `?` that would end up empty is dropped. A key in the header leaves
the target alone. The switch touches no other mode and no refused request.

</details>

### Transport security

Every connection to a dependency is encrypted by default: the key set and the API key validator over https, the
ticket store over TLS. Each has an opt-out: `jwt.allowPlaintext`, `apiKey.allowPlaintext` and `ticket.allowPlaintext`.
A connection without TLS sends these unencrypted:

- the API keys and the API key validator token
- the ticket store's password
- the identities in the ticket records
- a key set that anyone on the path could replace with keys of their own

Use an opt-out only on a trusted, isolated network, or in a local development cluster. Everywhere else, use TLS or an
encrypted tunnel. At start the service logs a warning for each connection without TLS.

## Configuration

The service reads one YAML file (`--config`, default `/etc/envoy-gateway-ext-authz/config.yaml`). Keys are
lowerCamelCase, like Helm values, so a chart writes its values through unchanged. Durations are Go durations such as
`2s`.

- An unknown key or an invalid value stops the service at start, with a message that names the key.
- A key in the old kebab case (`jwks-url`) is refused with the name to use instead (`jwksUrl`).

The tables below are generated from the service's configuration declarations, which also give `--help` its reference
and the chart its values schema. The [audience](#audience) and [transport security](#transport-security) sections
explain `jwt.audience` and the `allowPlaintext` keys.

<!-- Generated from internal/config/config.go by make generate/config; edit the declarations there. -->

| Key | Default | Meaning |
| --- | --- | --- |
| `jwt.issuer` | required | the only accepted iss claim |
| `jwt.jwksUrl` | required | https URL of the identity provider's key set (http only with jwt.allowPlaintext) |
| `jwt.allowPlaintext` | `false` | allow an http key-set URL, for a trusted network only |
| `jwt.jwksHostHeader` | none | host sent in the Forwarded header (host=...) of the key-set request |
| `jwt.audience` | none | required aud claim; unset, any token of the issuer passes and a warning is logged at start |
| `jwt.algorithms` | `RS256` | accepted signature algorithms (alg) of the tokens; add one only when the identity provider signs with it |
| `jwt.allowedSkew` | `0s` | clock skew allowed for exp and nbf |
| `jwt.refetchGrace` | `10s` | minimum age of the cached key set before an unknown key ID fetches it again |
| `jwt.projectId` | none | replaces {projectId} in jwt.claims.roles; unset, a roles claim with the placeholder gives no roles header |
| `jwt.claims.userId` | `sub` | claim of x-user-id, a string every token must carry |
| `jwt.claims.companyId` | `urn:zitadel:iam:user:resourceowner:id` | claim of x-company-id |
| `jwt.claims.companyName` | `urn:zitadel:iam:user:resourceowner:name` | claim of x-company-name |
| `jwt.claims.companyDomain` | `urn:zitadel:iam:user:resourceowner:primary_domain` | claim of x-company-domain |
| `jwt.claims.roles` | `urn:zitadel:iam:org:project:{projectId}:roles` | claim of x-user-roles, an object keyed by role or an array of roles, sorted and without repeats in the header; {projectId} stands for jwt.projectId |
| `apiKey.validatorUrl` | required | https base URL of the API key validator (http only with apiKey.allowPlaintext) |
| `apiKey.allowPlaintext` | `false` | allow an http API key validator URL, for a trusted network only |
| `apiKey.timeout` | the value of `timeouts.dependency` | timeout of the API key validator call and of an API-key Check, at most 5s |
| `apiKey.stripQueryKey` | `true` | remove the apiKey query parameter from an allowed request before it goes to the backend; false forwards it, so the backend sees the key in its URL |
| `ticket.redisAddr` | required, may be empty | host:port of a single Redis endpoint, such as the primary-following Service of a replication; empty, with no ticket.redisClusterNodes, turns WebSocket tickets off |
| `ticket.redisClusterNodes` | none | host:port seed nodes of a Redis Cluster, used instead of ticket.redisAddr, which stays empty; a cluster has database 0 only |
| `ticket.redisUsername` | none | ACL user of the ticket store; unset, the default user |
| `ticket.redisDb` | `0` | database number of the ticket store; 0 with ticket.redisClusterNodes |
| `ticket.redisCaFile` | none | PEM file of the CAs that sign the ticket store's TLS certificate; unset, the system roots |
| `ticket.allowPlaintext` | `false` | talk to the ticket store without TLS, for a trusted network only |
| `ticket.ttl` | `20s` | ticket lifetime, whole seconds from 5s to 60s |
| `ticket.allowedOrigins` | none | Origin values a ticket may be redeemed from; unset, any Origin |
| `ticket.mintPathSuffix` | none | path suffix of the POST that mints a ticket (required with tickets) |
| `ticket.redeemPaths` | none | exact paths of WebSocket upgrades that redeem a ticket |
| `ticket.redeemPathSuffixes` | none | path suffixes of WebSocket upgrades that redeem a ticket; tickets need a path or a suffix |
| `ticket.keyPrefix` | `ws_ticket:` | prefix of the ticket store keys, equal to that of every other ticket issuer on the same store |
| `timeouts.dependency` | `2s` | timeout of each key-set and ticket-store call and of a JWT-mode Check, at most 5s |
| `log.level` | `info` | the lowest level logged |

Secrets come from the environment only, never from the file:

| Variable | Meaning |
| --- | --- |
| `ENVOY_GATEWAY_EXT_AUTHZ_REDIS_PASSWORD` | password of the ticket store (optional) |
| `ENVOY_GATEWAY_EXT_AUTHZ_API_KEY_VALIDATOR_TOKEN` | bearer token sent to the API key validator (optional) |
| `ENVOY_GATEWAY_EXT_AUTHZ_TICKET_RECORD_SECRET` | HMAC key of the ticket records, equal to that of every other ticket issuer on the same store; required with tickets, at least 32 bytes |

<!-- End of the generated part. -->

## Metrics

No metric carries a credential, user or company.

| Metric | Labels | Meaning |
| --- | --- | --- |
| `ext_authz_decisions_total` | `mode` (`jwt`, `api_key`, `public`, `blocked`, `invalid`), `outcome` (`allowed`, `denied`, `unavailable`, `ticket_minted`, `ticket_redeemed`) | Check decisions |
| `ext_authz_denials_total` | `mode`, `reason` | refused requests by a fixed reason, such as `invalid_signature` or `key_set_unavailable` |
| `ext_authz_check_duration_seconds` | `mode` | time to answer a Check |
| `ext_authz_dependency_errors_total` | `dependency` (`key_set`, `api_key_validator`, `ticket_store`) | failed dependency calls |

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
- A dependency outage answers 403, and a ticket store outage 503, as the [end-to-end suite](../../test/e2e/README.md)
  expects. The reasons stay out of the body.
- The ticket mint is a direct answer of the authorization service (status 200), so it needs a route but no backend.
- An empty or missing roles claim sets no `x-user-roles` header rather than an empty one, and the roles are sorted.
- A ticket record that names a consumer is refused: this service has no consumers.

## Development

The code is split by auth mode:

- a shared core answers `Check`, reads the request and builds the answer
- a router package picks the mode from the route metadata
- each credential-checking mode is a package of its own, with its dependency client; the tickets belong to JWT mode

Unit tests drive `Check` over an in-memory gRPC connection, against fakes of every dependency. Fuzz targets cover the
credential parsing, the route metadata, the token verification and the ticket records. The make targets take
`GO_MODULES=services/envoy-gateway-ext-authz` for the Go checks and `IMAGE_MODULE=services/envoy-gateway-ext-authz` for
the image; `make help` lists them.

### Envoy in the loop

`make test/envoy` runs the service behind a real Envoy container, of the version the Envoy Gateway module runs. It
proves what Envoy does with the service's answers:

- which headers reach the upstream
- the mode each route's metadata selects
- the fixed refusals
- fail-closed when the service is down or slow
- the WebSocket upgrade after a ticket redeem
- the requests Envoy refuses before a `Check`

The Envoy configuration in `test/envoy/testdata/` copies what Envoy Gateway renders from the gateway chart. Its
comments name the source of each setting, so a change to the chart's policy changes it too. The dependencies and the
upstream run in the test process.

- Without `ENVOY_IMAGE`, which the make target sets, the tests skip. `go test ./...` passes without Docker.
- On Linux Envoy shares the host network; elsewhere it uses the bridge network. `ENVOY_NETWORK=host` or `bridge`
  overrides the choice.
- `ENVOY_TEST_COUNT` repeats the run.
- CI runs them on every change, so a laptop without Docker can leave them to CI.

### Benchmarks

Benchmarks sit next to the code they measure. They cover `Check` of each mode, the routing, the token verification,
the key lookup under a refresh, the tickets and the reading of a request. The fakes answer in the calling goroutine, so
the numbers measure the service's own work.

```sh
make test/bench GO_MODULES=services/envoy-gateway-ext-authz BENCH_COUNT=6
cp .tools/reports/services-envoy-gateway-ext-authz-bench.txt .tools/reports/old-bench.txt   # change the code, run again
make test/bench-compare OLD=.tools/reports/old-bench.txt NEW=.tools/reports/services-envoy-gateway-ext-authz-bench.txt
```

- `BENCH_TIME` sets the time per benchmark, `1s` by default.
- A comparison needs `BENCH_COUNT` of about 6 on each side before benchstat calls a difference significant.
- A laptop or a shared runner gives the order of magnitude only. CI runs every benchmark once, without a threshold.
