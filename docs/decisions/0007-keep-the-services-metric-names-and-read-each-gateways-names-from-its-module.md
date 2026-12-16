# 0007 Keep the service's own metric names; the suite reads each gateway's names from its module

## Status

Accepted

## Context

The metrics test (T-25) has to prove that a gateway counts requests per route and counts its refusals. Gateways
name their series differently, and with Envoy Gateway the refusals are counted by the service, not by the proxy.
Renaming the service's metrics to imitate another gateway's would make a dashboard look the same but would hide that a
series means something else on another gateway.

## Decision

The service keeps its own metric names. The metrics test reads, from the gateway module's settings, where the route
series are served, which pattern identifies the series of a refusal and, when the refusals are counted elsewhere than at
the proxy, which pods and port to read them from. A gateway module states its names; the test does not know any.

A Grafana dashboard for the service and the proxy ships in the umbrella chart and is optional: it is off by default and
selected by the label the installation's dashboard sidecar watches.

## Consequences

- A new gateway module declares its metric names in its `e2e.env`; the test itself does not change.
- Dashboards and alerts written for another gateway's series do not carry over; the shipped dashboard shows the service's decisions,
  denials, latency and dependency errors.
- The proxy's own series (per-route status codes and latency) stay those of the proxy.
