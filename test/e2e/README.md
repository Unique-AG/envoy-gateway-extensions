# Gateway e2e tests

Black-box Go tests that send real requests through an API gateway and check what a
gateway must keep doing:

- identity headers from JWTs
- WebSocket tickets
- API keys
- streaming
- timeouts
- size limits
- CORS
- block lists
- metrics
- the network policy contracts
- behaviour across nodes during restarts, pod kills and drains

The suite knows nothing gateway-specific. It needs only environment
variables, so the same `go test` runs against the kind sandbox or a managed cluster.

The module has two test levels:

- the unit tests of its helpers: `make test/unit`, no cluster
- the e2e tests themselves: `make sandbox/start` for the whole chain, `make test/e2e` against a running sandbox

## Layout

| Package | Tests | Request type |
| --- | --- | --- |
| `jwt` | T-01 to T-06, T-54 | identity headers from a JWT, and a token without the company claims |
| `ticket` | T-07 to T-10, T-45, T-48, T-49 | single-use WebSocket tickets, GraphQL subscriptions, the Socket.IO polling start, the ticket store's replication and cluster |
| `apikey` | T-11 to T-13, T-53, T-55 | API keys, versioned routes, the key in the query at the backend, and empty or repeated identity headers |
| `noauth` | T-14, T-20 to T-22, T-44, T-56 | scoped routes, web apps, CORS, block list, redirects, the opt-out routes, `Strict-Transport-Security` on every answer |
| `streaming` | T-15 to T-17 | SSE, long calls, upstream keep-alive |
| `limits` | T-18, T-19, T-42 | upload and header size, the limits actually reached, the opt-in soak |
| `gatewaywide` | T-23 to T-26, T-41, T-46 | probes, client IP, metrics, network policy of the backends and of the authorization service, the latency cost of authentication |
| `bypass` | T-43 | header and path tricks on every route family |
| `nodelevel` | T-27, T-28, T-34 to T-38, T-47 | key rotation, unreachable dependencies, cross-node traffic, replica spread, restart, pod kill, drain, restart of the authorization service under load |
| `authmode` | T-50, T-51, T-57 | the auth mode a route chooses with an annotation of its own: the mode follows the annotation, an unknown value is refused, and a GRPCRoute is decided like an HTTPRoute |
| `coexistence` | T-39, T-40 | two gateways side by side: the same identity on both, tickets across them, the traffic shift and its rollback |
| `kindconfig` | | the kind config chart of the sandbox |
| `internal/sandbox` | | environment, dial path, CA, readiness wait, known findings, backend contract |
| `internal/cluster` | | client-go topology and disruption actions for `nodelevel` |

`internal/sandbox/contract.go` is the one place that names the sandbox routes,
the identities and API keys of the mock services and the JSON the dummy backend
(`test/mock-services/`) answers with. Change both sides together.

## Running

In the sandbox, `make test/e2e` sets every variable from the modules'
`e2e.env` and runs the black-box packages, then `limits`, `coexistence` and `nodelevel`, each on its own
(`GO_TEST_FLAGS=-short` skips the long tests). Tilt's `e2e` resource runs that
target, with `-short` for `E2E_DEPTH=short` (the default) and without it for
`E2E_DEPTH=full`.

Standalone:

```sh
eval "$(make -s test/e2e-env)"   # from the repository root; takes the settings like any target
cd test/e2e
go test -timeout 60m -short $(go list ./... | grep -v -e '/nodelevel$' -e '/coexistence$' -e '/limits$')   # quick run, long tests skipped
go test -timeout 60m -short ./limits/                                                                      # large uploads, on their own
go test -timeout 60m -short ./coexistence/                                                                 # two gateways, on its own
go test -timeout 60m -short ./nodelevel/                                                                   # node-level last, on its own
```

`make -s test/e2e-env` prints one `export` line with every variable `make test/e2e` sets, from the settings and the
modules' `e2e.env`, so it matches the settings you pass it. Drop `-short` from both commands for the full run.

The node-level tests restart, kill and drain gateway and backend pods, and the `limits` uploads of 500 MiB stall
streams through the same gateway, so run them after the other packages and never in parallel with them
(`go test ./...` runs packages concurrently). A gateway that closes T-10's idle WebSocket early finishes the full suite in
about 7 minutes. One that keeps it open takes about 20, because T-10 then waits
15.5 minutes.

`-short` skips the long tests; each says so in its skip message.

The unit tests of the helpers need no cluster: `go test ./internal/... ./kindconfig/`, or from the repository root
`make test/unit GO_MODULES=test/e2e` and `make test/cover GO_MODULES=test/e2e` (packages and floor set in
`module.mk`). The unit
tests run in parallel (`t.Parallel()`); the black-box tests stay serial, because they share one gateway, one identity
provider and the node-level disruptions.

## Environment

| Variable | Required | Meaning |
| --- | --- | --- |
| `GATEWAY_DOMAIN` | yes | base domain; hosts `api.`, `app.`, `id.`, `docs.` and the apex derive from it. Without it the suite stops with one message. |
| `GATEWAY_HOST_SERVICES`, `GATEWAY_HOST_WEB`, `GATEWAY_HOST_IDP`, `GATEWAY_HOST_DOCS` | no | override the derived services, web, IdP and docs hosts; in the sandbox `make` exports all four from the `SANDBOX_HOST_*` settings |
| `GATEWAY_PORT` | no | HTTPS port in the URLs, default 443 |
| `GATEWAY_ADDR` | no | `host:port` dialled for every host |
| `GATEWAY_FALLBACK_ADDR` | no | dialled when `api.<domain>` does not resolve |
| `GATEWAY_CA_SECRET` | no | kind sandbox only: `namespace/name` of a Secret whose `ca.crt` key verifies the gateway. The Kubernetes API has no per-key read, so the read returns every key of the Secret (the dummy CA's `tls.key` too); only `ca.crt` is used. Refused unless `E2E_KUBE_CONTEXT` starts with `kind-` |
| `GATEWAY_CA_FILE` | no | PEM file with the CA, for a managed cluster or any other cluster than the sandbox |
| `GATEWAY_HOST_MCP` | no | host of the opt-out and protected routes on a short host (T-43, T-44), default `short.<domain>` |
| `GATEWAY_METRICS_URL` | no | Prometheus endpoint of the gateway for T-25 |
| `GATEWAY_SECURITY_METRIC_PATTERN` | no | regular expression of the series name that counts refusals, default `security`; T-25 needs it to rise |
| `GATEWAY_SECURITY_METRIC_PODS`, `GATEWAY_SECURITY_METRIC_PORT`, `GATEWAY_SECURITY_METRIC_PATH` | no | where the refusal counter lives when it is not on `GATEWAY_METRICS_URL`: `namespace/label-selector` of the pods, their metrics port and path (default `/metrics`); the suite reads each pod through the API server, so it needs `E2E_KUBE_CONTEXT` |
| `E2E_SOAK_DURATION` | no | seconds the opt-in soak of T-42 holds its connections; unset skips it |
| `E2E_KNOWN_FINDINGS` | no | test IDs of known gateway gaps (see below) |
| `E2E_CAPABILITIES` | no | for example `cilium-network-policy`, needed by T-26, T-46 and the black-holed cases of T-28, `mock-idp`, which selects the token source (see below), and `coexistence`, two gateways that serve the same routes (T-39, T-40) |
| `GATEWAY_IDP_ISSUER` | no | the `iss` of the identity provider's tokens, default `https://<IdP host>`; the alg-none token of T-02 carries it |
| `GATEWAY_IDP_SERVICE`, `GATEWAY_IDP_HEALTH_PATH` | no | `namespace/name` of the identity provider's Service and a path that answers 200 on its port, for T-34 and the key-set cases of T-28 |
| `GATEWAY_IDP_CLIENTS_SECRET` | no | kind sandbox only: `namespace/name` of the Secret whose `clients.json` key holds the machine users' client credentials. Refused unless `E2E_KUBE_CONTEXT` starts with `kind-`, as for `GATEWAY_CA_SECRET` |
| `GATEWAY_IDP_CLIENTS_FILE` | no | the same JSON as a file, for any cluster other than the sandbox |
| `E2E_KUBE_CONTEXT` | no | kube context for T-26, T-28, T-34 to T-38, T-46 to T-51 and `GATEWAY_CA_SECRET` |
| `GATEWAY_WORKLOAD` | no | `namespace/name` of the gateway Deployment (T-35 to T-38); T-46 places the stand-in for a proxy in its namespace |
| `GATEWAY_POD_SELECTOR` | no | label selector of the gateway pods (T-34 to T-38); its `label=value` pairs also label the stand-in for a proxy of T-46 |
| `GATEWAY_AUTHZ_SERVICE` | no | `namespace/name` of the Service of the external authorization service the gateway calls, if it has one (T-46) |
| `GATEWAY_AUTHZ_WORKLOAD` | no | `namespace/name` of that service's Deployment (T-47) |
| `GATEWAY_TICKET_REDIS_TOPOLOGY` | no | `single`, `replication` or `cluster`: the Redis behind the tickets; T-48 needs `replication`, T-49 `cluster`, and each skips otherwise |
| `GATEWAY_TICKET_REDIS_PODS` | with the topology | label selector of the store's pods, listed in every namespace; the suite runs `redis-cli` in them through the API server, which must authenticate on its own (`REDISCLI_AUTH`) |
| `E2E_READY_TIMEOUT` | no | readiness wait and reconnect limit, default 90 s |
| `GATEWAY_PRIMARY_ADDR`, `GATEWAY_SECONDARY_ADDR` | with `coexistence` | `host:port` that reaches only the primary or only the secondary gateway (T-39, T-40) |
| `GATEWAY_ROUTE_MODE_ANNOTATION` | no | the annotation key a route chooses its auth mode with (`jwt`, `api-key`, `public`, `blocked`); unset skips T-50, T-51 and T-57, for a gateway that reads no such annotation |
| `GATEWAY_API_KEY_QUERY_STRIPPED` | no | `true` when the gateway removes the `apiKey` query parameter before the backend, `false` when it forwards it; unset skips T-53, for a gateway that cannot remove it; `make` sets it from `API_KEY_STRIP_QUERY` (default `true`) for the Envoy Gateway module and for the combined module, where T-53 dials the secondary gateway |
| `GATEWAY_STRICT_IDENTITY` | no | `true` when the gateway refuses with 401 a token without the company claims (T-54) and a key request with an empty `x-user-id` or a repeated `x-app-id` or `x-company-id` (T-55); unset or `false` skips both, for a gateway that passes or fails them; the Envoy Gateway module's `e2e.env` sets it |
| `GATEWAY_ROUTE_PARENT` | no | `namespace/name` of the Gateway the routes of T-50, T-51 and T-57 attach to; `make` sets it to the sandbox Gateway |
| `GATEWAY_GRPC_ROUTES` | no | `true` when the gateway decides a GRPCRoute like an HTTPRoute; unset or `false` skips T-57; the Envoy Gateway module's `e2e.env` sets it |
| `GATEWAY_SHIFT_COMMAND` | no | command, split on spaces, that moves new connections on the default dial path; the suite appends `<primary>/<secondary>` in percent (T-40) |

Without `GATEWAY_CA_SECRET` or `GATEWAY_CA_FILE` the system roots verify the
gateway. There is no option to skip TLS verification.

### Token source

With the capability `mock-idp` the IdP mock service mints every token, the bad ones included. Without it, the suite
asks a real identity provider (Zitadel) for a token by client credentials at `<IdP host>/oauth/v2/token`. It asks for
the project audience, the project roles and the resource owner claims. Zitadel grants a user one role set per project.
So each role set a test asks for belongs to a machine user of its own (`MachineUsers` in
`internal/sandbox/contract.go`). The identity provider module provisions the same users. A token request that no machine user matches fails the test.

The suite forges the tokens a real identity provider never mints from a valid one: HS256 keyed with the published
key, a signature by a key it never published, and alg none. The cases that need the identity provider's private key
or its cooperation run only with the mock (next section).

### Dial path

Before the first test the suite resolves `api.<domain>` once and logs the
path it uses: `dns`, `addr` (`GATEWAY_ADDR`) or `fallback` with the reason.
The domain may have no public DNS at all, and DNS-rebind protection in corporate
or home routers may drop answers that point at 127.0.0.1. With the fallback every connection
goes to `GATEWAY_FALLBACK_ADDR`. The URL, the Host header and the TLS
ServerName stay those of the requested host, so routing and certificates are
tested as with DNS.

### Readiness

The suite polls `api.<domain>/sandbox-echo/probe` until it answers 200 or
`E2E_READY_TIMEOUT` passes. Gateways answer 503 for a few seconds after they
report their Gateway as Programmed; the wait absorbs that.

## Known findings

Every test runs its checks through a recorder. Only the checks of a documented
insecure outcome record with `Findingf`; every other check, a transport error,
an unexpected status and a panic record a plain failure. When
`E2E_KNOWN_FINDINGS` lists the test:

- a test with `Findingf` failures only is skipped with
  `known finding T-xx: <first one>`, so the gap stays visible in every run;
- any plain failure fails the test, listed or not, and a skip never hides a
  failure recorded before it;
- a passing test fails with `remove T-xx from the known findings`, so the list
  cannot rot.

| Test | Only outcome that may be a known finding |
| --- | --- |
| T-05 | a client copy of an identity header reaches the backend on the API-key, scoped or frontend route (never the JWT route, never `x-user-roles` on the API-key route) |
| T-10 | the idle WebSocket closes before 15 minutes |
| T-15 | the SSE events arrive buffered |
| T-17 | a request after the idle phase gets 502 |
| T-22 | over HTTP/1.1 the Upgrade reaches the web app: 101, the header at the app, or no answer within 20 s. A refusal of the upgrade with 4xx at the gateway passes |
| T-24 | the leftmost `X-Forwarded-For` at the backend is the spoofed value (never `X-Real-IP`) |
| T-28 | no answer within 10 s while a dependency is unreachable (never an answer that reaches the backend) |
| T-43 | an alternative spelling gets past a rule that names the exact one, in exactly three ways: a header name spelled with underscores that reaches the backend; a form of the blocked path that a valid token gets served by a route the token opens; a climb out of an open prefix, without credentials, that the gateway forwards unresolved (`..%2f`, `..;/`) so that the backend would resolve it to a protected path. A gateway that resolves the climb itself and sends it to the protected route, any other header spelling (case, duplicate) and any other way of reaching the resource fail the test |
| T-45 | the Socket.IO polling start without an Upgrade reaches the backend and the ticket is mishandled: it stays in the backend's query, the identity is not the minting user's, or the same ticket also opens the upgrade |

Only these IDs may be listed; any other ID is rejected at start.
A gateway module lists its gaps in its `e2e.env` with a one-line reason in
its README. Tests skip on their own only when an optional input is missing,
and the skip message names it.

## Assertions worth knowing

- Rejections (T-02, T-07, T-11, T-12) require the exact status: 403 for a token of
  the trusted issuer with an algorithm that is not allowed, 401 for every other
  refused credential. They also require a short generic body that neither names the reason nor
  echoes the credential. And they require that the backend was not reached.
- T-11 and T-12 require 401 for a key the API key validator refuses. The sandbox
  validator answers such a key with 422, and an app without a key with 404, as the
  real one does.
- Ticket minting (T-07) needs a JWT. The allowed Origin is enforced when the
  ticket is redeemed. T-08 refuses each of these with 401: a disallowed or missing Origin, a replay, an unknown
  ticket and a ticket older than its 20 s lifetime.
- On API-key routes `x-user-id` and `x-company-id` are inputs of the key
  check, so T-05 checks only the other identity headers there.
- T-24 fails when either `X-Real-IP` or the leftmost `X-Forwarded-For` at the
  backend is a value the client sent.
- T-03, T-11 and T-12 log whether the backend saw the token or API key in the
  query or `Authorization`; the contract does not say yet whether it may.
- T-25 scrapes through 16 kept-open connections, because counters live per
  replica and a Service keeps each connection on one pod. The status-code,
  latency and bandwidth series must each rise; their names come from the live
  scrape. The refusal counter is the series matching
  `GATEWAY_SECURITY_METRIC_PATTERN` on the same scrape, or, with
  `GATEWAY_SECURITY_METRIC_PODS`, the sum over the pods that serve it. The scrape repeats for up to 30 s,
  because a proxy may publish its histograms only when it flushes its
  statistics.
- T-41 sends 2000 pairs of requests: one to a JWT route and one to a route
  without authentication, GET and a 1 KiB POST alternating. It logs p50, p90
  and p99 of both, and the difference. Only a failed request fails the test; the
  numbers are a measurement of the machine the sandbox runs on, not a limit.
  With `coexistence` it measures each gateway on its own address.
- T-42 requires a 124 KiB header to reach the backend. A 140 KiB one must be
  refused (431, or 400) without reaching it. Outside `-short` it also requires an SSE
  stream with 300 s of silence between events. The upload part sends 1 GiB, then
  2 GiB, to a route whose backend accepts 4 GiB. The first must pass; the
  second is logged as the largest upload the gateway sustained.
- T-43 sends raw requests, so the request target and the header names arrive as
  written. A request counts as served when the backend answers for the
  resource of a protected or blocked route. The suite compares the path the backend received after decoding it,
  stripping `;` parameters and fragments and cleaning dot segments. The resource of each route is the path an
  authenticated request to it shows at the backend. The forms are the path spellings of the JWT, API-key,
  blocked and protected-MCP routes, and the climbs from the open prefixes, in
  the gateway's paths and in the backend's. A server error (5xx) is no
  refusal and fails the test. With valid credentials,
  `x-service-id` and the identity headers a client sends in upper case, mixed
  case, with underscores or twice must not reach the backend as the client wrote
  them. On the routes without authentication the client copies are logged only.
- T-44 requires the opt-out routes (MCP host, SCIM, webhook, `.well-known`) to
  answer with no credentials, with a malformed token and with a valid one. The
  backend must see the rewritten path. The protected route on the same host
  and the JWT routes stay protected.
- T-45 logs the outcome of the polling start (refused at the gateway, or
  reached the backend) and of the upgrade with the same ticket.
- T-11 and T-12 send a spoofed `x-user-roles` with keys whose API key validator
  answer has no roles or roles of the wrong shape; the copy must not reach the
  backend.
- T-14 requires that DELETE, PUT and the CORS preflight on the scoped path do
  not reach the backend and that the preflight gets the CORS answer; HEAD is
  logged only. T-20 requires `Access-Control-Allow-Credentials` not `true`. It asks
  for the headers the browser apps send, among them `x-app-id`, `traceparent` and
  `mcp-session-id`; each must be named in `Access-Control-Allow-Headers` or covered
  by `*`, and `authorization` must be named.
- T-16 needs about 2.5 minutes. On the default route it requires: an event stream of 144 s that keeps
  sending arrives whole; a stream that falls silent for 75 s after its first event ends 55 to 70 s after it;
  a 120 s upload that keeps sending gets 200; and the 75 s POST gets 504 55 to 70 s after it was sent.
- T-17 relies on the sandbox backend resetting a keep-alive connection reused
  after 75 s idle (`MOCK_IDLE_TIMEOUT` of the services): a gateway that keeps
  idle upstream connections longer answers 502.
- T-27 rotates the identity provider's key in place, so no pod change makes the
  gateway reload; tokens of the new key must pass within 30 s.
- T-28 stops each dependency (refused at once) and, with
  `cilium-network-policy`, black-holes it with a NetworkPolicy; the gateway
  must refuse a credential only that dependency can decide within 10 s.
- T-46 opens a TCP connection, sending nothing, to every port of `GATEWAY_AUTHZ_SERVICE`. It does so from three
  short-lived pods:
  - a stand-in for a proxy, in the namespace of `GATEWAY_WORKLOAD` with the labels of `GATEWAY_POD_SELECTOR`. It must
    reach every gRPC port: appProtocol `kubernetes.io/h2c` or `grpc`, else a name `grpc` or `grpc-*`.
  - a pod without labels in the same namespace
  - a pod with those labels in the backends' namespace

  The last two must reach no port. Three checks come first, so a refusal cannot be a broken probe, a pod without
  network or a closed port:
  - Every probe pod must reach the API server's Service.
  - A metrics port must answer `/metrics` through the API server's pod proxy.
  - Both modes must answer through the gateway.

  The stand-in fails the test when a Service of its namespace would select it. A port the
  stand-in reaches beyond the gRPC ports, a scraper the policy admits on the metrics port, is logged, not checked.
- T-47 sends 20 JWT and 20 API-key requests a second through the gateway while the authorization service restarts.
  It restarts it twice: once by a rolling restart, once by deleting a Ready pod outside worker 1. The requests keep
  going until the replaced pods are gone and as many pods as replicas are Ready again. Every failed request fails the test; it logs per mode the
  requests, the failures by status and the longest time without a successful answer. It needs
  `GATEWAY_AUTHZ_WORKLOAD` with at least 2 replicas (it skips otherwise, naming both), and no gateway replica count:
  the proxies stay as they are.
- T-48 and T-49 look inside the ticket store with `redis-cli` in the pods of `GATEWAY_TICKET_REDIS_PODS`, whose roles
  they read with `ROLE`. T-48 requires one primary and a replica whose master link is up. It finds the record of a new
  ticket among the keys the primary gained, and waits up to 10 s for every replica to hold it. T-49 requires
  `cluster_state:ok` on every primary, mints 12 tickets with one token, requires their records on at least two
  primaries and then redeems each ticket once and refuses its replay.
- T-50 and T-51 create an HTTPRoute each on a host of the wildcard listener. They change its mode annotation while it
  lives, and delete it at the end. After each change they wait for the answer that shows the new mode
  (`E2E_READY_TIMEOUT`). Both route to the echo app in `apps`.
  T-50 requires that the backend of a public route gets no client copy of an identity header or `x-service-id`. The
  gateway must answer the CORS preflight in every mode, blocked included.
  T-51 tries each of these values after the route was public, so every 403 shows that value:
  - another case of a mode name
  - an old name
  - a typo
  - `api_key`
  - the empty value
- T-57 creates a GRPCRoute on a host of the wildcard listener to the echo app's gRPC health service and calls it over
  TLS. Without an annotation a call without credentials must end with `UNAUTHENTICATED` and a valid token with `OK`,
  the user's `x-user-id` echoed back. Annotated `blocked`, a valid token must end with `PERMISSION_DENIED`; annotated
  `public`, a call without credentials must succeed and a client's `x-user-id` must not reach the backend.
- T-54 and T-55 require 401 and that the backend was not reached. T-54 uses the mock's `no-company` token. T-55 sends
  the valid key with an empty `x-user-id`, with `x-app-id` twice and with `x-company-id` twice.
- T-53 sends the key in the query, in the query and the header, and in the header only. Other parameters come in
  odd encodings. The backend's query must hold the `apiKey` parameter exactly when `GATEWAY_API_KEY_QUERY_STRIPPED` is
  `false`. Every other parameter must arrive byte for byte as sent, either way. The sandbox
  starts with the key removed, so that variant runs by default and the forwarding variant only after
  `API_KEY_STRIP_QUERY=false`; the other one is logged as not run. A gateway module that cannot remove the key leaves
  the variable unset, so T-53 skips there.
- T-10 sets a 2-minute token lifetime with the mock; a real identity provider sets its own, so the expiry during the
  idle phase is logged as not applicable there.

## Soak

`TestT42Soak` is the long run: a request that stays open as long as the soak,
an active WebSocket with an echo every 30 s and an idle one. Run it by hand,
with a Go timeout longer than the soak, against a running sandbox; it skips
with a message naming `E2E_SOAK_DURATION` when that is unset:

```sh
eval "$(make -s test/e2e-env GATEWAY=<gateway>)"
cd test/e2e && E2E_SOAK_DURATION=1800 go test -count=1 -v -timeout 40m -run TestT42Soak ./limits/
```

The slow request is held for the shorter of the soak and 59.5 minutes. The
test logs the limit it reached for each connection: how long it stayed open and
what ended it. An idle close is logged, not a failure.

## Tests that need the mock IdP

Without the capability `mock-idp` these cases skip, the whole test or the named part, with
`<case> needs the mock IdP (E2E_CAPABILITIES lacks mock-idp): <reason>`. A skip of any other case through the
helper fails the test, and a unit test keeps this table equal to `MockIdPOnly` in `internal/sandbox/contract.go`.

| Case | Why only the mock |
| --- | --- |
| T-02 expired token | a real identity provider mints no expired token, and forging one takes its private key |
| T-02 not-yet-valid token | a real identity provider mints no token that becomes valid later, and forging one takes its private key |
| T-02 unknown issuer | a valid signature on a foreign issuer takes the trusted identity provider's private key |
| T-27 | rotates the signing key on request, which only the mock offers |
| T-28 key-set outages | need a signing key the gateway never fetched, which the mock gets by a restart |
| T-54 | the sandbox's identity provider adds the company claims to every token; only the mock mints one without them |

## Where the test catalogue and the measured behaviour differ

- T-07: minting a ticket needs only a JWT. The Origin is not checked at the mint; it is enforced when the ticket is
  redeemed at the WebSocket upgrade (T-08).

## Coexistence tests

T-39 and T-40 need the capability `coexistence`: two gateways that serve every route side by side. Without it both skip with a message that names it. Each gateway is reached on its
own address (`GATEWAY_PRIMARY_ADDR`, `GATEWAY_SECONDARY_ADDR`); the default dial path is the one that moves.

- T-39 sends the same JWT and the same API key to both gateways and requires the same identity headers at the
  backend from each. It then mints a WebSocket ticket on each gateway and redeems it on the other, which needs a
  ticket store both gateways share.
- T-40 is long and needs these variables:
  - `GATEWAY_SHIFT_COMMAND`
  - `E2E_KUBE_CONTEXT`
  - `GATEWAY_WORKLOAD`
  - `GATEWAY_POD_SELECTOR`

  It keeps JWT, API-key, no-auth and WebSocket requests running, each on a new connection. It moves the default path
  through 100/0, 50/50, 0/100 and back to 100/0, and holds each weight for 20 s. It tells the gateways apart by the
  address the backend sees: a pod of the primary, found by the selector, or else the secondary. It fails on any failed
  request. It also fails on:
  - a request that reaches the wrong gateway once a single-gateway weight is proven in force (20 new connections in a
    row on that gateway)
  - a split that leaves one gateway without traffic
  - an SSE stream or WebSocket, opened at 100/0, that stops delivering

  It logs the requests per phase and gateway and how long each weight took to apply. A `t.Cleanup` rolls
  back to 100/0, also on failure.

The shift places new connections only. A connection already open, a keep-alive client, a WebSocket or an SSE stream,
stays on the gateway it was opened on through every weight. T-40 requires that: the streams opened on the primary still
deliver at 0/100. A shift is therefore complete only once the clients of the gateway being drained have reconnected. Rolling back
does not move the connections opened on the other gateway either.

## Node-level tests

T-34 to T-38 need:

- `E2E_KUBE_CONTEXT`
- `GATEWAY_WORKLOAD`
- `GATEWAY_POD_SELECTOR`
- at least 2 workers
- at least 2 Ready gateway replicas

Otherwise each skips with
`node-level: needs ≥ 2 workers and ≥ 2 gateway replicas, found N workers and M replicas (the sandbox has two workers; set GATEWAY_REPLICAS)`.

- Worker 1 (label `sandbox.unique.test/ingress=true`) holds the metrics host
  port mapping: it is never drained and the tests never delete a pod on it. The
  rolling restart of T-36 replaces every gateway pod, the one on worker 1 too, and that of T-47 every pod of the
  authorization service.
- T-28, T-36 to T-38 and T-47 disrupt the cluster and fail at once unless it is the
  kind sandbox: `E2E_KUBE_CONTEXT` is `kind-<name>`, every node has the kind
  provider ID `kind://<provider>/<name>/<node>` and exactly one node carries
  the worker 1 label.
- Every disruptive test restores the cluster in `t.Cleanup`, also on failure,
  and on SIGINT or SIGTERM before the binary exits. It uncordons the node and
  waits until the gateway and every touched Deployment have finished their
  rollout. A failed restore fails the test even when it is a known finding.
- A binary killed outright (SIGKILL, the `go test -timeout` panic) cannot
  restore. The first node-level test of the next run uncordons every cordoned
  worker and waits for every Deployment first. `make sandbox/restore` does the
  same by hand.
- T-34, T-26 and T-46 start short-lived probe pods (`busybox`, pinned by digest in
  `internal/cluster`) and delete them afterwards. T-26 sends the same request
  from a pod with the gateway label in `system` (must succeed) and from a pod
  without it (must be refused).
- T-34 needs a `sandbox-echo` replica on another node than a serving gateway
  pod; T-38 needs the drained worker's Deployments to tolerate an eviction
  (enough replicas and PodDisruptionBudgets that allow it), or the drain times
  out with the eviction error of the blocked pod.

The LoadBalancer IP is served by the gateway pod on the L2 lease holder only
(`externalTrafficPolicy: Local`):

| Test | Behaviour |
| --- | --- |
| T-35 | placement checked; traffic check skipped: `cilium-l2: Local policy serves from the L2 lease holder's pod only` |
| T-36 | skipped: `cilium-l2: the L2 lease move drops 2 to 7 requests per restart, measured` |
| T-37 | target is the pod on the lease holder; other-replica check skipped with the T-35 message |
| T-38 | skipped: `cilium-l2: draining the lease holder moves the lease and drops requests by design` |

## Against a managed cluster

Set `GATEWAY_DOMAIN` to the domain of the shared test environment, `GATEWAY_CA_FILE` only when
the certificates are not publicly trusted, and leave `E2E_KUBE_CONTEXT`
unset there. T-36 to T-38 and T-47 refuse any cluster other than the kind sandbox, and
`GATEWAY_CA_SECRET` refuses any context other than a kind one. Without `mock-idp` the token tests need the machine
users of `MachineUsers` in that environment's identity provider and their credentials in `GATEWAY_IDP_CLIENTS_FILE`.
The API-key tests rely on the fixture keys of the sandbox API key validator.
