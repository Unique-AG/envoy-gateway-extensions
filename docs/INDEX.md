# Documentation index

The pages of the documentation site by audience and by kind, generated from [docs/site.yaml](site.yaml). This file is
for maintainers and is not part of the site; readers start at [Get started](README.md). A page needs an entry in
`docs/site.yaml` (section, audience, kind, order, summary and the paths it describes) to be published, and
`make policy/pins` regenerates the tables below after an edit.

<!-- site-index:begin (generated from docs/site.yaml by make policy/pins; do not edit) -->

## By audience

### Application teams

| Page | Kind | What it covers |
| --- | --- | --- |
| [Use the gateway](use-the-gateway.md) | reference | Put a route behind the gateway and how each mode checks a request |
| [Put your route behind the gateway](how-to/put-a-route-behind-the-gateway.md) | how-to | Pick a mode, annotate the HTTPRoute and test what a client and the backend see |
| [How a request is checked](concepts/request-flows/README.md) | concept | How a request travels through Envoy Gateway and the authorization service, and what a client sees when a step fails |
| [JWT mode](concepts/request-flows/jwt.md) | concept | The default mode: a bearer token checked against the identity provider's key set, the refusals and key rotation |
| [API-key mode](concepts/request-flows/api-key.md) | concept | A key the API key validator vouches for, the roles it answers and what reaches the backend |
| [WebSocket tickets](concepts/request-flows/websocket-ticket.md) | concept | Mint a single-use ticket with a token and redeem it on the WebSocket upgrade |
| [Public and blocked routes](concepts/request-flows/public-and-blocked.md) | concept | Routes without authentication, blocked routes and how a route's mode is found |
| [Header trust](concepts/request-flows/header-trust.md) | concept | Which headers the proxy removes, which the service sets and what each backend receives |
| [Glossary](reference/glossary.md) | reference | The terms the documentation uses for the gateway, the authorization service and the sandbox |

### Operators

| Page | Kind | What it covers |
| --- | --- | --- |
| [Run the gateway](run-the-gateway.md) | reference | Deploy and configure the gateway, pick a version and know what happens when a part is down |
| [Gateway Helm chart](../charts/envoy-gateway-extensions/README.md) | reference | The umbrella chart: the proxy fleet and the policies that point the proxies at the service |
| [Service Helm chart](../charts/envoy-gateway-ext-authz/README.md) | reference | The service chart: what it deploys, how it is configured and installed on its own |
| [Authorization service](reference/authorization-service.md) | reference | What the authorization service decides, its ports, how it is deployed, and its health and metrics |
| [Versions and snapshots](how-to/versions-and-snapshots.md) | how-to | Which version to pin, what a snapshot is and how long it stays |
| [When a part fails](concepts/request-flows/failure-paths.md) | concept | What a client gets when the service, a dependency or the ticket store is down, and the signal |
| [Reference](reference.md) | reference | Look up the service's configuration, the behaviour, the chart values, the terms, the versioning rules and the pinned versions |
| [Authorization service configuration](reference/authorization-service-configuration.md) | reference | Every key of the service's configuration file and every environment variable, with its default (generated) |
| [Authorization service behaviour](reference/authorization-service-behaviour.md) | reference | The route modes, the decisions, the identity headers, the transport security and the contracts the service keeps |
| [Gateway chart values](reference/gateway-chart-values.md) | reference | Every value of the gateway chart with its type, default and meaning (generated) |
| [Service chart values](reference/service-chart-values.md) | reference | Every value of the service chart with its type, default and meaning (generated) |
| [Versioning rules](reference/versioning.md) | reference | Which change raises which part of a release version |

### Contributors

| Page | Kind | What it covers |
| --- | --- | --- |
| [Envoy Gateway Extensions](../README.md) | concept | What the repository is, where to start by role and how to try the sandbox |
| [Get started](README.md) | reference | What the gateway is and which section to read first |
| [Build and contribute](build-and-contribute.md) | reference | Change the code, the charts or the docs, run the sandbox and the tests, and cut a release |
| [Contributing](../CONTRIBUTING.md) | how-to | Propose a change, what CI checks, how reviews work and how the documentation is kept |
| [Cut a release](how-to/cut-a-release.md) | how-to | What starts a release, how to merge the release pull request and how to change its version |
| [Checks](reference/checks.md) | reference | Which check enforces which rule, and the target that runs it |
| [Sandbox guide](../dev/sandbox/README.md) | reference | Module contract, settings, ingress and the CI runs of the sandbox |
| [Sandbox architecture](concepts/sandbox-architecture.md) | concept | How the sandbox fits together |
| [Sandbox platform](../dev/sandbox/platform/README.md) | reference | Kind config, isolation, certificates, the forwarder and the hostnames |
| [Sandbox workloads](../dev/sandbox/workloads/README.md) | reference | The mock services and backend releases, and their placement |
| [Gateway module: Envoy Gateway](../dev/sandbox/gateways/envoy-gateway/README.md) | reference | The controller, the proxy fleet and the umbrella chart in the sandbox, and the known gaps |
| [Identity provider module: mock](../dev/sandbox/idps/mock/README.md) | reference | The default identity provider and its place in the chain |
| [Identity provider module: Zitadel](../dev/sandbox/idps/zitadel/README.md) | reference | A real Zitadel with its login page, provisioned by a setup run |
| [Network module: Cilium](../dev/sandbox/cni/cilium/README.md) | reference | What the Cilium module installs and the load balancer IP it announces |
| [What the sandbox shows](reference/evidence.md) | reference | What the sandbox shows, and what it cannot show |
| [Test suite](../test/e2e/README.md) | reference | Test IDs, environment, known findings and node-level tests |
| [Mock services](../test/mock-services/README.md) | reference | The mock services and their endpoints |
| [Decision records](decisions/README.md) | decision | The decision records and how to write one |
| [0001 Record decisions](decisions/0001-record-decisions.md) | decision | Why decisions are recorded in the repository |
| [0002 Build the sandbox on kind and Tilt with pluggable modules](decisions/0002-sandbox-on-kind-and-tilt-with-modules.md) | decision | Why the sandbox is built on kind and Tilt with pluggable modules |
| [0004 The service decides every request, Envoy Gateway resources attach, strip, limit and answer](decisions/0004-the-service-decides-the-gateway-attaches.md) | decision | Why the service decides every request and the Envoy Gateway resources only attach, strip, limit and answer |
| [0006 Ship the service as a module and a chart, wrapped by an umbrella chart, with the controller installed separately](decisions/0006-ship-a-service-module-a-service-chart-and-an-umbrella-chart.md) | decision | Why the service ships as a module and a chart wrapped by an umbrella chart, with the controller installed separately |
| [0007 Keep the service's own metric names; the suite reads each gateway's names from its module](decisions/0007-keep-the-services-metric-names-and-read-each-gateways-names-from-its-module.md) | decision | Why the service keeps its own metric names and the suite reads each gateway's names from its module |
| [0008 Release every artifact under one version, staged and tested before it is public](decisions/0008-release-every-artifact-under-one-version.md) | decision | Why every artifact is released under one version, staged and tested before it is public |
| [0009 Keep the key-set handling in the service, without a JWKS library or the gateway's JWT validation](decisions/0009-keep-the-key-set-handling-in-the-service.md) | decision | Why the key-set handling stays in the service, without a JWKS library or the gateway's JWT validation |
| [0010 Choose the auth mode by an annotation on the team's HTTPRoute, under one SecurityPolicy](decisions/0010-choose-the-auth-mode-by-an-annotation-on-the-teams-httproute.md) | decision | Why the auth mode is chosen by an annotation on the team's HTTPRoute under one SecurityPolicy |
| [Pinned versions](reference/pins.md) | reference | The pinned versions and where each is set (generated) |

## By kind

| Kind | Pages |
| --- | --- |
| How-to guides (solve a task) | [Put your route behind the gateway](how-to/put-a-route-behind-the-gateway.md), [Versions and snapshots](how-to/versions-and-snapshots.md), [Contributing](../CONTRIBUTING.md), [Cut a release](how-to/cut-a-release.md) |
| Reference (look up) | [Get started](README.md), [Use the gateway](use-the-gateway.md), [Run the gateway](run-the-gateway.md), [Gateway Helm chart](../charts/envoy-gateway-extensions/README.md), [Service Helm chart](../charts/envoy-gateway-ext-authz/README.md), [Authorization service](reference/authorization-service.md), [Build and contribute](build-and-contribute.md), [Checks](reference/checks.md), [Sandbox guide](../dev/sandbox/README.md), [Sandbox platform](../dev/sandbox/platform/README.md), [Sandbox workloads](../dev/sandbox/workloads/README.md), [Gateway module: Envoy Gateway](../dev/sandbox/gateways/envoy-gateway/README.md), [Identity provider module: mock](../dev/sandbox/idps/mock/README.md), [Identity provider module: Zitadel](../dev/sandbox/idps/zitadel/README.md), [Network module: Cilium](../dev/sandbox/cni/cilium/README.md), [What the sandbox shows](reference/evidence.md), [Test suite](../test/e2e/README.md), [Mock services](../test/mock-services/README.md), [Reference](reference.md), [Authorization service configuration](reference/authorization-service-configuration.md), [Authorization service behaviour](reference/authorization-service-behaviour.md), [Gateway chart values](reference/gateway-chart-values.md), [Service chart values](reference/service-chart-values.md), [Glossary](reference/glossary.md), [Versioning rules](reference/versioning.md), [Pinned versions](reference/pins.md) |
| Concepts (explain) | [Envoy Gateway Extensions](../README.md), [How a request is checked](concepts/request-flows/README.md), [JWT mode](concepts/request-flows/jwt.md), [API-key mode](concepts/request-flows/api-key.md), [WebSocket tickets](concepts/request-flows/websocket-ticket.md), [Public and blocked routes](concepts/request-flows/public-and-blocked.md), [Header trust](concepts/request-flows/header-trust.md), [When a part fails](concepts/request-flows/failure-paths.md), [Sandbox architecture](concepts/sandbox-architecture.md) |
| Decisions (why) | [Decision records](decisions/README.md), [0001 Record decisions](decisions/0001-record-decisions.md), [0002 Build the sandbox on kind and Tilt with pluggable modules](decisions/0002-sandbox-on-kind-and-tilt-with-modules.md), [0004 The service decides every request, Envoy Gateway resources attach, strip, limit and answer](decisions/0004-the-service-decides-the-gateway-attaches.md), [0006 Ship the service as a module and a chart, wrapped by an umbrella chart, with the controller installed separately](decisions/0006-ship-a-service-module-a-service-chart-and-an-umbrella-chart.md), [0007 Keep the service's own metric names; the suite reads each gateway's names from its module](decisions/0007-keep-the-services-metric-names-and-read-each-gateways-names-from-its-module.md), [0008 Release every artifact under one version, staged and tested before it is public](decisions/0008-release-every-artifact-under-one-version.md), [0009 Keep the key-set handling in the service, without a JWKS library or the gateway's JWT validation](decisions/0009-keep-the-key-set-handling-in-the-service.md), [0010 Choose the auth mode by an annotation on the team's HTTPRoute, under one SecurityPolicy](decisions/0010-choose-the-auth-mode-by-an-annotation-on-the-teams-httproute.md) |

<!-- site-index:end -->
