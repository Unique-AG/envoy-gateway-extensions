# Sandbox workloads

The mock services and the backend releases every gateway is tested with. Every route attaches to the Gateway
`GATEWAY_REF`, so this stage never depends on the gateway module. The identity provider runs in the stage before.

The sandbox builds the image `mock-services` from `test/mock-services/` once. This stage then installs, in order:

1. the mock services: a release of the local chart `mock-services/`, one `roles` entry per mock service
2. the ticket store: a release of the local chart `ticket-redis/`, in the topology `TICKET_REDIS` names
   ([Ticket store](../README.md#ticket-store))
3. the real application charts from the Unique GHCR chart registry, with the values in `values-*.yaml`
4. `apps-ready`, the resource `setup(cfg, deps)` returns

The resources carry the label `apps`.

| Resource | What | Where |
| --- | --- | --- |
| `mock-services` | `sandbox-guide`: the [guide page](../../../test/mock-services/README.md#guide) under `/sandbox-guide/` on the web host, the first link of `apps-ready` | `apps`, worker 1 |
| | `api-key-validator`: API key validator mock service, 2 replicas | `apps` |
| `ticket-redis` | the Redis of the WebSocket tickets: one node, a primary with a replica, or a cluster of three primaries; password from the dummy Secret | `cache`, worker 1 |
| `sandbox-echo` | `backend-service`: default JWT route with block list, versioned (API key), scoped and probe routes, the opt-out routes (SCIM, webhook and `.well-known` on the services host, `/mcp` on the short host), `/mcp-admin` on the short host as the route of that host that stays protected, Cilium network policy that admits only the gateway pods | the `SANDBOX_HOST_SERVICES` host, path `/sandbox-echo`, 2 replicas |
| `sandbox-echo-v2` | `backend-service`: probe route and an extra route on `/public/sandbox-echo` selected by `x-api-version: 2026-03-01` | 1 replica |
| `sandbox-stream` | `backend-service`: default JWT route with a one-hour read timeout, probe route, a route without authentication for one upload path whose backend accepts 4 GiB (the upload test of the limits) | 2 replicas |
| `sandbox-web` | `web-app` on `app.<SANDBOX_DOMAIN>`: no auth, the `Upgrade` header stripped by the gateway module, root redirect to `/sandbox-web` | 2 replicas |
| `apps-ready` | curl with retries to the probe routes, the web app and the guide, through the host port | |

## Values of a gateway module

The values of this stage add no annotation of a particular gateway; only the charts' own routes carry one gateway's
annotations. A gateway module adds what its gateway needs, such as annotations or routes rebuilt with filters, in
`gateways/<module>/workloads/values-<release>.yaml`. That file is applied after the stage's own files. The
stage gives every `extraRoutes` entry of such a file the sandbox Gateway as its first parent reference. A module
without the folder changes nothing.

## Placement

The ticket store's pods are pinned to worker 1, which the node-level tests never touch, because a restarted Redis would
drop tickets. The identity provider is pinned there too ([module](../idps/mock/README.md#placement)).

Every other Deployment, except `sandbox-echo-v2`, has two replicas spread over the workers. A request through a gateway
pod on one worker can then reach a backend on another (T-34). A drained worker holds one replica of each backend
(T-38). The API key validator mock
service has a required topology spread on the hostname (`DoNotSchedule`, cordoned nodes left out) and a
PodDisruptionBudget. The backend charts take only an affinity: a preferred anti-affinity on the hostname that counts
the pods of the current revision only (`matchLabelKeys: [pod-template-hash]`); counting the old pods let a rollout put
both replicas on one worker, and a drain of that worker then took every replica. Nothing moves pods back after a drain. The node-level tests check the spread before the drain (T-38). When they
restore the cluster, they restart a backend whose Ready pods sit on one worker.
