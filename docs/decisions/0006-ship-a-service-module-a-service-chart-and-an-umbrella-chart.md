# 0006 Ship the service as a module and a chart, wrapped by an umbrella chart, with the controller installed separately

## Status

Accepted

## Context

A tenant needs the service, the policies that point the proxies at it, and the proxy fleet. The Envoy Gateway controller
and its CRDs are cluster-wide and have their own lifecycle and version; a chart that installs them would fight another
tenant's installation, and a CRD in a chart cannot be upgraded by Helm.

The options were one chart with everything, the service chart alone with the policies written by each tenant, and two
charts with the controller left out.

## Decision

Three deliverables, each with its own check:

- the Go module `services/envoy-gateway-ext-authz`, its image and its Go checks;
- the chart `charts/envoy-gateway-ext-authz`, which only runs the service and takes the service's configuration file as
  it is;
- the umbrella chart `charts/envoy-gateway-extensions`, which depends on the service chart and writes the Envoy Gateway
  objects around it: GatewayClass and EnvoyProxy, an optional Gateway and the policies.

The Envoy Gateway controller and its CRDs are installed separately, before the umbrella chart; the charts refer to the
kinds only and are checked against the CRDs of the version the sandbox pins. Publishing the image and the charts is
gated by a repository variable and is off by default.

## Consequences

- A tenant upgrades the controller and the extension independently.
- A tenant that already owns a Gateway names it in the values instead of creating one.
- The charts are rendered and schema-checked in CI without a cluster, and installed in the sandbox for the suite.
- Releasing is a deliberate act: raise the chart version and set the variable.
- The service chart deploys the image tag of its `appVersion` by default. The publishing job adds that tag once, to
  the image of the commit that first publishes it, and never moves it; a new image under the default needs a new
  `appVersion`.
- The umbrella chart's file dependency is packed at build time; the lock file stays committed.
