# Kong baseline

What the suite measured against the sandbox Kong configuration of this module (Kong 3.9.5, KIC 3.5.15, kong-plugins 2.9.0,
chart `ingress` 0.24.0, Cilium 1.20.4), `make test/e2e` on the default topology (1 control-plane, 2 workers, 2 gateway replicas,
the nodeport ingress that was the sandbox's default then, Docker Desktop on macOS, arm64). A passing test means Kong keeps the behaviour a replacement
gateway must keep; a known finding is a measured gap, listed in `e2e.env` with its reason (see `README.md`).

| Test | Result | Measured |
| --- | --- | --- |
| T-01 JWT accepted | pass | the four identity headers equal the claims |
| T-02 JWT rejected | pass | 401 for none, `alg: none`, expired, not yet valid, unknown key, unknown issuer, garbage; 403 for HS256 signed with the public key |
| T-03 token in query | pass | `?token=` accepted on JWT routes |
| T-04 spoofed `x-service-id` | pass | dropped on JWT, API-key, scoped and frontend routes |
| T-05 spoofed identity headers | **known finding** | client copies reach the backend on the API-key route (`x-company-name`, `x-company-domain`; `x-user-roles` is dropped), the scoped route and the frontend route (all five headers) |
| T-06 role header | pass | comma-joined role keys, absent without the claim |
| T-07 ticket mint | pass | needs a JWT; Origin is not checked at the mint |
| T-08 ticket redeem | pass | one upgrade, replay, unknown ticket, ticket older than 20 s and a disallowed or missing Origin are refused with 401 |
| T-09 GraphQL subscription | pass | events carry the minting user's identity |
| T-10 WebSocket lifetime | **known finding** | an idle WebSocket is closed after 60 s (Kong's default read timeout); the test wants 15 minutes |
| T-11, T-12 API keys | pass | valid key 200 with roles; unknown, revoked and other-company keys refused; header and `?apiKey=` alike; a spoofed `x-user-roles` is dropped for keys without roles or with roles of the wrong shape |
| T-13 versioned routes | pass | `/public` kept by the rewrite; `x-api-version: 2026-03-01` selects `sandbox-echo-v2` |
| T-14 routes without auth | pass | status, headers and body unchanged; DELETE and PUT on the scoped path 404 without reaching the backend; the scoped preflight gets the CORS answer from Kong; HEAD 404 (the route matches GET and POST only) |
| T-15 incremental streaming | pass | with `X-Accel-Buffering: no` from the backend, as streaming services behind Kong send it; without the header Kong delivers the events together at the end |
| T-16 long calls | pass | 90 s answer and 120 s silence on `sandbox-stream`; 75 s POST on `sandbox-echo` ends with 504 at 60 s. The read timeout of the stream route works only as an annotation on the Service: the same annotation on the HTTPRoute leaves the 60 s default, after which Kong retries a GET on another target, so a 75 s GET takes minutes to fail |
| T-17 upstream keep-alive | pass | no 502 after 80 s idle against a backend that resets connections idle for more than 75 s: Kong drops idle upstream connections after 60 s (`upstream_keepalive_idle_timeout`); with 120 s, 23 of 64 requests got 502 |
| T-18 large upload | pass | 500 MB passes, 520 MB gets the app's 413 |
| T-19 large headers | pass | a 100 KiB header reaches the backend |
| T-20 CORS preflight | pass | allowed origin gets the allow headers, others not; no `Access-Control-Allow-Credentials: true`; the requested `authorization` and `content-type` are allowed |
| T-21 blocked paths and redirects | pass | `/sandbox-echo/metrics` 403, root of `next.` 302 to the app, `docs.` 301 |
| T-22 Upgrade removed on frontends | **known finding** | over HTTP/1.1 the `Upgrade` and `Connection` headers reach the web app and the request hangs: Kong 3.9.5 sets `upstream_upgrade` and `upstream_connection` in the router phase, before `unique-strip-upgrade` runs. Over HTTP/2 a client's `upgrade` header also reaches the web app, with or without `unique-strip-upgrade` (a client such as curl never sends it there) |
| T-23 health probes | pass | probe routes of `sandbox-echo`, `sandbox-echo-v2` and `sandbox-stream` answer 200 |
| T-24 client IP | **known finding** | Kong appends the peer address to a client's `X-Forwarded-For`, so the leftmost entry at the backend is the spoofed value; `X-Real-IP` is the real peer |
| T-25 metrics | pass | per-route status-code, latency and bandwidth series and the security counters rise after known requests (read through the metrics NodePort (`SANDBOX_METRICS_NODE_PORT`) with the additive metrics policy of `kind` in `chart/values.yaml`) |
| T-26 network policy contract | pass | the backend answers through the gateway; a pod without the gateway label is refused |
| T-27 signing key rotation | pass | after an in-place rotation, tokens of the new key pass after about 12 s: `unique-jwt-auth` fetches the key set again for an unknown kid once the cached set is older than its 10 s grace period; tokens of the replaced, still published key keep passing |
| T-28 fail closed | **known finding** | a stopped identity provider or app repository is refused at once (401 or 403); a black-holed one holds the request past 10 s, as neither plugin sets a timeout on its call |
| T-34 cross-node traffic | pass | a gateway pod on worker 2 reached a backend pod on worker 1 |
| T-35 replica spread | pass | one gateway pod per worker; 50 new connections split 26 and 24 |
| T-36 rolling restart | pass | about 66 to 78 s for two replicas; about 1500 requests, 0 failed |
| T-37 pod kill, open streams | pass | affected streams end within 30 s, reconnect succeeds, streams on the other replica keep receiving |
| T-38 node drain | pass | 0 failed new requests while worker 2 is drained (about 250 requests, one replica of each backend evicted); the gateway replica stays Pending until uncordon (one replica per worker, no free worker) |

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
