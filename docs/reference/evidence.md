# Evidence

What the sandbox answers about replacing Kong with Envoy Gateway and the external authorization service, one row per
question, and what it cannot answer. A test ID is a row of the [test catalogue](../../test/e2e/README.md); the
measured numbers per gateway are in the results files of the modules
([Kong](../../dev/sandbox/gateways/kong/BASELINE.md), [Envoy Gateway](../../dev/sandbox/gateways/envoy-gateway/BASELINE.md)).
Every number was taken on one macOS arm64 host with Docker Desktop, in a kind cluster of 1 control-plane and 2 workers,
through the forwarder.

| Status | Meaning |
| --- | --- |
| Answered | a test or a measurement in this repository answers it |
| Re-rated | answered, but the finding changes how much the question matters |
| Not covered | outside what this repository does, on purpose |
| Not answerable on kind | needs something a kind cluster on a laptop does not have |

## Questions the sandbox answers

| Question | Status | Test or measurement | Reason and result |
| --- | --- | --- | --- |
| How much latency does the external authorization call add? | Answered | T-41, 2000 interleaved pairs after 200 warm-up pairs, a JWT route against a route without authentication | Envoy Gateway with the service: p50 2.03 ms against 1.23 ms (+0.80 ms), p99 6.46 ms against 4.53 ms (+1.93 ms). Kong with its plugin: p50 0.81 ms against 0.63 ms (+0.18 ms), p99 2.62 ms against 2.37 ms (+0.25 ms). A laptop measures the order of magnitude, not production figures. Envoy Gateway's numbers were taken while the route without authentication skipped the service; since a public route calls it too, T-41 measures the JWT check against a public `Check` (p50 +0.11 ms, p99 -0.07 ms in a later run), and the service's own cost of routing and allowing a public request is 33 to 42 µs in its benchmark over an in-memory connection (`BenchmarkCheckPublic`) |
| Does Envoy Gateway work on the pinned Gateway API version, next to Kong? | Answered | the Envoy Gateway module installs on the Gateway API CRDs the platform installs (`GATEWAY_API_VERSION`); the combined module runs both on them; a manual run removed four optional route CRDs and restored them | the Gateway is programmed and every route accepted with the pinned version; without the four CRDs the controller skips their watches and keeps serving. Kong and Envoy Gateway attach their routes to the same CRDs without a conflict (T-39) |
| Can a route be left without authentication under a Gateway-level policy? | Answered | T-14, T-44, T-50 to T-52, and the `public` mode of the service ([decision 0010](../decisions/0010-choose-the-auth-mode-by-an-annotation-on-the-teams-httproute.md)) | Yes, without a second policy: the Gateway's one SecurityPolicy sends the route's metadata, and the service allows a route annotated `public` in a granted namespace after removing the identity headers. The protected route on the same host and the JWT routes stay protected; a misspelt mode or a missing grant is refused with 403. A SecurityPolicy on the route itself would replace the Gateway's and leave the route unchecked, which Envoy Gateway reports as `Overridden` |
| Can headers and query parameters be removed in another proxy product? | Not covered | none | out of scope: the repository compares Kong with Envoy Gateway only |
| How does a Lua or Wasm extension name a cluster to call? | Answered | one manual experiment (results in the [module README](../../dev/sandbox/gateways/envoy-gateway/README.md#experiments)) | A script can call only a cluster the proxy already has, named `httproute/<namespace>/<route>/rule/<index>`; the name is derived, so renaming a route breaks the script. The policy is rejected while the controller has Lua off, and with a route deleted the request passes without the call (it fails open). This is why the decision logic is a service ([decision 0004](../decisions/0004-the-service-decides-the-gateway-attaches.md)) |
| Does the ticket flow work, including the Socket.IO polling start? | Answered | T-07 to T-09, T-45, T-39 | One-use tickets: replay, unknown, expired and a disallowed or missing Origin are refused with 401; the polling start without an Upgrade is refused at the gateway and the same ticket then opens the upgrade; a ticket minted on one gateway is redeemed on the other |
| Does the ticket flow work when the ticket store is a replication or a Redis Cluster? | Answered | T-48, T-49 on Envoy Gateway with the service; the service's store test inside a cluster node (`make test/redis-cluster`); one manual run with a paused primary | Replication: a ticket's record lands on the primary and is on the replica when first read. Cluster: 12 tickets spread over the three primaries (5, 5 and 2) and each opened its upgrade once; the store follows `ASK` and then `MOVED` while a slot migrates. With one primary paused, 10 of 24 mints answered 503 after 2 s (`timeouts.dependency`) and the other 14 answered 200 in about 9 ms; after the pause every mint answered 200. Failover, the promotion of a replica, is not modelled |
| What happens with large headers, large uploads, long-lived streams and long requests? | Answered | T-16 to T-19, T-42, and the 30-minute soak of T-42 | Envoy Gateway: a 124 KiB header passes and 140 KiB gets 431; a 1 GiB upload answers 200 in 7 s and a 2 GiB one in 13 s; an event stream with 300 s between events completes. Soak, 30 minutes: a request held for the whole time was answered 200, an active WebSocket stayed open for 30 minutes and 5 s, and an idle WebSocket was closed by the gateway after 20 minutes and 1 s, the idle timeout of the route. A longer run was not made, so a request longer than 30 minutes is not covered. Kong closes an idle WebSocket after 60 s (T-10) and answers 400 for a 140 KiB header; its soak was not run |
| Can a client spoof identity headers or use path tricks to reach a protected route? | Answered, findings listed | T-04, T-05, T-21, T-22, T-24, T-43 | See [findings per gateway](#findings-per-gateway) |
| Do the routes opted out of authentication stay open, and can a login be throttled? | Answered | T-44; a manual run of a local rate-limit policy on the identity provider route (results in the [module README](../../dev/sandbox/gateways/envoy-gateway/README.md#experiments)) | The MCP host, SCIM, webhook and `.well-known` routes answer with no credentials, a malformed token and a valid token, and the protected routes stay protected. A local rate limit of ten requests accepted 10 and then answered 429 for the other 30 of 40, while a second route was unaffected |
| Do both gateways serve the same routes, does a ticket cross gateways, and can the shift be rolled back? | Answered | T-39, T-40 | The same JWT and API key give the same identity at the backend from each gateway; the shift goes through 100/0, 50/50, 0/100 and back with no failed request; connections already open stay on their gateway |
| Can only the gateway reach the external authorization service? | Answered | T-46 | Only a pod with the proxies' namespace and labels reaches the service's gRPC port; a pod without the labels in the same namespace and a pod with the labels in the backends' namespace reach none of its ports, the metrics port included (each connect dropped until its 5 s timeout). Cilium enforces the policy in the sandbox; a CNI that does not makes the test skip |
| Does a restart of the external authorization service fail requests? | Answered | T-47 | No: 20 JWT and 20 API-key requests a second, a rolling restart of both replicas (about 520 requests per mode) and a deleted pod (about 220 to 260 per mode) failed none, and the longest time without a successful answer was 120 ms. The same held with the service's shutdown delay at 0 s; with both replicas gone at once 10 requests per mode failed with 500 or 503 |
| Does the real external authorization protocol pass the contract suite? | Answered | T-01 to T-38 against Envoy Gateway with the service, in a full run | Every test passes except the two known findings below; the node-level tests that depend on the lease holder's pod are skipped on every gateway |

## Findings per gateway

A finding is a measured gap, listed in the module's `E2E_KNOWN_FINDINGS` with its reason, exactly as the module
settings list it. Only a documented insecure outcome may be one ([known findings](../../test/e2e/README.md#known-findings)).

| Gateway | Test | Finding |
| --- | --- | --- |
| Kong | T-05 | client copies of the identity headers reach the backend on the API-key route (two of the five), the scoped route and the frontend route |
| Kong | T-22 | an `Upgrade` header reaches the web app over HTTP/1.1 and the request hangs: Kong sets the upgrade before the plugin that removes the header runs |
| Kong | T-43 | three spellings get past a rule that names the exact one: underscore header names, forms of the blocked path with a valid token, and unresolved dot-segment climbs from the open prefixes |
| Envoy Gateway | T-22 | Envoy upgrades an HTTP/1.1 request before the route filter that removes the header runs, so the request is unanswered, as on Kong |
| Envoy Gateway | T-43 | two forms of the blocked path with a valid token, `;x=1` and an encoded `#`, fall through to the JWT route and reach the backend |

Kong has three more findings in its settings (T-10, T-24, T-28); the Kong results file gives their reasons. T-25
(metrics) passes on Envoy Gateway: the proxies' own series cover the routes and the service counts the refusals.

## What a kind cluster cannot answer

| Question | Status | Reason |
| --- | --- | --- |
| How much load and capacity does the setup carry in production? | Not answerable on kind | one laptop, two proxies and two service replicas share the CPU of the test client; the numbers above show behaviour and order of magnitude, not capacity |
| Can the production edge pool of the managed application gateway be switched between the gateways? | Not answerable on kind | the sandbox switches with a forwarder container; the production switch is a different product with its own health probes and connection draining |
| Do tenant-specific networking and certificate chains work with Envoy Gateway? | Not answerable on kind | the sandbox has one network and one certificate authority of its own; tenants differ in both |
| What does operational monitoring in production look like? | Not answerable on kind | the shipped dashboard and the metric names are tested, but alert rules, retention and on-call belong to the production monitoring stack |
