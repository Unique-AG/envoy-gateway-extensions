# Evidence

What the sandbox has shown about Envoy Gateway with the authorization service, one row per question. The last table
lists what a local cluster cannot show.

- A [test ID](glossary.md#t-xx-test-id) is a row of the [test catalogue](../../test/e2e/README.md).
- The measured numbers are in the module's [test results](../../dev/sandbox/gateways/envoy-gateway/BASELINE.md).
- Every number was taken on one macOS arm64 laptop, in a kind cluster of one control plane and two workers.

| Status | Meaning |
| --- | --- |
| Answered | a test or a measurement in this repository answers it |
| Not covered | outside what this repository does, on purpose |
| Not answerable on kind | needs something a kind cluster on a laptop does not have |

## Questions the sandbox answers

| Question | Status | Test | Result |
| --- | --- | --- | --- |
| How much latency does the authorization call add? | Answered | T-41 | About +0.8 ms at the median and +1.9 ms at p99, against a route that skipped the service. A laptop shows the order of magnitude, not production figures. |
| Does Envoy Gateway work on the pinned Gateway API version, next to a second gateway? | Answered | T-39, a manual run | Yes. Both gateways share the same CRDs without a conflict. Without four optional route CRDs the controller keeps serving. |
| Can a route be left without authentication under one Gateway-wide policy? | Answered | T-14, T-44, T-50, T-51 | Yes, with the `public` mode ([decision 0010](../decisions/0010-choose-the-auth-mode-by-an-annotation-on-the-teams-httproute.md)). Protected routes on the same host stay protected. A misspelt mode is refused. |
| Can headers and query parameters be removed in another proxy product? | Not covered | none | The repository covers Envoy Gateway only. |
| Can a Lua or Wasm extension call another service? | Answered | a manual experiment | Only through a derived cluster name that breaks when a route is renamed, and it fails open. This is why the decision logic is a service ([decision 0004](../decisions/0004-the-service-decides-the-gateway-attaches.md)). |
| Does the ticket flow work, including the Socket.IO polling start? | Answered | T-07 to T-09, T-45, T-39 | Yes. Replayed, unknown and expired tickets and a wrong origin get 401. A ticket from one gateway works on the other. |
| Does the ticket flow work with a replicated or clustered ticket store? | Answered | T-48, T-49, a manual run | Yes. With one primary paused, 10 of 24 mints answered 503 after 2 s and the rest 200. Failover is not modelled. |
| What happens with large headers, uploads, long streams and long requests? | Answered | T-16 to T-19, T-42 | A 124 KiB header passes, 140 KiB gets 431. A 2 GiB upload passes. A 30-minute request and WebSocket pass. An idle WebSocket closes after 20 minutes. Longer than 30 minutes is not tested. |
| Can a client spoof identity headers or use path tricks? | Answered, findings listed | T-04, T-05, T-21, T-22, T-24, T-43 | See [known findings](#known-findings). |
| Do the routes without authentication stay open, and can a login be throttled? | Answered | T-44, a manual run | Yes. A local rate limit of ten answered 429 to the rest, and left other routes alone. |
| Do both gateways serve the same routes, and can traffic shift between them and back? | Answered | T-39, T-40 | Yes, with no failed request. Open connections stay on their gateway. |
| Can only the gateway reach the authorization service? | Answered | T-46 | Yes. Other pods reach none of its ports. A network plugin without network policies makes the test skip. |
| Does a restart of the authorization service fail requests? | Answered | T-47 | No. A rolling restart and a deleted pod under load failed no request. Both replicas gone at once failed a few. |
| Does the authorization protocol pass the contract suite? | Answered | T-01 to T-38 | Yes, except the two known findings below. |

## Known findings

A finding is a measured gap that the module lists with its reason. Only a documented insecure outcome may be one
([known findings](../../test/e2e/README.md#known-findings)).

| Gateway | Test | Finding |
| --- | --- | --- |
| Envoy Gateway | T-22 | Envoy upgrades an HTTP/1.1 request before the header is removed, so the request gets no answer |
| Envoy Gateway | T-43 | a blocked path with `;x=1` or an encoded `#` appended reaches the backend with a valid token |

## What a kind cluster cannot answer

| Question | Status | Reason |
| --- | --- | --- |
| How much load can the setup carry? | Not answerable on kind | The test client shares one laptop's CPU with the gateway. The numbers show behaviour, not capacity. |
| Can traffic be switched between gateways in a real environment? | Not answerable on kind | The sandbox switches with a forwarder. A real switch has its own health probes and draining. |
| Do other networks and certificate chains work? | Not answerable on kind | The sandbox has one network and one certificate authority. |
| What does operational monitoring look like? | Not answerable on kind | The dashboard and metric names are tested. Alert rules belong to the environment that runs the gateway. |
