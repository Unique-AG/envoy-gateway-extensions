# Kong baseline

What the suite measured against the sandbox Kong configuration of this module (Kong 3.9.5, KIC 3.5.15, kong-plugins 2.9.0,
chart `ingress` 0.24.0, Cilium 1.20.4), `make test/e2e` on the topology of 1 control-plane, 2 workers and 2 gateway
replicas, Docker Desktop on macOS, arm64. A passing test means Kong keeps the behaviour a replacement
gateway must keep; a known finding is a measured gap, listed in `e2e.env` with its reason (see `README.md`).

Every result below was taken on the NodePort ingress, which was the sandbox's default then and no longer exists: the
only ingress today is Cilium L2 with a forwarder (the [Ingress](../../README.md#ingress) section of the sandbox README). The numbers were
not recorded again since. The tests that do not depend on the ingress run unchanged on L2; four checks are skipped there
(see the rows of T-35 to T-38), so their results below describe the NodePort ingress only.

| Test | Result | Ingress | Measured |
| --- | --- | --- | --- |
| T-01 JWT accepted | pass | NodePort | the four identity headers equal the claims |
| T-02 JWT rejected | pass | NodePort | 401 for none, `alg: none`, expired, not yet valid, unknown key, unknown issuer, garbage; 403 for HS256 signed with the public key |
| T-03 token in query | pass | NodePort | `?token=` accepted on JWT routes |
| T-04 spoofed `x-service-id` | pass | NodePort | dropped on JWT, API-key, scoped and frontend routes |
| T-05 spoofed identity headers | **known finding** | NodePort | client copies reach the backend on the API-key route (`x-company-name`, `x-company-domain`; `x-user-roles` is dropped), the scoped route and the frontend route (all five headers) |
| T-06 role header | pass | NodePort | comma-joined role keys, absent without the claim |
| T-07 ticket mint | pass | NodePort | needs a JWT; Origin is not checked at the mint |
| T-08 ticket redeem | pass | NodePort | one upgrade, replay, unknown ticket, ticket older than 20 s and a disallowed or missing Origin are refused with 401 |
| T-09 GraphQL subscription | pass | NodePort | events carry the minting user's identity |
| T-10 WebSocket lifetime | **known finding** | NodePort | an idle WebSocket is closed after 60 s (Kong's default read timeout); the test wants 15 minutes |
| T-11, T-12 API keys | pass | NodePort | valid key 200 with roles; unknown, revoked and other-company keys refused; header and `?apiKey=` alike; a spoofed `x-user-roles` is dropped for keys without roles or with roles of the wrong shape |
| T-13 versioned routes | pass | NodePort | `/public` kept by the rewrite; `x-api-version: 2026-03-01` selects `sandbox-echo-v2` |
| T-14 routes without auth | pass | NodePort | status, headers and body unchanged; DELETE and PUT on the scoped path 404 without reaching the backend; the scoped preflight gets the CORS answer from Kong; HEAD 404 (the route matches GET and POST only) |
| T-15 incremental streaming | pass | NodePort | with `X-Accel-Buffering: no` from the backend, as streaming services behind Kong send it; without the header Kong delivers the events together at the end |
| T-16 long calls | pass | NodePort | 90 s answer and 120 s silence on `sandbox-stream`; 75 s POST on `sandbox-echo` ends with 504 at 60 s. The read timeout of the stream route works only as an annotation on the Service: the same annotation on the HTTPRoute leaves the 60 s default, after which Kong retries a GET on another target, so a 75 s GET takes minutes to fail |
| T-17 upstream keep-alive | pass | NodePort | no 502 after 80 s idle against a backend that resets connections idle for more than 75 s: Kong drops idle upstream connections after 60 s (`upstream_keepalive_idle_timeout`); with 120 s, 23 of 64 requests got 502 |
| T-18 large upload | pass | NodePort | 500 MB passes, 520 MB gets the app's 413 |
| T-19 large headers | pass | NodePort | a 100 KiB header reaches the backend |
| T-20 CORS preflight | pass | NodePort | allowed origin gets the allow headers, others not; no `Access-Control-Allow-Credentials: true`; the requested `authorization` and `content-type` are allowed |
| T-21 blocked paths and redirects | pass | NodePort | `/sandbox-echo/metrics` 403, root of `app.` 302 to the app, `docs.` 301 |
| T-22 Upgrade removed on frontends | **known finding** | NodePort | over HTTP/1.1 the `Upgrade` and `Connection` headers reach the web app and the request hangs: Kong 3.9.5 sets `upstream_upgrade` and `upstream_connection` in the router phase, before `unique-strip-upgrade` runs. Over HTTP/2 a client's `upgrade` header also reaches the web app, with or without `unique-strip-upgrade` (a client such as curl never sends it there) |
| T-23 health probes | pass | NodePort | probe routes of `sandbox-echo`, `sandbox-echo-v2` and `sandbox-stream` answer 200 |
| T-24 client IP | **known finding** | NodePort | Kong appends the peer address to a client's `X-Forwarded-For`, so the leftmost entry at the backend is the spoofed value; `X-Real-IP` is the real peer |
| T-25 metrics | pass | NodePort | per-route status-code, latency and bandwidth series and the security counters rise after known requests (read through the metrics NodePort (`SANDBOX_METRICS_NODE_PORT`) with the additive metrics policy of `kind` in `chart/values.yaml`) |
| T-26 network policy contract | pass | NodePort | the backend answers through the gateway; a pod without the gateway label is refused |
| T-27 signing key rotation | pass | NodePort | after an in-place rotation, tokens of the new key pass after about 12 s: `unique-jwt-auth` fetches the key set again for an unknown kid once the cached set is older than its 10 s grace period; tokens of the replaced, still published key keep passing |
| T-28 fail closed | **known finding** | NodePort | a stopped identity provider or API key validator is refused at once (401 or 403); a black-holed one holds the request past 10 s, as neither plugin sets a timeout on its call |
| T-34 cross-node traffic | pass | NodePort | a gateway pod on worker 2 reached a backend pod on worker 1 |
| T-35 replica spread | pass | NodePort | one gateway pod per worker; 50 new connections split 26 and 24. On L2 only the placement is checked: the traffic split is skipped, because the lease holder's pod is the only one that serves |
| T-36 rolling restart | pass | NodePort | about 66 to 78 s for two replicas; about 1500 requests, 0 failed. On L2 the test is skipped; a restart measured by hand there lost 2 to 7 of about 165 requests (about 5 s of outage at the lease move) |
| T-37 pod kill, open streams | pass | NodePort | affected streams end within 30 s, reconnect succeeds, streams on the other replica keep receiving. On L2 the pod on the lease holder is killed and the check of the other replica's streams is skipped |
| T-38 node drain | pass | NodePort | 0 failed new requests while worker 2 is drained (about 250 requests, one replica of each backend evicted); the gateway replica stays Pending until uncordon (one replica per worker, no free worker). On L2 the test is skipped: draining the worker that holds the lease moves it and drops requests |
| T-41 latency cost | measured | Cilium L2 | JWT route against a route without authentication, 2000 interleaved pairs after 200 warm-up pairs: p50 0.81 ms against 0.63 ms (+0.18 ms), p90 1.32 ms against 1.09 ms, p99 2.62 ms against 2.37 ms (+0.25 ms); macOS arm64, Docker Desktop, 12 CPUs for the test binary |
| T-42 limits | pass | Cilium L2 | a 124 KiB header reaches the backend, 140 KiB gets 400 (`Request header or cookie too large`); an SSE stream with 300 s between events completes; a 1 GiB upload answers 200 in 6 s and a 2 GiB one in 12 s (the backend accepts 4 GiB). No soak run |
| T-43 header and path tricks | **known finding** | Cilium L2 | 300 path requests, 285 stopped, 15 served a protected or blocked resource: 3 forms of the blocked path with a valid token (`;x=1`, `#fragment`, `%23fragment`) and 12 climbs from the open SCIM, webhook and `.well-known` prefixes (`..%2f` and `..;/`, 4 from each) that Kong forwards unresolved, so a backend that resolves them serves a protected path without credentials; 48 header requests on the JWT and API-key routes, 24 of them with underscore spellings (18 on the JWT route, 6 on the API-key route) reached the backend under the client's name, the 24 others (case, duplicate) never; every other form was stopped |
| T-44 opt-out routes | pass | Cilium L2 | MCP host, SCIM, webhook and `.well-known` answer with no credentials, a malformed token and a valid token; the protected route on the MCP host and the JWT routes stay protected |
| T-45 Socket.IO polling start | pass | Cilium L2 | the polling start without an Upgrade is refused with 401 at the gateway; the same ticket then opens the upgrade |
| T-46, T-47 authorization service | skipped | | the plugins run inside the gateway, so the module names no authorization service (`GATEWAY_AUTHZ_SERVICE` and `GATEWAY_AUTHZ_WORKLOAD` unset); not run, the skip follows from the settings |

The node-level tests (T-34 to T-38) passed five runs in a row, each restoring the cluster and the backend spread for the next.

## Notes

- Sandbox backend. T-15, T-37 and T-38 depend on how the backend behaves, not only on Kong: the SSE handler sends
  `X-Accel-Buffering: no` (without it T-15 fails and T-37 hangs while Kong holds the response headers), and the server keeps
  answering for 3 s after SIGTERM (without it a drain dropped 4 of about 290 requests once).
- The `konghq.com/read-timeout` annotation on an HTTPRoute had no effect here (measured with `sandbox-stream`: Kong timed out
  at 60 s); on the Service it works (see T-16), and so does `connect-timeout` (see the controller hand-over below).
  `write-timeout` was not tested. A service that sets the timeouts only on its route may therefore keep the 60 s
  default; check the live Kong service before relying on it.
- Controller hand-over. Kong's upstream targets are pod addresses, and only the leading controller updates them. When
  the leader stops together with a backend pod (a drain of their node), Kong keeps the gone pod's address until a new
  leader syncs: the stopping leader does not hand over its lease, so the other replica takes over after the 15 s lease,
  and the update reached Kong about 21 s after the stop. Connects to the gone address get no answer, and Kong's 60 s
  connect timeout outlasts the client: with 10 requests/s on `sandbox-echo` (two replicas, one stopped), about 45 % of
  the requests in those 21 s timed out at 15 s (93, 95 and 100 failed requests in three runs: both controllers
  stopped, the leader stopped with a follower running on the other worker, and with `CONTROLLER_TERM_DELAY=10s`, which
  only sets the shutdown grace period: the controller stops syncing at the signal). Stopping the backend pod alone
  dropped nothing. `konghq.com/connect-timeout: "2000"` on the backend Service let Kong
  retry the other target: 3 of 500 requests failed (504 after six attempts at the gone address), many took 2 to 10 s.
  The sandbox keeps the controllers on worker 1, so T-38 measures the drain; a cluster that drains the leader's
  node with backend pods on it sees this window.
