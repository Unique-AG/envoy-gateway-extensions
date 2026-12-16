# Documentation

Everything that is not in the README of a single component, in the order a reader needs it. Pick the section that
matches what you do.

## Start here

- [What this repository is](../README.md): the project, its status and how to try it.
- [How a request is checked](concepts/request-flows/README.md): the path from a client through the proxy and the
  authorization service to a backend, and what the client sees when a step refuses.
- [Glossary](reference/glossary.md): the terms these pages use, from Check to snapshot.

## For application teams

- [Put your route behind the gateway](how-to/put-a-route-behind-the-gateway.md): pick a mode, annotate the HTTPRoute,
  get the namespace granted and test it with curl.
- [JWT mode](concepts/request-flows/jwt.md): send a bearer token and what the refusals mean.
- [API-key mode](concepts/request-flows/api-key.md): send an API key and which roles it answers.
- [WebSocket tickets](concepts/request-flows/websocket-ticket.md): trade a token for a single-use ticket for the upgrade.
- [Public and blocked routes](concepts/request-flows/public-and-blocked.md): routes without authentication, routes
  that refuse everything and how a route's mode is found.
- [Header trust](concepts/request-flows/header-trust.md): which headers are removed, which are set and what a backend
  receives.

## For operators

- [Deploy with the Helm charts](../charts/envoy-gateway-extensions/README.md): the proxy fleet and the policies that
  point it at the service.
- [The service chart](../charts/envoy-gateway-ext-authz/README.md): what it deploys and how to install it on its own.
- [The authorization service](../services/envoy-gateway-ext-authz/README.md): ports, decisions and configuration.
- [Failure paths](concepts/request-flows/failure-paths.md): what a client gets when the service or a dependency is down.
- [Kong and Envoy Gateway compared](concepts/request-flows/kong-comparison.md): the defaults of each gateway and the
  measured differences.
- [Versioning](reference/versioning.md): which change raises which part of a version.
- [Publish a release](how-to/publish.md): cut a release and follow snapshots.

## For contributors

- [Contributing](../CONTRIBUTING.md): propose a change, what CI checks and how reviews work.
- [How the sandbox fits together](concepts/sandbox-architecture.md): kind, Tilt, the modules, the ingress paths and
  the tests.
- [The sandbox guide](../dev/sandbox/README.md): the module contract, the settings and the CI runs.
- [The end-to-end tests](../test/e2e/README.md): test IDs, environment and known findings.
- [Checks](reference/checks.md): which check enforces which rule and the command that runs it.
- [Evidence](reference/evidence.md): what the sandbox shows about replacing Kong and what it cannot show.
- [Pinned versions](reference/pins.md): the versions the repository pins and where each is set.

## Decisions

Why the repository is the way it is. [Decision records](decisions/README.md) explains how to write one.

- [0001 Record decisions](decisions/0001-record-decisions.md)
- [0002 Build the sandbox on kind and Tilt with pluggable modules](decisions/0002-sandbox-on-kind-and-tilt-with-modules.md)
- [0004 The service decides every request, Envoy Gateway resources attach, strip, limit and answer](decisions/0004-the-service-decides-the-gateway-attaches.md)
- [0005 Run the old and the new gateway side by side, with a shared ticket store and no bridge](decisions/0005-two-gateways-side-by-side-without-a-bridge.md)
- [0006 Ship the service as a module and a chart, wrapped by an umbrella chart, with the controller installed separately](decisions/0006-ship-a-service-module-a-service-chart-and-an-umbrella-chart.md)
- [0007 Keep the service's own metric names; the suite reads each gateway's names from its module](decisions/0007-keep-the-services-metric-names-and-read-each-gateways-names-from-its-module.md)
- [0008 Release every artifact under one version, staged and tested before it is public](decisions/0008-release-every-artifact-under-one-version.md)
- [0009 Keep the key-set handling in the service, without a JWKS library or the gateway's JWT validation](decisions/0009-keep-the-key-set-handling-in-the-service.md)
- [0010 Choose the auth mode by an annotation on the team's HTTPRoute, under one SecurityPolicy](decisions/0010-choose-the-auth-mode-by-an-annotation-on-the-teams-httproute.md)
