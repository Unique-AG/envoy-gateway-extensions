# Sandbox architecture

The sandbox is a local Kubernetes cluster that runs the gateway with mock services. A test suite sends real requests
through it and checks that the gateway behaves as the suite expects.

> [!TIP]
> **In short**
>
> - [kind](https://kind.sigs.k8s.io/) runs the cluster in Docker on your machine.
> - [Tilt](https://tilt.dev/) installs the parts one after the other, and shows their state.
> - Each part is a [module](../reference/glossary.md#sandbox-module) you can swap: the network plugin, the identity
>   provider, the gateway.
> - The suite knows nothing about the gateway it tests. It only reads its settings and sends requests.

This page explains how the parts fit. The [sandbox guide](../../dev/sandbox/README.md) holds the details.

![Sandbox architecture: a developer or CI starts Tilt and the suite, Tilt installs the CNI, gateway, identity provider and workloads into the kind cluster, and the suite sends requests to the gateway module](img/sandbox-architecture.svg)

## Why kind and Tilt

Each stage is a real Helm release that waits until it is ready. A stage starts only after the previous one is ready.
So a green `make sandbox/start` means the whole chain works, not just that files were applied.
[Decision 0002](../decisions/0002-sandbox-on-kind-and-tilt-with-modules.md) has the reasoning.

## The chain

![The chain Tilt installs: CNI module, platform, optional monitoring, gateway module, identity provider module, workloads and the E2E stage](img/sandbox-chain.svg)

Tilt installs the stages in this order:

1. the network plugin (CNI) module
2. the platform every gateway needs
3. optional monitoring with Prometheus and Grafana ([Monitoring](../../dev/sandbox/README.md#monitoring))
4. the gateway module
5. the identity provider module
6. the workloads: mock services and test backends
7. the end-to-end tests

Make and Tilt read the same settings file, so both run the tests with the same environment.

## Modules

A module is a folder that installs one part. The sandbox loads each module by the name in its settings. Adding a
module changes no other file. The [module contract](../../dev/sandbox/README.md#module-contract) says what a module
must provide. [Adding a module](../../dev/sandbox/README.md#adding-a-module) has the steps.

Every gateway module meets the same obligations. The [Envoy Gateway module](../../dev/sandbox/gateways/envoy-gateway/README.md)
is the working example.

<details><summary>Details</summary>

| Obligation | Envoy Gateway module |
| --- | --- |
| Ready means | the Gateway is programmed and answers HTTPS on the host port |
| Gateway API CRDs | the platform's, never its own |
| Gateway class and data plane | its own class and the Envoy Gateway chart |
| Service | a load balancer on the announced address, as the module contract defines |
| Replicas | one gateway pod per worker |
| Behaviour under test | the gateway chart and the authorization service of this repository |
| Test settings | the contract's keys, its known gaps with reasons, and its metric names |
| README | its resources, how it differs from production, and its test results |

</details>

## How requests get in

The network plugin announces the gateway's load balancer address on the sandbox network. On macOS that network is not
reachable from the host, so a small Envoy container forwards the host ports to the address. On Linux the host can
dial the address directly.

![Ingress path: host, Envoy forwarder, load balancer address announced by Cilium, gateway pod on the lease holder](img/sandbox-ingress.svg)

Inside the cluster, the sandbox's host names resolve to the gateway's Service. A pod can call
`https://<name>.<domain>/` and reach the gateway. A check proves this before the workloads start.

[Ingress](../../dev/sandbox/README.md#ingress) and [Hostnames](../../dev/sandbox/platform/README.md#hostnames) have the
details.

## The suite

The [end-to-end suite](../../test/e2e/README.md) sends requests to the gateway and checks the answers. Each test has a
[test ID](../reference/glossary.md#t-xx-test-id). There are two kinds of test:

- Black-box tests, one package per area of gateway behaviour.
- Node-level tests, which restart, kill and drain pods. They run last, and only against the sandbox.

A gateway may not meet the contract yet. Its module then lists the gap as a known finding, with a reason. A listed test
that starts passing fails the run, so the list cannot go stale. [Known findings](../../test/e2e/README.md#known-findings)
has the rules.

## Mock services

The [mock services](../../test/mock-services/README.md) stand in for the services the gateway talks to: the identity
provider, the API key validator and the backends.

The ticket store is a Redis next to them. It runs as one node, with replicas, or as a cluster. One setting chooses
which ([Ticket store](../../dev/sandbox/README.md#ticket-store)).

## Two gateways in one cluster

A combined module runs two gateway modules side by side. Both serve every route and share one ticket store. The
forwarder splits new connections between them by weight. [Combined gateways](../../dev/sandbox/README.md#combined-gateways)
explains how. The [evidence](../reference/evidence.md) says what this setup has shown.

Which behaviour belongs to the service and which to Envoy Gateway is in
[decision 0004](../decisions/0004-the-service-decides-the-gateway-attaches.md).
