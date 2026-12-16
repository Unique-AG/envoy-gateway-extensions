# Authorization service configuration

The [authorization service](authorization-service.md) reads one YAML file (`--config`, default
`/etc/envoy-gateway-ext-authz/config.yaml`). Keys are lowerCamelCase, like Helm values, so the
[service chart](service-chart-values.md) writes its `config` value through unchanged. Durations are Go durations such as
`2s`.

- An unknown key or an invalid value stops the service at start, with a message that names the key.
- A key in the old kebab case (`jwks-url`) is refused with the name to use instead (`jwksUrl`).

The tables below are generated from the service's configuration declarations, which also give `--help` its reference
and the chart its values schema. The [audience](authorization-service-behaviour.md#audience) and
[transport security](authorization-service-behaviour.md#transport-security) sections explain `jwt.audience` and the
`allowPlaintext` keys.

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
