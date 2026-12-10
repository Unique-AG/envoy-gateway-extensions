# CNI module: Cilium

Installs Cilium (`CILIUM_CHART_VERSION`) as the CNI and kube-proxy replacement. The kind nodes are created without a
default CNI and without kube-proxy (`kind-networking.yaml`), so they stay NotReady until this module is installed.

| File | Purpose |
| --- | --- |
| `Tiltfile` | `setup(cfg)`: Helm release `cilium`; in `cilium-l2` mode also the release `cilium-l2` |
| `values.yaml` | kube-proxy replacement, native routing, L2 announcements, one operator replica, Gateway API off |
| `kind-networking.yaml` | `networking:` block the kind config chart copies |
| `l2/` | chart with the LB IP pool `sandbox-pool` (`LB_IP`/32) and the L2 policy `sandbox-l2` |
| `e2e.env` | `E2E_CAPABILITIES=cilium-network-policy` |

Both ingress modes are supported. `l2announcements.enabled` is on in both, so switching `INGRESS_MODE` needs no Cilium change.

## Measured routing facts

- Native routing is mandatory on macOS Docker Desktop (`routingMode: native`, `autoDirectNodeRoutes: true`,
  `ipv4NativeRoutingCIDR: 10.0.0.0/8`). With the vxlan default, requests that enter through the kind host port mapping and
  need a pod on another node hang; with native routing 40 of 40 requests passed. Linux has not been measured yet.
- Docker Desktop's VM network is not routable from the host: even assigned container IPs time out. An announced LB IP
  therefore needs the Envoy forwarder (see [the forwarder](../../platform/README.md#forwarder)).
- The L2 policy excludes the control-plane node and announces on `eth0`, the interface the kind nodes share on the
  sandbox Docker network.
- `helm --wait` returns when the agents and the operator are Ready. Nodes turn Ready right after, which is why every later
  stage depends on this module's ready resource.
