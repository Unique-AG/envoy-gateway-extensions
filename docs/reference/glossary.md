# Glossary

The terms the documentation uses for the gateway, the authorization service and the sandbox, in alphabetical order.

## Check

One question the proxy asks the authorization service about a request: may it go on? The proxy sends the method, the
path, the headers and the route's metadata, and the service answers with an allow (and the identity headers to set) or
with the status and body for the client. See [Request flows](../concepts/request-flows/README.md).

## ext_authz

Envoy's external authorization filter and the gRPC API it speaks. The proxy asks a separate service about every request
and applies the answer; here the service is the [authorization service](../../services/envoy-gateway-ext-authz/README.md).

## Grant

The permission of a namespace to use a [mode](#mode) other than `jwt` on its routes. The gateway team sets the grants in
the service's configuration (`routes.allowedModes`). A route that asks for a mode its namespace is not granted is refused
with 403.

## Key set (JWKS)

The public keys an identity provider publishes at a URL. The service fetches them, keeps them for a while and checks a
token's signature with the key the token names.

## Mode

How a route is treated by the gateway: `jwt` (the default), `api-key`, `public` or `blocked`. The team chooses it with
the annotation `gateway.envoyproxy.io/unique-auth` on its HTTPRoute, within the modes its namespace is
[granted](#grant). See [Put your route behind the gateway](../how-to/put-a-route-behind-the-gateway.md).

## Sandbox module

A folder under `dev/sandbox` that installs one part of the local cluster (a network plugin, an identity provider or a
gateway) behind a contract the sandbox defines, so a part can be swapped without touching the others. See the
[sandbox architecture](../concepts/sandbox-architecture.md).

## Snapshot

A pre-release version built from `main` and published without a tag or a GitHub release, for test environments. A
release is the version a maintainer approves. See [Publish a release](../how-to/publish.md).

## T-xx test ID

The number of a test in the [end-to-end test catalogue](../../test/e2e/README.md), for example T-43. The documentation
cites it next to a behaviour so the reader can find the test that shows it.

## Ticket

A short-lived credential that works once, which a browser gets in exchange for its token so it can open a WebSocket,
because a browser cannot send an `Authorization` header with the upgrade. See
[WebSocket tickets](../concepts/request-flows/websocket-ticket.md).

## Umbrella chart

The Helm chart `envoy-gateway-extensions`, which wraps the service chart and adds the proxy fleet and the policies that
point the proxies at the service. The documentation also calls it the
[gateway chart](../../charts/envoy-gateway-extensions/README.md).

## Validator

The API key validator: the service the authorization service asks whether an API key is valid for a company and an app,
and which roles it carries. See [API-key mode](../concepts/request-flows/api-key.md).
