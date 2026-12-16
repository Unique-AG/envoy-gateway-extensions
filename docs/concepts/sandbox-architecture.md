# Sandbox architecture

The sandbox is a local kind cluster that runs a gateway together with the mock services it needs, and a black-box suite
that sends real requests through it. It answers one question: does a gateway still do what the current one does? The
Kong module runs today's setup; the Envoy Gateway module, with the external authorization service of this
repository, has to match it, and the combined module runs both side by side. This page explains how the parts fit; the
component READMEs hold the details and are linked where a topic ends.

Three words recur. [kind](https://kind.sigs.k8s.io/) runs a Kubernetes cluster in Docker containers on your machine;
[Tilt](https://tilt.dev/) installs the stages of the sandbox one after the other and shows their state; a
[module](../reference/glossary.md#sandbox-module) is a folder that installs one part of the cluster, such as the
network plugin, the identity provider or the gateway.

```mermaid
flowchart TB
    dev([Developer or CI])
    dev -->|make sandbox/up or start| tilt[Tilt]
    dev -->|make test/e2e| gotest[go test]
    dev -->|make sandbox/cluster| cluster
    tilt -->|helm upgrade --install| cluster
    tilt --> e2e[E2E stage]
    e2e -->|requests| gw
    gotest -->|requests| gw
    subgraph cluster [kind cluster on its own Docker network]
        cni[CNI module] --> gw[Gateway module]
        gw --> idp[IdP module]
        idp --> apps[Workloads: mock services and apps]
    end
```

## Why kind and Tilt

`make sandbox/cluster` only creates the Docker network and the kind cluster. Everything inside it is a Tilt resource, mostly a
real `helm upgrade --install --wait` release, so a stage starts only after the previous one is ready. A green `make sandbox/start`
therefore means the whole chain works, not just that manifests were applied. The reasoning is in
[decision 0002](../decisions/0002-sandbox-on-kind-and-tilt-with-modules.md).

## The chain

```mermaid
flowchart LR
    cni[CNI module] --> platform[Platform: CRDs, namespaces, certificates] -.-> mon[Monitoring, optional]
    platform --> gw[Gateway module]
    mon -.-> gw
    gw --> idp[IdP module] --> workloads --> e2e
```

`dev/sandbox/Tiltfile` reads `dev/sandbox/config/settings.env`, runs the cluster guards and composes the stages in
this order: the CNI module, the platform every gateway needs, the optional Prometheus and Grafana of `MONITORING=on`
([Monitoring](../../dev/sandbox/README.md#monitoring)), the gateway module, the identity provider module, the workloads and the e2e stage. Both make and the
`Tiltfile` take their settings from the same file, so `make test/e2e` computes the same e2e environment as the Tilt e2e
stage.

## Modules

A module is a folder with a `Tiltfile` that exposes `setup(cfg)` (CNI) or `setup(cfg, deps)` (identity provider, gateway) and returns the
name of the resource whose readiness means the module works. `dev/sandbox/Tiltfile` loads
`dev/sandbox/cni/<name>/`, `dev/sandbox/idps/<name>/` and `dev/sandbox/gateways/<name>/` by the names in `settings.env`, so adding a
module changes neither `dev/sandbox/Tiltfile` nor the Makefile. The contract (`cfg` attributes, required files, what "ready" means) is
in [module contract](../../dev/sandbox/README.md#module-contract); the steps to add one are in
[Adding a module](../../dev/sandbox/README.md#adding-a-module).

## Ingress paths

Cilium announces the address of the gateway's `LoadBalancer` Service on the sandbox network, and the host reaches it
over that address.

```mermaid
flowchart LR
    h[Host 443] --> fwd[Envoy forwarder container] --> lb[LB IP announced by Cilium] --> g[Gateway pod on the lease holder]
```

Docker Desktop's network is not routable from the host, so one Envoy container forwards the host ports to that
address. With `FORWARDER=off` (Linux only) the host dials the address directly.

The measured properties (outage on a rolling restart, client IP, restarts) are in
[Ingress](../../dev/sandbox/README.md#ingress).

### Inside the cluster

The sandbox names resolve to 127.0.0.1 through public DNS by default, which inside a pod is the pod itself. CoreDNS therefore answers
every name under the sandbox domain with the address of the gateway's Service, which the gateway module declares, so a
pod that calls `https://<name>.<domain>/` reaches the gateway on port 443 without internet DNS. Before the workloads
start, a Job proves it from a pod: the name resolves to the Service, not to 127.0.0.1, and the gateway answers HTTPS with
a certificate of the sandbox CA. Details are in [Hostnames](../../dev/sandbox/platform/README.md#hostnames).

## The suite

`test/e2e/` knows nothing gateway-specific. It reads its environment (domain, port, CA, known findings, the gateway
workload) and sends requests to the gateway, so the same tests could run against another environment. Each test has a
T-ID; the packages and the environment are listed in [end-to-end suite README](../../test/e2e/README.md).

Two kinds of test run against the sandbox:

- The black-box tests, one package per area of gateway behaviour.
- The node-level tests (`nodelevel`), which restart, kill and drain pods and run last and on their own. The ones that
  disrupt the cluster refuse any cluster that is not the kind sandbox.

### Known findings

A gateway may not match the contract yet. Such a gap is recorded as a known finding: the module lists the test ID in
`E2E_KNOWN_FINDINGS` in its `e2e.env`, with a reason, and the test skips with the first finding it recorded. Only a
documented insecure outcome may be a finding. A listed test that passes fails the run, so the list cannot go stale. The
rules are in [Known findings](../../test/e2e/README.md#known-findings).

## Mock services

`test/mock-services/` builds one binary whose roles stand in for the services the gateway talks to; real application
charts are installed next to them. Every route attaches to the Gateway named by `GATEWAY_REF`, so the apps never depend on the
gateway module. See [mock services README](../../test/mock-services/README.md) for the roles and endpoints.

The ticket store is a Redis of its own chart next to them, in the topology `TICKET_REDIS` selects: one node, a replication
or a Redis Cluster. Both gateway modules read the store's endpoint from the sandbox object, so one setting moves both;
the suite proves the replication and the sharding inside the store (T-48, T-49). See
[Ticket store](../../dev/sandbox/README.md#ticket-store).

## What an Envoy Gateway module provides

A gateway module has the same obligations whatever it installs. The Kong module and the Envoy Gateway module are the
working examples in `dev/sandbox/gateways/`; the table sets the Envoy Gateway module against Kong's.

| Obligation | Kong module | Envoy Gateway module |
| --- | --- | --- |
| Entry point | `Tiltfile` with `setup(cfg, deps)`, built with `gateway_module()` of `dev/sandbox/lib/modules.star` | the same |
| Ready means | the Gateway `GATEWAY_REF` is Programmed and answers HTTPS on the host port | the same, checked by a curl resource with retries |
| In-cluster names | `service` of `gateway_module()` names Kong's proxy Service | the same, naming the Service its controller creates for the Gateway |
| Gateway API CRDs | uses the ones `dev/sandbox/platform/platform.star` installs | the same, never its own |
| Gateway class and data plane | `GatewayClass` `kong`; Kong's chart creates the proxy Service | its own `GatewayClass` and the Envoy Gateway chart; the Service shape is set through the controller's proxy configuration, because the controller creates the Service |
| Service | a LoadBalancer pinned to the announced LB IP, as the [module contract](../../dev/sandbox/README.md#module-contract) defines it | the same result |
| Replicas | `gateway_replicas` pods, one per worker | the same |
| Listener Secrets | issued in `system` by the `listeners` of `dev/sandbox/platform/base/values.yaml` | the same; another Secret name means another entry there |
| Behaviour under test | implemented by the `kong-plugins` chart against the mock services | implemented with the umbrella chart's Envoy Gateway resources and the external authorization service of `services/envoy-gateway-ext-authz` |
| `e2e.env` | the keys of the module contract, with Kong's gaps listed and explained | the same keys, with its own gaps listed and explained, and the metric names it serves |
| `README.md` and results | module resources, deviations from a production setup, known gaps, `BASELINE.md` | the same |

Which behaviour belongs to the service and which to Envoy Gateway's own features is settled in
[decision 0004](../decisions/0004-the-service-decides-the-gateway-attaches.md); how a route chooses its mode, with an
annotation on its HTTPRoute that the service reads under one SecurityPolicy, in
[decision 0010](../decisions/0010-choose-the-auth-mode-by-an-annotation-on-the-teams-httproute.md); why the service also
verifies the tokens of the JWT mode itself, rather than Envoy Gateway's JWT validation, is in
[decision 0009](../decisions/0009-keep-the-key-set-handling-in-the-service.md).

## Two gateways side by side

The combined module runs the Kong and Envoy Gateway modules in one cluster, each with its own Gateway and address, and
the forwarder places new connections between them by weight. Both serve every route, and both use one ticket store, so a
ticket minted on one is redeemed on the other. The reasons are in
[decision 0005](../decisions/0005-two-gateways-side-by-side-without-a-bridge.md); the mechanism is
[Combined gateways](../../dev/sandbox/README.md#combined-gateways); what the setup has shown is in the
[evidence](../reference/evidence.md).
