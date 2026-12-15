# 0005 Run the old and the new gateway side by side, with a shared ticket store and no bridge

## Status

Accepted

## Context

A migration from one gateway to another cannot be a switch at one instant: clients hold connections, WebSockets and
tickets, and a rollback has to be possible while the new gateway is judged under real traffic. A single Gateway object
cannot be served by two controllers, and a component that translates between the two gateways (a bridge) would add a
third place that can fail and a third behaviour to test.

The WebSocket ticket is minted by one request and redeemed by the next, which can reach the other gateway after a shift.

## Decision

Two Gateways run at the same time, each with its own GatewayClass and its own address. Every route attaches to both, and
each gateway decides with its own mechanism (the old plugins, the new service). The forwarder in front of them places new
connections by weight, `make sandbox/shift WEIGHTS=<primary>/<secondary>`; 100/0 is the rollback. Both gateways use one
ticket store and one ticket record secret, so a ticket minted on one gateway is redeemed on the other. There is no
bridge: the gateways do not know about each other, and the only shared state is the store the tickets live in and the
identity provider and API key validator both already call.

## Consequences

- The shift places new connections only. A connection that is open, a keep-alive client, a WebSocket or an SSE stream, stays
  on the gateway it was opened on, so a cutover is complete only once clients have reconnected; the coexistence tests
  require exactly that.
- The ticket store becomes shared state: it must be reachable from both gateways, and its record secret must be the same
  on both, or a cross-gateway redeem fails.
- Rollback is a weight change, not a deployment.
- Routes that only one gateway can express (annotations that exist only in Kong) get an overlay marked for that gateway.
- The sandbox models the shift with one forwarder container; a production edge pool switch is not covered (see the
  [evidence table](../reference/evidence.md)).
