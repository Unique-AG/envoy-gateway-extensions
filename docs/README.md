# Documentation

One entry point for everything that is not in a component's own README. Pages cut across components; the READMEs beside
the code stay the reference for their component. `make policy/repo` fails on a stale make target, path, link or anchor in
any Markdown file.

<!-- site-index:begin (generated from docs/site.yaml by make policy/pins; do not edit) -->

## By audience

### Application teams

| Page | Kind | What it covers |
| --- | --- | --- |
| [Request flows](concepts/request-flows/README.md) | concept | How a request travels through Envoy Gateway and the authorization service, and what a client sees when a step fails |
| [JWT mode](concepts/request-flows/jwt.md) | concept | The default mode: a bearer token checked against the identity provider's key set, the refusals and key rotation |
| [API-key mode](concepts/request-flows/api-key.md) | concept | A key the API key validator vouches for, the roles it answers and what reaches the backend |
| [WebSocket tickets](concepts/request-flows/websocket-ticket.md) | concept | Mint a single-use ticket with a token and redeem it on the WebSocket upgrade |
| [Public and blocked routes](concepts/request-flows/public-and-blocked.md) | concept | Routes without authentication, blocked routes and how a route's mode is found |
| [Header trust](concepts/request-flows/header-trust.md) | concept | Which headers the proxy removes, which the service sets and what each backend receives |

### Operators

| Page | Kind | What it covers |
| --- | --- | --- |
| [Failure paths](concepts/request-flows/failure-paths.md) | concept | What a client gets when the service, a dependency or the ticket store is down, and the signal |
| [Kong and Envoy Gateway compared](concepts/request-flows/kong-comparison.md) | concept | The default of each gateway, how a route gets its mode and the measured differences |
| [Versioning](reference/versioning.md) | reference | Which change raises which part of a release version |
| [Publish](how-to/publish.md) | how-to | Cut a release, follow snapshots and set up the repository so publishing can run |
| [envoy-gateway-ext-authz](../charts/envoy-gateway-ext-authz/README.md) | reference | The service chart: what it deploys, how it is configured and installed on its own |
| [envoy-gateway-extensions](../charts/envoy-gateway-extensions/README.md) | reference | The umbrella chart: the proxy fleet and the policies that point the proxies at the service |
| [envoy-gateway-ext-authz](../services/envoy-gateway-ext-authz/README.md) | reference | The external authorization service: ports, decisions and configuration |

### Contributors

| Page | Kind | What it covers |
| --- | --- | --- |
| [envoy-gateway-extensions](../README.md) | concept | What the repository is, its status and how to run the sandbox |
| [Contributing](../CONTRIBUTING.md) | how-to | Propose a change, what CI checks and how reviews work |
| [Sandbox architecture](concepts/sandbox-architecture.md) | concept | How the sandbox fits together |
| [Checks](reference/checks.md) | reference | Which check enforces which rule, and the target that runs it |
| [Pinned versions](reference/pins.md) | reference | The pinned versions and where each is set (generated) |
| [Evidence](reference/evidence.md) | reference | What the sandbox shows about replacing Kong, and what it cannot show |
| [Decision records](decisions/README.md) | decision | The decision records and how to write one |
| [0001 Record decisions](decisions/0001-record-decisions.md) | decision | Why decisions are recorded in the repository |
| [0002 Build the sandbox on kind and Tilt with pluggable modules](decisions/0002-sandbox-on-kind-and-tilt-with-modules.md) | decision | Why the sandbox is built on kind and Tilt with pluggable modules |
| [0003 Keep Claude Code instructions thin and let checks enforce the rules](decisions/0003-claude-code-instructions-over-enforced-checks.md) | decision | Why the Claude Code instructions stay thin and checks enforce the rules |
| [0004 The service decides every request, Envoy Gateway resources attach, strip, limit and answer](decisions/0004-the-service-decides-the-gateway-attaches.md) | decision | Why the service decides every request and the Envoy Gateway resources only attach, strip, limit and answer |
| [0005 Run the old and the new gateway side by side, with a shared ticket store and no bridge](decisions/0005-two-gateways-side-by-side-without-a-bridge.md) | decision | Why the old and the new gateway run side by side with a shared ticket store and no bridge |
| [0006 Ship the service as a module and a chart, wrapped by an umbrella chart, with the controller installed separately](decisions/0006-ship-a-service-module-a-service-chart-and-an-umbrella-chart.md) | decision | Why the service ships as a module and a chart wrapped by an umbrella chart, with the controller installed separately |
| [0007 Keep the service's own metric names; the suite reads each gateway's names from its module](decisions/0007-keep-the-services-metric-names-and-read-each-gateways-names-from-its-module.md) | decision | Why the service keeps its own metric names and the suite reads each gateway's names from its module |
| [0008 Release every artifact under one version, staged and tested before it is public](decisions/0008-release-every-artifact-under-one-version.md) | decision | Why every artifact is released under one version, staged and tested before it is public |
| [0009 Keep the key-set handling in the service, without a JWKS library or the gateway's JWT validation](decisions/0009-keep-the-key-set-handling-in-the-service.md) | decision | Why the key-set handling stays in the service, without a JWKS library or the gateway's JWT validation |
| [0010 Choose the auth mode by an annotation on the team's HTTPRoute, under one SecurityPolicy](decisions/0010-choose-the-auth-mode-by-an-annotation-on-the-teams-httproute.md) | decision | Why the auth mode is chosen by an annotation on the team's HTTPRoute under one SecurityPolicy |
| [Gateway sandbox](../dev/sandbox/README.md) | reference | Module contract, settings, ingress and the CI runs of the sandbox |
| [Sandbox platform](../dev/sandbox/platform/README.md) | reference | Kind config, isolation, certificates, the forwarder and the hostnames |
| [Sandbox workloads](../dev/sandbox/workloads/README.md) | reference | The mock services and backend releases, and their placement |
| [CNI module: Cilium](../dev/sandbox/cni/cilium/README.md) | reference | What the Cilium module installs and the load balancer IP it announces |
| [IdP module: mock](../dev/sandbox/idps/mock/README.md) | reference | The default identity provider and its place in the chain |
| [IdP module: zitadel](../dev/sandbox/idps/zitadel/README.md) | reference | A real Zitadel with its login page, provisioned by a setup run |
| [Gateway module: Kong](../dev/sandbox/gateways/kong/README.md) | reference | The Kong configuration, the changes kind needs and known behaviour |
| [Gateway module: Envoy Gateway](../dev/sandbox/gateways/envoy-gateway/README.md) | reference | The controller, the proxy fleet and the umbrella chart in the sandbox, and the known gaps |
| [Combined gateway module](../dev/sandbox/gateways/combined/README.md) | reference | Kong and Envoy Gateway side by side, and the traffic shift |
| [Gateway e2e tests](../test/e2e/README.md) | reference | Test IDs, environment, known findings and node-level tests |
| [mock-services](../test/mock-services/README.md) | reference | The mock services and their endpoints |

## By kind

| Kind | Pages |
| --- | --- |
| How-to guides (solve a task) | [Contributing](../CONTRIBUTING.md), [Publish](how-to/publish.md) |
| Reference (look up) | [Checks](reference/checks.md), [Pinned versions](reference/pins.md), [Evidence](reference/evidence.md), [Versioning](reference/versioning.md), [Gateway sandbox](../dev/sandbox/README.md), [Sandbox platform](../dev/sandbox/platform/README.md), [Sandbox workloads](../dev/sandbox/workloads/README.md), [CNI module: Cilium](../dev/sandbox/cni/cilium/README.md), [IdP module: mock](../dev/sandbox/idps/mock/README.md), [IdP module: zitadel](../dev/sandbox/idps/zitadel/README.md), [Gateway module: Kong](../dev/sandbox/gateways/kong/README.md), [Gateway module: Envoy Gateway](../dev/sandbox/gateways/envoy-gateway/README.md), [Combined gateway module](../dev/sandbox/gateways/combined/README.md), [Gateway e2e tests](../test/e2e/README.md), [mock-services](../test/mock-services/README.md), [envoy-gateway-ext-authz](../charts/envoy-gateway-ext-authz/README.md), [envoy-gateway-extensions](../charts/envoy-gateway-extensions/README.md), [envoy-gateway-ext-authz](../services/envoy-gateway-ext-authz/README.md) |
| Concepts (explain) | [envoy-gateway-extensions](../README.md), [Sandbox architecture](concepts/sandbox-architecture.md), [Request flows](concepts/request-flows/README.md), [JWT mode](concepts/request-flows/jwt.md), [API-key mode](concepts/request-flows/api-key.md), [WebSocket tickets](concepts/request-flows/websocket-ticket.md), [Public and blocked routes](concepts/request-flows/public-and-blocked.md), [Header trust](concepts/request-flows/header-trust.md), [Failure paths](concepts/request-flows/failure-paths.md), [Kong and Envoy Gateway compared](concepts/request-flows/kong-comparison.md) |
| Decisions (why) | [Decision records](decisions/README.md), [0001 Record decisions](decisions/0001-record-decisions.md), [0002 Build the sandbox on kind and Tilt with pluggable modules](decisions/0002-sandbox-on-kind-and-tilt-with-modules.md), [0003 Keep Claude Code instructions thin and let checks enforce the rules](decisions/0003-claude-code-instructions-over-enforced-checks.md), [0004 The service decides every request, Envoy Gateway resources attach, strip, limit and answer](decisions/0004-the-service-decides-the-gateway-attaches.md), [0005 Run the old and the new gateway side by side, with a shared ticket store and no bridge](decisions/0005-two-gateways-side-by-side-without-a-bridge.md), [0006 Ship the service as a module and a chart, wrapped by an umbrella chart, with the controller installed separately](decisions/0006-ship-a-service-module-a-service-chart-and-an-umbrella-chart.md), [0007 Keep the service's own metric names; the suite reads each gateway's names from its module](decisions/0007-keep-the-services-metric-names-and-read-each-gateways-names-from-its-module.md), [0008 Release every artifact under one version, staged and tested before it is public](decisions/0008-release-every-artifact-under-one-version.md), [0009 Keep the key-set handling in the service, without a JWKS library or the gateway's JWT validation](decisions/0009-keep-the-key-set-handling-in-the-service.md), [0010 Choose the auth mode by an annotation on the team's HTTPRoute, under one SecurityPolicy](decisions/0010-choose-the-auth-mode-by-an-annotation-on-the-teams-httproute.md) |

<!-- site-index:end -->

## The documentation site

The pages listed in [docs/site.yaml](site.yaml) are also published as a site, built from these Markdown files as they
are. Everything runs through make; Hugo and Dart Sass are installed into `.tools` by make, so there is nothing to
install by hand and no Node is needed.

| Command | What it does |
| --- | --- |
| `make docs/serve` | Serves the site on <http://localhost:1313> and rebuilds it when a page changes |
| `make docs/build` | Builds the site into `.tools/docs-site/public` |
| `make docs/check` | Builds the site, then fails on a broken link or anchor, on a page that is not listed and on a request to another host |

`make check` runs `make docs/check`. A pull request that changes a page, the manifest or the site files uploads the
built site as a workflow artifact for review; serve the unpacked folder with any static file server.

- A page needs an entry in `docs/site.yaml` (audience, kind, order, summary and the paths it describes) to be published;
  a Markdown file under `docs/` that is not listed fails `make policy/repo`. After an edit, `make policy/pins`
  regenerates the tables above.
- The source stays plain GitHub Markdown: the first heading is the page title, links are relative and need no front
  matter. The staging resolves a link to a published page into a link of the site and a link to any other file into a
  link to that file on GitHub.
- The site loads nothing from another host, in the build or in the browser: Mermaid and the search index are served
  from the site itself, and a remote image in a page is replaced by its text.
- The Hugo configuration and the few overrides of the theme are in `docs/hugo`, each override with its reason in its
  first line. The staging tool is `dev/tools/docs-site`; the versions are pinned in `make/docs.mk`.

## Where a page belongs

- A change of behaviour updates the page that describes it in the same pull request.
- Facts about one component go in its README; a topic that spans components goes here.
- A choice that is costly to reverse gets a [decision record](decisions/README.md), and the page it explains links to it.
- Pages link to each other and to the READMEs instead of repeating them. Diagrams are Mermaid blocks, which GitHub and
  the site render, so there is no image to regenerate. The request flows need more control over layout than Mermaid
  gives, so their diagrams are SVG files written by hand in the `img/` folder beside the pages: edit the file, there is
  no source to export from. `make policy/repo` checks that every SVG has a viewBox, a title and a description and
  nothing that loads or runs from outside the file; check a changed diagram in GitHub's light and dark theme.
