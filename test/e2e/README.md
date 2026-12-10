# Gateway e2e tests

Black-box Go tests that send real requests through an API gateway and check what a
replacement gateway must keep doing: identity headers from JWTs, WebSocket
tickets, API keys, streaming, timeouts, size limits, CORS, block lists,
metrics, the network policy contract and behaviour across nodes during
restarts, pod kills and drains.

The suite knows nothing gateway-specific. It needs only environment
variables, so the same `go test` runs against the kind sandbox, AKS or QA.

The module has two test levels: the unit tests of its helpers (`make test/unit`,
no cluster) and the e2e tests themselves (`make sandbox/start` for the whole chain,
`make test/e2e` against a running sandbox).

## Layout

| Package | Tests | Request type |
| --- | --- | --- |
| `jwt` | T-01 to T-06 | identity headers from a JWT |
| `ticket` | T-07 to T-10 | single-use WebSocket tickets, GraphQL subscriptions |
| `apikey` | T-11 to T-13 | API keys and versioned routes |
| `noauth` | T-14, T-20 to T-22 | scoped routes, web apps, CORS, block list, redirects |
| `streaming` | T-15 to T-17 | SSE, long calls, upstream keep-alive |
| `limits` | T-18, T-19 | upload and header size |
| `gatewaywide` | T-23 to T-26 | probes, client IP, metrics, network policy |
| `nodelevel` | T-27, T-28, T-34 to T-38 | key rotation, unreachable dependencies, cross-node traffic, replica spread, restart, pod kill, drain |
| `kindconfig` | | the kind config chart of the sandbox |
| `internal/sandbox` | | environment, dial path, CA, readiness wait, known findings, backend contract |
| `internal/cluster` | | client-go topology and disruption actions for `nodelevel` |

`internal/sandbox/contract.go` is the one place that names the sandbox routes,
the identities and API keys of the mock services and the JSON the dummy backend
(`test/mock-services/`) answers with. Change both sides together.

## Running

In the sandbox, `make test/e2e` sets every variable from the modules'
`e2e.env` and runs the black-box packages, then `nodelevel` on its own
(`GO_TEST_FLAGS=-short` skips the long tests). Tilt's `e2e` resource runs that
target, with `-short` for `E2E_DEPTH=short` (the default) and without it for
`E2E_DEPTH=full`.

Standalone:

```sh
eval "$(make -s test/e2e-env)"   # from the repository root; takes INGRESS_MODE and the other settings like any target
cd test/e2e
go test -timeout 60m -short $(go list ./... | grep -v '/nodelevel$')   # quick run, long tests skipped
go test -timeout 60m -short ./nodelevel/                               # node-level last, on its own
```

`make -s test/e2e-env` prints one `export` line with every variable `make test/e2e` sets, from the settings and the
modules' `e2e.env`, so it matches the ingress mode you pass it. Drop `-short` from both commands for the full run.

The node-level tests restart, kill and drain gateway and backend pods, so run
them after the other packages and never in parallel with them (`go test ./...`
runs packages concurrently). The full suite took 7 minutes against Kong; a
gateway that keeps T-10's idle WebSocket open makes it about 20, because T-10
then waits 15.5 minutes.

`-short` skips the long tests; each says so in its skip message.

The unit tests of the helpers need no cluster: `go test ./internal/... ./kindconfig/`, or from the repository root
`make test/unit GO_MODULES=test/e2e` and `make test/cover GO_MODULES=test/e2e` (packages and floor set in
`module.mk`). The unit
tests run in parallel (`t.Parallel()`); the black-box tests stay serial, because they share one gateway, one identity
provider and the node-level disruptions.

## Environment

| Variable | Required | Meaning |
| --- | --- | --- |
| `GATEWAY_DOMAIN` | yes | base domain; hosts `gateway.`, `next.`, `id.`, `docs.` and the apex derive from it. Without it the suite stops with one message. |
| `GATEWAY_HOST_SERVICES`, `GATEWAY_HOST_WEB`, `GATEWAY_HOST_IDP`, `GATEWAY_HOST_DOCS` | no | override the derived services, web, IdP and docs hosts; in the sandbox `make` exports all four from the `SANDBOX_HOST_*` settings |
| `GATEWAY_PORT` | no | HTTPS port in the URLs, default 443 |
| `GATEWAY_ADDR` | no | `host:port` dialled for every host |
| `GATEWAY_FALLBACK_ADDR` | no | dialled when `gateway.<domain>` does not resolve |
| `GATEWAY_CA_SECRET` | no | kind sandbox only: `namespace/name` of a Secret whose `ca.crt` key verifies the gateway. The Kubernetes API has no per-key read, so the read returns every key of the Secret (the dummy CA's `tls.key` too); only `ca.crt` is used. Refused unless `E2E_KUBE_CONTEXT` starts with `kind-` |
| `GATEWAY_CA_FILE` | no | PEM file with the CA, for AKS, QA or any cluster other than the sandbox |
| `GATEWAY_METRICS_URL` | no | Prometheus endpoint of the gateway for T-25 |
| `E2E_INGRESS_MODE` | no | `nodeport` (default) or `cilium-l2`, for the node-level skips |
| `E2E_KNOWN_FINDINGS` | no | test IDs of known gateway gaps (see below) |
| `E2E_CAPABILITIES` | no | for example `cilium-network-policy`, needed by T-26 and the black-holed cases of T-28, and `mock-idp`, which selects the token source (see below) |
| `GATEWAY_IDP_ISSUER` | no | the `iss` of the identity provider's tokens, default `https://<IdP host>`; the alg-none token of T-02 carries it |
| `GATEWAY_IDP_SERVICE`, `GATEWAY_IDP_HEALTH_PATH` | no | `namespace/name` of the identity provider's Service and a path that answers 200 on its port, for T-34 and the key-set cases of T-28 |
| `GATEWAY_IDP_CLIENTS_SECRET` | no | kind sandbox only: `namespace/name` of the Secret whose `clients.json` key holds the machine users' client credentials. Refused unless `E2E_KUBE_CONTEXT` starts with `kind-`, as for `GATEWAY_CA_SECRET` |
| `GATEWAY_IDP_CLIENTS_FILE` | no | the same JSON as a file, for any cluster other than the sandbox |
| `E2E_KUBE_CONTEXT` | no | kube context for T-26, T-28, T-34 to T-38 and `GATEWAY_CA_SECRET` |
| `GATEWAY_WORKLOAD` | no | `namespace/name` of the gateway Deployment (T-35 to T-38) |
| `GATEWAY_POD_SELECTOR` | no | label selector of the gateway pods (T-34 to T-38) |
| `E2E_READY_TIMEOUT` | no | readiness wait and reconnect limit, default 90 s |

Without `GATEWAY_CA_SECRET` or `GATEWAY_CA_FILE` the system roots verify the
gateway. There is no option to skip TLS verification.

### Token source

With the capability `mock-idp` the IdP mock service mints every token, the bad ones included. Without it the suite
asks a real identity provider (Zitadel) for a token by client credentials at `<IdP host>/oauth/v2/token`, with the
project audience, the project roles and the resource owner claims. Zitadel grants a user one role set per project, so
each role set a test asks for belongs to a machine user of its own (`MachineUsers` in `internal/sandbox/contract.go`);
the identity provider module provisions the same users. A token request that no machine user matches fails the test.

The suite forges the tokens a real identity provider never mints from a valid one: HS256 keyed with the published
key, a signature by a key it never published, and alg none. The cases that need the identity provider's private key
or its cooperation run only with the mock (next section).

### Dial path

Before the first test the suite resolves `gateway.<domain>` once and logs the
path it uses: `dns`, `addr` (`GATEWAY_ADDR`) or `fallback` with the reason.
The domain may have no public DNS at all, and DNS-rebind protection in corporate
or home routers may drop answers that point at 127.0.0.1. With the fallback every connection
goes to `GATEWAY_FALLBACK_ADDR` while the URL, the Host header and the TLS
ServerName stay those of the requested host, so routing and certificates are
tested as with DNS.

### Readiness

The suite polls `gateway.<domain>/sandbox-echo/probe` until it answers 200 or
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
| T-22 | over HTTP/1.1 the Upgrade reaches the web app: 101, the header at the app, or no answer within 20 s |
| T-24 | the leftmost `X-Forwarded-For` at the backend is the spoofed value (never `X-Real-IP`) |
| T-28 | no answer within 10 s while a dependency is unreachable (never an answer that reaches the backend) |

Only these IDs may be listed; any other ID is rejected at start.
A gateway module lists its gaps in its `e2e.env` with a one-line reason in
its README. Tests skip on their own only when an optional input is missing,
and the skip message names it.

## Assertions worth knowing

- Rejections (T-02, T-07, T-11, T-12) accept 401 or 403, log the status each
  case got, require a short generic body that neither names the reason nor
  echoes the credential, and require that the backend was not reached.
- Ticket minting (T-07) needs a JWT; the allowed Origin is enforced when the
  ticket is redeemed (T-08: disallowed or missing Origin, replay, unknown
  ticket and a ticket older than its 20 s lifetime are all refused with 401).
- On API-key routes `x-user-id` and `x-company-id` are inputs of the key
  check, so T-05 checks only the other identity headers there.
- T-24 fails when either `X-Real-IP` or the leftmost `X-Forwarded-For` at the
  backend is a value the client sent.
- T-03, T-11 and T-12 log whether the backend saw the token or API key in the
  query or `Authorization`; the contract does not say yet whether it may.
- T-25 scrapes through 16 kept-open connections, because counters live per
  replica and a Service keeps each connection on one pod. The status-code,
  latency and bandwidth series must each rise; their names come from the live
  scrape.
- T-11 and T-12 send a spoofed `x-user-roles` with keys whose app repository
  answer has no roles or roles of the wrong shape; the copy must not reach the
  backend.
- T-14 requires that DELETE, PUT and the CORS preflight on the scoped path do
  not reach the backend and that the preflight gets the CORS answer; HEAD is
  logged only. T-20 requires `Access-Control-Allow-Credentials` not `true` and
  the requested headers in `Access-Control-Allow-Headers`.
- T-17 relies on the sandbox backend resetting a keep-alive connection reused
  after 75 s idle (`MOCK_IDLE_TIMEOUT` of the services): a gateway that keeps
  idle upstream connections longer answers 502.
- T-27 rotates the identity provider's key in place, so no pod change makes the
  gateway reload; tokens of the new key must pass within 30 s.
- T-28 stops each dependency (refused at once) and, with
  `cilium-network-policy`, black-holes it with a NetworkPolicy; the gateway
  must refuse a credential only that dependency can decide within 10 s.
- T-10 sets a 2-minute token lifetime with the mock; a real identity provider sets its own, so the expiry during the
  idle phase is logged as not applicable there.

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

## Where the test catalogue and the measured behaviour differ

- T-02: a token signed with HS256 using the public key is rejected with 401 or 403 depending on the gateway (Kong
  answers 403 for it and 401 for the other bad tokens). The suite accepts both and logs the status of every case.
- T-07: minting a ticket needs only a JWT. The Origin is not checked at the mint; it is enforced when the ticket is
  redeemed at the WebSocket upgrade (T-08).

## Node-level tests

T-34 to T-38 need `E2E_KUBE_CONTEXT`, `GATEWAY_WORKLOAD`,
`GATEWAY_POD_SELECTOR`, at least 2 workers and at least 2 Ready gateway
replicas; otherwise each skips with
`node-level: needs ≥ 2 workers and ≥ 2 gateway replicas, found N workers and M replicas (set WORKER_NODES and GATEWAY_REPLICAS)`.

- Worker 1 (label `sandbox.unique.test/ingress=true`) holds the host port
  mappings: it is never drained and the tests never delete a pod on it. The
  rolling restart of T-36 replaces every gateway pod, the one on worker 1 too.
- T-28 and T-36 to T-38 disrupt the cluster and fail at once unless it is the
  kind sandbox: `E2E_KUBE_CONTEXT` is `kind-<name>`, every node has the kind
  provider ID `kind://<provider>/<name>/<node>` and exactly one node carries
  the worker 1 label.
- Every disruptive test restores the cluster in `t.Cleanup`, also on failure,
  and on SIGINT or SIGTERM before the binary exits: it uncordons the node and
  waits until the gateway and every touched Deployment have finished their
  rollout. A failed restore fails the test even when it is a known finding.
- A binary killed outright (SIGKILL, the `go test -timeout` panic) cannot
  restore; the first node-level test of the next run uncordons every cordoned
  worker and waits for every Deployment first, and `make sandbox/restore` does the
  same by hand.
- T-34 and T-26 start short-lived probe pods (`busybox`, pinned by digest in
  `internal/cluster`) and delete them afterwards. T-26 sends the same request
  from a pod with the gateway label in `system` (must succeed) and from a pod
  without it (must be refused).
- T-34 needs a `sandbox-echo` replica on another node than a serving gateway
  pod; T-38 needs the drained worker's Deployments to tolerate an eviction
  (enough replicas and PodDisruptionBudgets that allow it), or the drain times
  out with the eviction error of the blocked pod.

In `E2E_INGRESS_MODE=cilium-l2` the LoadBalancer IP is served by the gateway
pod on the L2 lease holder only (`externalTrafficPolicy: Local`):

| Test | cilium-l2 behaviour |
| --- | --- |
| T-35 | placement checked; traffic check skipped: `cilium-l2: Local policy serves from the L2 lease holder's pod only` |
| T-36 | skipped: `cilium-l2: the L2 lease move drops 2 to 7 requests per restart, measured` |
| T-37 | target is the pod on the lease holder; other-replica check skipped with the T-35 message |
| T-38 | skipped: `cilium-l2: draining the lease holder moves the lease and drops requests by design` |

## Against AKS or QA

Set `GATEWAY_DOMAIN` to the environment's domain, `GATEWAY_CA_FILE` only when
the certificates are not publicly trusted, and leave `E2E_KUBE_CONTEXT`
unset there. T-36 to T-38 refuse any cluster other than the kind sandbox, and
`GATEWAY_CA_SECRET` refuses any context other than a kind one. Without `mock-idp` the token tests need the machine
users of `MachineUsers` in that environment's identity provider and their credentials in `GATEWAY_IDP_CLIENTS_FILE`.
The API-key tests rely on the fixture keys of the sandbox app repository.
