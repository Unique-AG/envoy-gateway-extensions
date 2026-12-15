# envoy-gateway-ext-authz

The external authorization service Envoy Gateway calls over gRPC (`envoy.service.auth.v3.Authorization/Check`) for
every request on the Gateway. It reads the auth mode the matched route names, authenticates the request by a bearer
token (JWT mode, with single-use WebSocket tickets) or by an API key that the API key validator vouches for (API-key
mode), lets a public route through without an identity or refuses a blocked one, and hands the backend the identity as
request headers. It can run next to the gateway it replaces, against the same identity provider, API key validator and ticket
store, during a migration ([Compatibility with the previous gateway](#compatibility-with-the-previous-gateway)).

The image is built from `Dockerfile` with this directory as the build context: a static binary cross-compiled on the
build platform, on a distroless base without a shell, running as user 65532 and fit for a read-only root filesystem.

## Ports

| Port | Protocol | Serves |
| --- | --- | --- |
| 9001 | gRPC | ext_authz of every mode, and the gRPC health service |
| 9090 | HTTP | `GET /metrics` (Prometheus) |
| 8081 | HTTP | `GET /healthz` (liveness), `GET /readyz` (readiness) |

Each address is a flag (`envoy-gateway-ext-authz --help` lists
them with the configuration reference). After SIGTERM the service turns unready (`/readyz` 503, gRPC health
`NOT_SERVING`), keeps answering for `--shutdown-delay` (5s) so the gateway drops it first, then closes its listeners and
gives the calls in flight of all its servers together at most 10s. A gRPC connection that has not finished its HTTP/2
setup within 5s is closed, so a client that connects and sends nothing cannot hold the shutdown longer. The whole
shutdown therefore takes at most the delay plus 10s, which the pod's termination grace period must exceed.

## Route modes

One SecurityPolicy on the Gateway sends every request to the service with the metadata of the route it matched
(`extAuth.includeRouteMetadata`). A team chooses the mode of its route with an annotation on its own HTTPRoute:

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

Envoy Gateway forwards only annotations whose key starts with `gateway.envoyproxy.io/` and strips that prefix, so the
key carries Envoy Gateway's prefix and the service reads `unique-auth` from
`attributes.route_metadata_context.filter_metadata["envoy-gateway"].resources[0].annotations`. Labels never reach the
service. The prefix belongs to Envoy Gateway: check its own route annotations on every upgrade.

A namespace may use `api-key`, `public` and `blocked` only when `routes.allowedModes` grants them to it; `jwt` needs
no grant, so a configuration without grants allows the JWT mode alone. The rules fail closed:

| Route metadata | Status | Reason (`ext_authz_denials_total`) |
| --- | --- | --- |
| none, or a route without the annotation | JWT mode | |
| a value that is not one of the four, in another case, with blanks or empty | 403 | `invalid_route_mode` |
| more than one route, no route, or a field of another type than Envoy Gateway writes | 403 | `invalid_route_metadata` |
| a mode the route's namespace is not granted | 403 | `mode_not_granted` |
| `blocked` | 403 | `route_blocked` |

A refusal of the routing never falls back to a weaker mode, nor silently to the JWT mode. Its body is the fixed
`{"message":"Forbidden"}`, and the debug log names the route (`namespace/name`). The metadata comes from the proxy's
configuration, never from the request, but the service parses it as unchecked input. Why the mode is an annotation
under one SecurityPolicy is [decision 0010](../../docs/decisions/0010-choose-the-auth-mode-by-an-annotation-on-the-teams-httproute.md).

## Decisions

Every request the service cannot positively authenticate is refused; there is no fall-through to the backend. A Check
always succeeds at the gRPC level, so Envoy sends the service's answer and never applies its own failure policy. The
[request flows](../../docs/concepts/request-flows/README.md) follow a request through the proxy, this service and the
backend in each mode, with diagrams, the failure paths and what each backend receives.

| Situation | Status | Body |
| --- | --- | --- |
| Accepted | request goes on | backend answers |
| Missing, duplicate, malformed, expired or refused credential | 401 | `{"message":"Unauthorized"}` |
| Key set or API key validator unreachable, slow or answering 5xx | 403 | `{"message":"Forbidden"}` |
| Ticket store unreachable on mint or redeem | 503 | `{"message":"Service Unavailable"}` |

Refusals carry `content-type: application/json` and `cache-control: no-store`, and never the reason or any part of the
credential: the reason goes to the metrics and the debug log only. A dependency outage answers 403 rather than 503 so
that a client cannot tell an outage from a refusal and retry into it; only the ticket store answers 503, because a
browser retries the WebSocket ticket flow on its own.

On an accepted request the service sets the identity headers and removes every client copy of them, together with
`x-service-id`, which only callers behind the gateway may set. A header it sets is never also in the remove list, so
the outcome does not depend on the order Envoy applies the two.

| Header | JWT mode | API-key mode | Public |
| --- | --- | --- | --- |
| `x-user-id` | claim `jwt.claims.userId`, `sub` unless set | the request's `x-user-id`, when present | removed |
| `x-company-id` | claim `jwt.claims.companyId`, `urn:zitadel:iam:user:resourceowner:id` unless set | the request's `x-company-id` | removed |
| `x-company-name` | claim `jwt.claims.companyName`, `urn:zitadel:iam:user:resourceowner:name` unless set | removed | removed |
| `x-company-domain` | claim `jwt.claims.companyDomain`, `urn:zitadel:iam:user:resourceowner:primary_domain` unless set | removed | removed |
| `x-user-roles` | roles of claim `jwt.claims.roles`, `urn:zitadel:iam:org:project:<jwt.projectId>:roles` unless set, sorted, without repeats, comma-separated | roles of the API key validator's answer | removed |
| `x-service-id` | removed | removed | removed |

The header names are the contract with the backends and stay the same whatever the claims; see
[Identity claims](#identity-claims). A claim that is missing or not a string leaves its header unset (and removed),
except the user ID, without which the token is refused; a value with a control character refuses the request.

### JWT mode

The token comes from `Authorization: Bearer <token>` (the scheme case-insensitive in its first letter) and from the
`token` query parameter. The distinct values of both must be exactly one token, else 401. The token's `alg` must be
one of `jwt.algorithms` (RS256 unless set, see [Algorithms](#algorithms)), and the token must be signed by a key of the
key set at `jwt.jwksUrl` that fits that algorithm, issued by `jwt.issuer`, within `exp` and `nbf` (with
`jwt.allowedSkew`) and, when `jwt.audience` is set, for that audience. The `token` query parameter stays in the
request.

The key set is fetched on the first request and cached. An unknown key ID fetches it again once the cached copy is older
than `jwt.refetchGrace`, so a key rotation needs no restart; a copy older than an hour is fetched again in any case, so
a withdrawn key stops passing. A failed fetch keeps the cached keys. A fetch runs to `timeouts.dependency` even when the
request that started it is cancelled, so a dropped request never counts as a failed fetch. Only signing keys (`use`
empty or `sig`) that fit an accepted algorithm are used: RSA keys of at least 2048 bits, and EC keys whose point lies
on their curve. When `jwt.jwksHostHeader` is set, the fetch sends `Forwarded: host=<value>`, for an identity
provider that serves its keys by host name behind an in-cluster address. The key set is the trust anchor of every token,
so it must come over https: anyone who could change a plaintext answer could sign tokens of their own. A redirect is
followed only to the same host and never from https to http. `jwt.allowPlaintext` permits an `http` URL, for a network
nobody else can read or write.

Why the key set is handled here, and not by a JWKS library or by Envoy Gateway's own JWT validation, is in
[decision 0009](../../docs/decisions/0009-keep-the-key-set-handling-in-the-service.md).

#### Algorithms

`jwt.algorithms` lists the signature algorithms a token may use; the default is RS256 alone, and the service logs the
list in effect at start. Each key verifies only the algorithms that fit its type and curve:

| Key in the key set | Algorithms |
| --- | --- |
| RSA, at least 2048 bits | RS256, RS384, RS512 |
| EC on P-256, P-384, P-521 | ES256, ES384, ES512 in that order, one per curve |

A key that names its own `alg` verifies only that one, and only when it is listed. A token whose `alg` does not fit
the key it names, such as an ES256 token naming an RSA key, is refused as `unexpected_algorithm`, so a key never
verifies a token of another algorithm. To move the identity provider to another algorithm without locking anyone out,
list both the old and the new one for as long as tokens of the old one are still valid, then remove the old one.

The list is closed, and any other value stops the start. HMAC (HS256 and its kin) is not offered because it would turn
the published key set into a signing secret, and `none` is no signature at all. RSASSA-PSS and EdDSA are left out until
an identity provider needs them.

#### Identity claims

`jwt.claims` names the token claims the identity headers are read from. Its defaults are the claims of a Zitadel
token, so set it only for an identity provider with another layout; the service logs the names in effect at start.

- `jwt.claims.roles` is the full name of the roles claim. `{projectId}` in it, at most once, stands for
  `jwt.projectId`; while `jwt.projectId` is unset, a roles claim with the placeholder sets no `x-user-roles`. A name
  without the placeholder needs no project.
- The roles claim may be an object, whose keys are the roles, or an array of strings; other entries of an array are
  skipped, and a value of any other type sets no roles. Both shapes give the same header for the same roles: sorted and
  without repeats. An empty role, or one with a comma or a control character, refuses the token.
- A name is never empty and holds no blank or control character, and no claim but the roles claim takes a
  placeholder; any other value stops the start with an error that names the key.
- A WebSocket ticket stores the identity read at the mint, so a redeem needs no claim names.

#### Audience

Without `jwt.audience` the service accepts every token the issuer signs: ID tokens and tokens issued for any other
client or project of the same identity provider become credentials for the protected routes. The check is optional only
so that a deployment that never checked the audience keeps working when it moves to this service, and the service logs
a warning at start while it is not set. Set it to the audience the identity provider writes into the tokens of the
applications behind the gateway.

### WebSocket tickets

A browser cannot send an `Authorization` header with a WebSocket upgrade, so it trades its token for a short-lived,
single-use ticket and puts that in the upgrade URL. Tickets are on when `ticket.redisAddr` or
`ticket.redisClusterNodes` is set.

- **Mint**: a `POST` whose path ends in `ticket.mintPathSuffix` with a valid token (as above) is answered by the
  service itself, with status 200 and `{"ticket":"<ticket>","expires_in":<ticket.ttl in seconds>}`; it never reaches a
  backend. The ticket is 32 random bytes, base64url without padding.
- **Redeem**: a request with a `ticket` query parameter is decided by the ticket alone, never by a token next to it.
  The path must equal one of `ticket.redeemPaths` or end in one of `ticket.redeemPathSuffixes`, the request must be
  a WebSocket upgrade (`Upgrade: websocket`, `Connection` containing `upgrade`), and, when `ticket.allowedOrigins` is
  set, its single `Origin` must be one of them. The ticket is taken from the store in one atomic step, so it works
  once. The request goes on with the identity of the minting token and without the `ticket` query parameter.

The store is Redis. A ticket is stored under `<ticket.keyPrefix><hex SHA-256 of the ticket>` with
`SET ... EX <ttl> NX` and redeemed with `GETDEL`, so the store never holds a usable ticket. The connection is TLS,
verified for the host it dials against `ticket.redisCaFile` or the system roots, because it carries the
store's password and the identities of the records; `ticket.allowPlaintext` turns TLS off. The value is
`{"r":"<record>","m":"<MAC>"}`: the record is a JSON object with `user_id`, `company_id`, optional `company_name`,
`company_domain` and `user_roles` (array of strings) and `exp` (Unix seconds); the MAC is the hex HMAC-SHA256, keyed
with the ticket record secret, of `<hex SHA-256 of the ticket>.<record>`. A record with a bad MAC, past its `exp`,
with a field of the wrong type or naming a consumer (`consumer_id`) is refused.

#### Store topologies

The service logs at start which topology it uses (`ticket store`), never the password.

- **One endpoint** (`ticket.redisAddr`): a single node, or the Service that always points at the primary of a
  replication. During a failover, puts and takes fail with 503 until that address reaches the new primary.
- **Redis Cluster** (`ticket.redisClusterNodes`): the seed nodes, of which one reachable is enough. The client learns
  the slot map, follows `MOVED` and `ASK` redirects and sends every command to the primary of the key's slot. TLS is
  verified per node for the name the node announces, so its certificate must carry that name; every node takes the
  same password and user, and a cluster has database 0 only. A primary that does not answer fails the tickets of its
  slots (503 within `timeouts.dependency`), the other slots keep working.

Not supported: Sentinel (point `ticket.redisAddr` at the primary-following Service instead) and reads from replicas,
because a ticket must be taken exactly once, from its primary.

### API-key mode

The key comes from `Authorization: Bearer <key>` and from the `apiKey` query parameter; the distinct values must be
exactly one key. The request must carry exactly one `x-app-id` and one `x-company-id` and at most one `x-user-id`,
else 401. The service then asks the API key validator:

```text
GET <apiKey.validatorUrl>/api-keys/validate?company-id=<x-company-id>&app-id=<x-app-id>&api-key=<key>[&user-id=<x-user-id>]
Accept: application/json
Authorization: Bearer <ENVOY_GATEWAY_EXT_AUTHZ_API_KEY_VALIDATOR_TOKEN>    (only when set)
```

The query carries the caller's key, so `apiKey.validatorUrl` must be https unless `apiKey.allowPlaintext` is
set. 200 accepts the key; 408 and 429 are an outage (403), any other 4xx refuses it (401); anything else, a timeout or a
redirect is an outage (403). The `roles` field of a 200 answer becomes `x-user-roles`: a string as it is, an array of
non-empty strings without commas joined with commas; missing, `null` or empty sets no header, and any other shape is
logged and sets no header either.

The service accepts the key from the query and, by default, removes it there (`apiKey.stripQueryKey`), so the backend
does not see it in its URL and its logs. An allowed request goes on without every `apiKey` parameter: the service sets
the request target (`:path`) it sends on, leaving the path and the other parameters as the client wrote them, and
drops a `?` that would end up empty. A key in the header leaves the target alone, and the switch touches no other mode
and no refused request. This differs from Kong, which forwards the key: a backend that reads the key from its own
query needs `apiKey.stripQueryKey: false`.

### Transport security

Every connection to a dependency is encrypted by default: the key set and the API key validator over https, the ticket
store over TLS. Each has an opt-out, `jwt.allowPlaintext`, `apiKey.allowPlaintext` and `ticket.allowPlaintext`.
A connection without TLS sends credentials and records unencrypted: the API keys and the API key validator token, the
ticket store's password and the identities in the ticket records, and a key set that anyone on the path could replace
with keys of their own. Use an opt-out only on a trusted, access-controlled network, such as a cluster whose pod traffic
is otherwise protected or isolated by network policy, or a local development cluster; everywhere else TLS or an encrypted tunnel
is required. At start the service logs a warning for each connection that runs without TLS, naming the connection and
the key that allows it, never its address.

## Configuration

One YAML file (`--config`, default `/etc/envoy-gateway-ext-authz/config.yaml`) with lowerCamelCase keys, the style of
Helm values and Kubernetes objects, so a chart writes its values through unchanged. An unknown key or an invalid value
stops the service at start with a message naming the key; a key in the kebab case of earlier versions (`jwks-url`) is
refused with the name to use instead (`jwksUrl`). Durations are Go durations such as `2s`.

The tables below are generated from the declarations in `internal/config/config.go`, which also give `--help` its
reference and the chart its values schema. The [audience](#audience) and [transport security](#transport-security)
sections explain `jwt.audience` and the `allowPlaintext` keys.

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
| `apiKey.stripQueryKey` | `true` | remove the apiKey query parameter from an allowed request before it goes to the backend; false forwards it, as Kong does, so the backend sees the key in its URL |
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
| `routes.allowedModes` | none | route namespace to the modes besides jwt its routes may choose with the annotation gateway.envoyproxy.io/unique-auth; jwt is always allowed, and a route that chooses a mode its namespace is not granted is refused |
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
| `ext_authz_denials_total` | `mode`, `reason` | refused requests by a fixed reason, such as `invalid_signature`, `key_set_unavailable` or `mode_not_granted` |
| `ext_authz_check_duration_seconds` | `mode` | time to answer a Check |
| `ext_authz_dependency_errors_total` | `dependency` (`key_set`, `api_key_validator`, `ticket_store`) | failed dependency calls |

The `mode` label is the mode a request was decided in: a refusal for a mode the namespace is not granted counts under
that mode, and `invalid` labels a request whose route names no valid mode. The Go runtime and process metrics are
exported as well.

## Compatibility with the previous gateway

The service replaces the authentication of the two Kong plugins that protected these routes before. Both gateways can
run side by side against the same identity provider, API key validator and ticket store, so the service keeps the
plugins' contract:

- The `Authorization` header is read with optional spaces and the scheme's first letter in either case, and a query
  parameter with a malformed escape keeps its raw text, so a credential in it still counts. The `token` query
  parameter stays in the request.
- With the default `jwt.algorithms`, a token must be RS256 and signed by an RSA key, as the plugins required.
- A ticket minted on one gateway is redeemed on the other: both use the same Redis store, the same key layout and
  `ticket.keyPrefix`, the same commands, record layout and HMAC (see [WebSocket tickets](#websocket-tickets)), and the
  same ticket record secret. The lifetime bounds of `ticket.ttl` are the plugin's, so both can share one setting.

It differs from the plugins in these points:

- A dependency outage answers 403 and an outage of the ticket store 503, as the gateway's black-box suite expects
  ([test/e2e/README.md](../../test/e2e/README.md)); the reasons stay out of the body.
- The ticket mint is a direct answer of the authorization service (status 200), so it needs a route but no backend.
- An empty or missing roles claim sets no `x-user-roles` header rather than an empty one, and the roles are sorted.
- A ticket record naming a Kong consumer is refused: this service has no consumers.

## Development

The code is split by auth mode: a shared core answers `Check`, reads the request and builds the answer, a router package
picks the mode from the route metadata, and each credential-checking mode is a package of its own that implements the
core's decider and holds its dependency client; the WebSocket tickets belong to the JWT mode. Unit tests drive `Check`
over an in-memory gRPC connection against fakes of the identity provider, the API key validator and the ticket store;
fuzz targets cover the credential parsing, the route metadata, the token verification and the ticket records. The make
targets take `GO_MODULES=services/envoy-gateway-ext-authz` for the Go checks and
`IMAGE_MODULE=services/envoy-gateway-ext-authz` for the image build and scan; `make help` lists them.

### Envoy in the loop

`make test/envoy` runs the service in the test process behind one Envoy container, the proxy version the Envoy Gateway
module runs, to prove what Envoy does with the service's answers: which headers reach the upstream, the mode each
route's metadata selects, the fixed refusals, fail-closed when the service is down or slow, the WebSocket upgrade after
a ticket redeem, and the requests Envoy refuses before a `Check`. The static bootstrap in `test/envoy/testdata/` copies
what Envoy Gateway renders from the umbrella chart's SecurityPolicy and from the routes' annotations; its comments name
the source of each setting, so a change to that policy changes it too.
The identity provider, the API key validator and the upstream run in the test process as well.

Without `ENVOY_IMAGE` (which the make target sets) the tests skip, so `go test ./...` passes without Docker; with it
set and no Docker, they fail. On Linux Envoy shares the host network; elsewhere it runs on the bridge network and
reaches the test process through `host.docker.internal`. `ENVOY_NETWORK=host` or `bridge` overrides the choice, and
`ENVOY_TEST_COUNT` repeats the run. The service's workflow runs them on every change, so a laptop without Docker can
leave them to CI.

### Benchmarks

Benchmarks sit next to the code they measure: `Check` of each mode over the in-memory gRPC connection, allowed and
refused; the routing by the route metadata; the token verification with a cached key and with a key ID that fetches
the key set again; the cached key lookup of many parallel Checks while a refresh runs; the ticket mint and redeem against miniredis and the in-memory
store; and the reading of a request and its credentials, typical and near the proxy's header limit. The identity
provider and the API key validator answer in the calling goroutine, so the numbers hold the service's own work.

```sh
make test/bench GO_MODULES=services/envoy-gateway-ext-authz BENCH_COUNT=6
cp .tools/reports/services-envoy-gateway-ext-authz-bench.txt .tools/reports/old-bench.txt   # change the code, run again
make test/bench-compare OLD=.tools/reports/old-bench.txt NEW=.tools/reports/services-envoy-gateway-ext-authz-bench.txt
```

`BENCH_TIME` sets the time per benchmark (`1s` unless set); a comparison needs `BENCH_COUNT` of about 6 or more on
each side before benchstat reports a difference as significant. Numbers from a laptop or a shared runner give the order
of magnitude only, and CI runs every benchmark once (`BENCH_TIME=1x`) to prove they still run, without a threshold.
