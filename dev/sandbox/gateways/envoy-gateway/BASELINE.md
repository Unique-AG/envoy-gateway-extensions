# Envoy Gateway baseline

What the suite measured against the sandbox Envoy Gateway configuration of this module (Envoy Gateway v1.10.1, Envoy
1.40.2, envoy-gateway-ext-authz service and umbrella chart of this repository, Cilium 1.20.4), `make sandbox/e2e
E2E_DEPTH=full` with the mock identity provider on the topology of 1 control-plane, 2 workers, 2 proxies and 2
envoy-gateway-ext-authz replicas, Docker Desktop on macOS, arm64. A passing test means the gateway keeps the behaviour a
replacement gateway must keep; a known finding is a measured gap, listed in `e2e.env` with its reason (see `README.md`).

Every result below was taken on the Cilium L2 ingress with the forwarder, the only ingress of the sandbox. The node-level
tests that depend on the lease holder's pod are skipped there, as for every gateway (see the rows of T-35 to T-38).

| Test | Result | Measured |
| --- | --- | --- |
| T-01 JWT accepted | pass | the four identity headers equal the claims |
| T-02 JWT rejected | pass | 401 for none, `alg: none`, expired, not yet valid, unknown key, unknown issuer, garbage, HS256 signed with the public key and two tokens (header and `?token=`) |
| T-03 token in query | pass | `?token=` accepted on JWT routes |
| T-04 spoofed `x-service-id` | pass | removed before routing on JWT, API-key, scoped and frontend routes |
| T-05 spoofed identity headers | pass | no client copy reaches the backend: three headers are removed before routing, `x-user-id` and `x-company-id` by the service on the JWT and API-key routes and on the public scoped and frontend routes, which carry no route filter |
| T-06 role header | pass | comma-joined role keys, absent without the claim |
| T-07 ticket mint | pass | answered by the service; needs a JWT |
| T-08 ticket redeem | pass | one upgrade; replay, unknown ticket, ticket older than its lifetime and a disallowed or missing Origin are refused with 401 |
| T-09 GraphQL subscription | pass | events carry the minting user's identity |
| T-10 WebSocket lifetime | pass | an idle WebSocket stays open beyond the 15 minutes and 30 seconds of the test, past the expiry of its token (`streamIdleTimeout` of the echo route is 20 minutes) |
| T-11, T-12 API keys | pass | valid key 200 with roles; unknown, revoked and other-company keys and a missing `x-app-id` refused with 401; header and `?apiKey=` alike; a spoofed `x-user-roles` is dropped for keys without roles or with roles of the wrong shape |
| T-13 versioned routes | pass | `/public` kept by the rewrite; `x-api-version: 2026-03-01` selects `sandbox-echo-v2` |
| T-14 routes without auth | pass | status, headers and body unchanged; HEAD on the scoped path answers 404 |
| T-15 incremental streaming | pass | five events arrive 2 s apart (13 ms, 2.0 s, 4.0 s, 6.0 s, 8.0 s) |
| T-16 long calls | pass | 90 s answer and 120 s silence on `sandbox-stream`; 75 s call on `sandbox-echo` ends at the 60 s default |
| T-17 upstream keep-alive | pass | no 502 after 80 s idle against a backend that resets connections idle for more than 75 s (`upstreamIdleTimeout` is 60 s) |
| T-18 large upload | pass | 500 MiB passes, 520 MiB gets the app's 413 |
| T-19 large headers | pass | a 100 KiB header reaches the backend (`maxRequestHeaderLimit` 128 KiB) |
| T-20 CORS preflight | pass | allowed origin gets the allow headers, others not; no `Access-Control-Allow-Credentials: true` |
| T-21 blocked paths and redirects | pass | `/sandbox-echo/metrics` 403 with and without a token, answered by the service with `{"message":"Forbidden"}`, root of `app.` 302 to the app, `docs.` 301 |
| T-22 Upgrade removed on frontends | **known finding** | over HTTP/1.1 a request with an `Upgrade` header to the web app is not answered within 20 s: Envoy upgrades before the route's filter removes the header; a route that refuses upgrades (`httpUpgrade`) answers 403 instead |
| T-23 health probes | pass | probe routes of `sandbox-echo`, `sandbox-echo-v2` and `sandbox-stream` answer 200 |
| T-24 client IP | pass | a client's `X-Forwarded-For` and `X-Real-IP` are removed before routing: the backend sees the forwarder's address and no `X-Real-IP` |
| T-25 metrics | pass | route status-code, latency and bandwidth series rise on the proxies' `/stats/prometheus`; the refusal counter is the service's `ext_authz_denials_total`, read from its pods through the API server, and rose by 20 for 20 refusals |
| T-26 network policy contract | pass | the backend answers through the gateway; a pod without a gateway label is refused |
| T-27 signing key rotation | pass | tokens of the new key pass after an in-place rotation; tokens of the replaced, still published key keep passing |
| T-28 fail closed | pass | a stopped identity provider or API key validator is refused at once (403, within 20 ms); a black-holed one is refused with 403 after the service's 2 s dependency timeout (`extAuth.timeout` is 3 s, above it) |
| T-34 cross-node traffic | pass | a proxy pod on worker 1 reached a backend pod on worker 2 |
| T-35 replica spread | pass | one proxy pod per worker; the traffic split is skipped on L2 |
| T-36 rolling restart | skipped | on L2 the lease holder's pod is the only one that serves |
| T-37 pod kill, open streams | skipped | as T-36 |
| T-38 node drain | skipped | as T-36 |
| T-41 latency cost | measured | JWT route against a route without authentication, 2000 interleaved pairs after 200 warm-up pairs: p50 2.03 ms against 1.23 ms (+0.80 ms), p90 3.24 ms against 2.18 ms, p99 6.46 ms against 4.53 ms (+1.93 ms); host and topology as above, 12 CPUs for the test binary. Taken while the route without authentication skipped the service; since a public route calls it too, the same test compares the JWT check with a public `Check`: p50 1.05 ms against 0.94 ms (+0.11 ms), p90 1.35 ms against 1.20 ms, p99 1.84 ms against 1.91 ms |
| T-42 limits | pass | a 124 KiB header reaches the backend, 140 KiB gets 431; an SSE stream with 300 s between events completes; a 1 GiB upload answers 200 in 7 s and a 2 GiB one in 13 s (the backend accepts 4 GiB) |
| T-42 soak, 30 minutes | pass | a request held for 30 minutes was answered 200; an active WebSocket stayed open for 30 minutes (60 echoes); an idle WebSocket was closed by the gateway after 20 minutes, the `streamIdleTimeout` of the echo route. Not run for longer: the one-hour request is not covered |
| T-43 header and path tricks | **known finding** | 192 anonymous and token requests over the path forms of the protected, API-key and blocked routes and of the climbs from the open prefixes: 190 stopped, 2 reached the backend with a valid token (`/sandbox-echo/metrics;x=1` and `/sandbox-echo/metrics%23fragment`, forms of the blocked path); the identity headers a client sends in 36 forms on the JWT route and 12 on the API-key route never reach the backend as written |
| T-44 opt-out routes | pass | MCP host, SCIM, webhook and `.well-known` answer with no credentials, a malformed token and a valid token; the protected route on the MCP host and the JWT routes stay protected |
| T-45 Socket.IO polling start | pass | the polling start without an Upgrade is refused with 401 at the gateway; the same ticket then opens the upgrade |
| T-46 network policy of the service | pass | a stand-in for a proxy (proxy labels in `system`) reaches the gRPC port (9001, the only one since the route modes moved to the annotation; before, both gRPC ports) and not the metrics port; a pod without labels in `system` and a pod with the proxy labels in `apps` reach no port: every refused connect timed out after 5 s (dropped, not refused); each probe pod reached the API server's Service, and the metrics port answered through the API server's pod proxy. Four runs, 22 to 26 s each, the last after a full `make sandbox/e2e` in which it passed too. With an extra Cilium policy that opens port 9001 to the cluster the test failed on both unadmitted pods, as it should |
| T-47 restart of the service under load | pass | 20 JWT and 20 API-key requests a second through the gateway: rolling restart of both replicas in 21 to 22 s, 522 to 524 requests per mode, 0 failed, longest time without a successful answer 58 to 74 ms; deleting a Ready pod, replaced in 6 to 8 s, 221 to 261 requests per mode, 0 failed, longest gap 53 to 120 ms. Four runs, 41 to 43 s each, the last after a full `make sandbox/e2e` in which it passed too. The same zero with `--shutdown-delay=0s` and `minReadySeconds: 0` (see Notes). Force-deleting both pods at once during a run gave 10 failed requests per mode (9 × 500, 1 × 503) within 550 ms, so the load does see an outage |
| T-50 mode follows the annotation | pass | one route in `apps` without the annotation, then `public`, `api-key`, `blocked` and without it again: 401 without credentials and the token's identity as JWT; 200 without credentials as `public`, spoofed identity headers and a valid token give the backend no identity; 401 without a key and 200 with one as `api-key`; 403 `{"message":"Forbidden"}` for a key, a token and none as `blocked`; the CORS preflight of the web origin answered 2xx by the gateway in each mode, `blocked` included. The whole sequence of five changes took 1.0 to 1.1 s |
| T-51 unknown mode refused | pass | `Public`, `none`, `pubilc`, `api_key` and an empty value: 403 for a request without credentials, a valid token and a valid API key; never the JWT or another mode |
| T-52 mode not granted refused | pass | a route in `default`, which is granted nothing: `public`, `api-key` and `blocked` answer 403 for a token, a key and none; without the annotation and with `jwt` a valid token passes (301 of the route's redirect) |

## Notes

- The rows of T-05, T-21, T-50 to T-52, the second measurement of T-41 and the gRPC port of T-46 were taken after the route modes moved to the annotation on the HTTPRoute
  under one SecurityPolicy, in a full `make test/e2e` run against `make sandbox/start`; T-50 to T-52 again three times
  after a fix to T-50's own wait, which first passed on a mode change that had not yet arrived.
- T-25 passes. The proxies' metrics port is reachable from the nodes only through the CiliumNetworkPolicy of the module
  chart, which admits the nodes on port 9090; without it the test could not read the series.
- Early header removal. Before the fix recorded in the umbrella chart README, the early removal of `x-user-id` and
  `x-company-id` took the API-key mode's inputs from the request and every valid key got 401 (`missing_required_headers`).
- Authorization timeout. With `extAuth.timeout` equal to the service's dependency timeout (2 s) a black-holed
  dependency was answered by the proxy with 503 and an empty body, before the service's 403: T-28 failed. The gateway
  timeout is 3 s now.
- Changing a policy that targets the Gateway reloads the listener and drains the open connections: a 15-minute
  WebSocket test that overlapped such a change closed after a few minutes.
- A Docker Desktop restart (a full host disk) closes every connection; T-10 failed once for that reason and passed on
  the run that followed.
- The rows of T-41 to T-47 were taken by hand against a sandbox brought up with `make sandbox/start` (the proxies reached
  through the forwarder), not in a full `make sandbox/e2e` run.
- Restart of the service. With the service's shutdown delay at 0 s and `minReadySeconds` at 0, a rolling restart (241
  requests per mode) and a deleted pod (120 per mode) still failed no request: the retry of a Check that never reached
  the service, the active gRPC health check and the service's graceful stop already cover a restart of one replica on
  this sandbox, so T-47 alone does not show that the delay is needed. Which of them carries it was not isolated.
