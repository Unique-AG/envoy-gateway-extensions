# Gateway e2e tests

Black-box Go tests that send real requests through an API gateway and check what a
replacement gateway must keep doing: identity headers from JWTs, WebSocket
tickets, API keys, streaming, timeouts, size limits, CORS, block lists,
metrics, the network policy contract and behaviour across nodes during
restarts, pod kills and drains.

The suite knows nothing gateway-specific. It needs only environment
variables, so the same `go test` runs against the kind sandbox, AKS or QA.

The module has two test levels: the unit tests of its helpers (`make test/unit`,
no cluster) and the e2e tests themselves (`make sandbox/e2e` for the whole chain,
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
| `nodelevel` | T-34 to T-38 | cross-node traffic, replica spread, restart, pod kill, drain |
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
cd test/e2e
export GATEWAY_DOMAIN=127.0.0.1.nip.io GATEWAY_PORT=8443 \
  GATEWAY_FALLBACK_ADDR=127.0.0.1:8443 GATEWAY_CA_SECRET=cert-manager/sandbox-ca \
  E2E_KUBE_CONTEXT=kind-gateway-sandbox KUBECONFIG=$PWD/../../.tools/kubeconfig
go test -timeout 60m -short $(go list ./... | grep -v '/nodelevel$')   # quick run, long tests skipped
go test -timeout 60m -short ./nodelevel/                               # node-level last, on its own
```

Drop `-short` from both commands for the full run.

The node-level tests restart, kill and drain gateway and backend pods, so run
them after the other packages and never in parallel with them (`go test ./...`
runs packages concurrently). The full suite took 7 minutes against Kong; a
gateway that keeps T-10's idle WebSocket open makes it about 20, because T-10
then waits 15.5 minutes. `make test/e2e` gives each `go test` 60 minutes and
`make sandbox/e2e E2E_DEPTH=full` the whole chain 50.

`-short` skips the long tests T-10, T-16, T-17, T-18, T-36, T-37 and T-38.

The unit tests of the helpers need no cluster: `go test ./internal/... ./kindconfig/`, or from the repository root
`make test/unit GO_MODULES=test/e2e` (race detector, shuffled order, JUnit report in `.tools/reports/`) and
`make test/cover GO_MODULES=test/e2e` (coverage of the same packages against its floor, both set in `module.mk`). The unit
tests run in parallel (`t.Parallel()`); the black-box tests stay serial, because they share one gateway, one identity
provider and the node-level disruptions.

## Environment

| Variable | Required | Meaning |
| --- | --- | --- |
| `GATEWAY_DOMAIN` | yes | base domain; hosts `gateway.`, `next.`, `id.`, `docs.` and the apex derive from it. Without it the suite stops with one message. |
| `GATEWAY_HOST_SERVICES`, `GATEWAY_HOST_WEB`, `GATEWAY_HOST_IDP` | no | override the derived services, web and IdP hosts |
| `GATEWAY_PORT` | no | HTTPS port in the URLs, default 443 |
| `GATEWAY_ADDR` | no | `host:port` dialled for every host |
| `GATEWAY_FALLBACK_ADDR` | no | dialled when `gateway.<domain>` does not resolve |
| `GATEWAY_CA_SECRET` | no | kind sandbox only: `namespace/name` of a Secret whose `ca.crt` key verifies the gateway. The Kubernetes API has no per-key read, so the read returns every key of the Secret (the dummy CA's `tls.key` too); only `ca.crt` is used. Refused unless `E2E_KUBE_CONTEXT` starts with `kind-` |
| `GATEWAY_CA_FILE` | no | PEM file with the CA, for AKS, QA or any cluster other than the sandbox |
| `GATEWAY_METRICS_URL` | no | Prometheus endpoint of the gateway for T-25 |
| `E2E_INGRESS_MODE` | no | `nodeport` (default) or `cilium-l2`, for the node-level skips |
| `E2E_KNOWN_FINDINGS` | no | test IDs of known gateway gaps (see below) |
| `E2E_CAPABILITIES` | no | for example `cilium-network-policy`, needed by T-26 |
| `E2E_KUBE_CONTEXT` | no | kube context for T-26, T-34 to T-38 and `GATEWAY_CA_SECRET` |
| `GATEWAY_WORKLOAD` | no | `namespace/name` of the gateway Deployment (T-35 to T-38) |
| `GATEWAY_POD_SELECTOR` | no | label selector of the gateway pods (T-34 to T-38) |
| `E2E_READY_TIMEOUT` | no | readiness wait and reconnect limit, default 90 s |

Without `GATEWAY_CA_SECRET` or `GATEWAY_CA_FILE` the system roots verify the
gateway. There is no option to skip TLS verification.

### Dial path

Before the first test the suite resolves `gateway.<domain>` once and logs the
path it uses: `dns`, `addr` (`GATEWAY_ADDR`) or `fallback` with the reason.
nip.io is external DNS, and DNS-rebind protection in corporate or home routers
may drop answers that point at 127.0.0.1. With the fallback every connection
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
| T-05 | a client copy of an identity header reaches the backend on the API-key, scoped or frontend route (never the JWT route) |
| T-10 | the idle WebSocket closes before 15 minutes |
| T-15 | the SSE events arrive buffered |
| T-17 | a request after the idle phase gets 502 |
| T-22 | over HTTP/1.1 the Upgrade reaches the web app: 101, the header at the app, or no answer within 20 s |
| T-24 | the leftmost `X-Forwarded-For` at the backend is the spoofed value (never `X-Real-IP`) |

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
  replica and a Service keeps each connection on one pod.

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
- T-36 to T-38 disrupt the cluster and fail at once unless it is the kind
  sandbox: `E2E_KUBE_CONTEXT` is `kind-<name>`, every node has the kind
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
`GATEWAY_CA_SECRET` refuses any context other than a kind one. The tests that mint tokens and API
keys rely on the sandbox mock services (`id.<domain>/sandbox/token` and the
fixture keys); an environment without them fails those tests at the token
request with that path in the message.
