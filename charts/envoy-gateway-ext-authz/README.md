# envoy-gateway-ext-authz

The external authorization service of Envoy Gateway as a Helm chart. The service decides every request a proxy asks
about: JWT, API-key and WebSocket-ticket requests, over the gRPC `ext_authz` API. What it decides, and every key of its
configuration file, is in the service's own README (`services/envoy-gateway-ext-authz/README.md`); this chart only runs
it.

It is normally installed as the dependency of the umbrella chart [envoy-gateway-extensions](../envoy-gateway-extensions/README.md),
which also writes the policies that point the proxies at it. It works alone as well, from
`oci://ghcr.io/unique-ag/helm-charts/envoy-gateway-ext-authz` with the same version as the umbrella chart.

> [!WARNING]
> Not released yet: nothing is published under that name. Install from a checkout of the repository until the first
> release, with `helm install envoy-gateway-ext-authz charts/envoy-gateway-ext-authz --values my-values.yaml` (the
> pinned helm comes from `eval "$(make -s tools/env)"`).

## Contract with the service

The chart exposes what the service fixes:

- one gRPC port for every auth mode
- a metrics port
- a health port
- one configuration file
- secrets in environment variables

`values.yaml` shows the ports; the keys of the configuration
file are those of the service's
[configuration reference](../../services/envoy-gateway-ext-authz/README.md#configuration), and nothing is renamed on
the way.

- `config` is written as the configuration file, as it is. A key left out keeps the service's default, so every
  dependency is reached over TLS unless its section sets `allowPlaintext`. A connection without TLS sends credentials
  and records unencrypted; set an opt-out only on a trusted, access-controlled network (for example a cluster whose pod
  traffic is otherwise protected or isolated by network policy) or the local sandbox, and use TLS or an encrypted tunnel
  everywhere else. The service logs a warning at start for each connection without TLS.
- `config.jwt.audience` is optional so that a deployment that never checked the audience keeps working, but without it
  any token the issuer signs passes, also one issued for another client of the same identity provider. Set it to the
  audience of the applications behind the gateway; the service logs a warning at start while it is not set.
- `config.jwt.algorithms` keeps its default, RS256, until the identity provider signs with another algorithm; the
  service's [algorithms](../../services/envoy-gateway-ext-authz/README.md#algorithms) section says which keys fit
  which algorithm and how to rotate to another one. An algorithm the service does not verify fails the install.
- `config.jwt.claims` keeps Zitadel's claims unless the identity provider's tokens carry the identity under other
  names; the service's [identity claims](../../services/envoy-gateway-ext-authz/README.md#identity-claims) section says
  how the roles claim and its `{projectId}` placeholder are read. The identity headers stay the same.
- `config.apiKey.stripQueryKey` is on unless set to `false`: the service removes the `apiKey` query parameter from an
  allowed API-key request, so the backend does not see the key in its URL or logs; a backend that reads the key from
  the query needs `false`. The chart writes the key only when it is set, so the service's default
  applies; the service's [API key](../../services/envoy-gateway-ext-authz/README.md#api-key-mode) section says what
  the removal touches.
- `config.routes.allowedModes` grants namespaces the modes besides `jwt` that their HTTPRoutes may choose with the
  annotation `gateway.envoyproxy.io/unique-auth`, for example `{apps: [api-key, public]}`. Empty, every route is
  checked as JWT and a route that asks for another mode is refused; the service's
  [route modes](../../services/envoy-gateway-ext-authz/README.md#route-modes) say what each mode does. An unknown mode
  or a namespace name Kubernetes would refuse fails the install.
- A Redis Cluster takes `config.ticket.redisClusterNodes` with `config.ticket.redisAddr` empty and database 0; the
  [store topologies](../../services/envoy-gateway-ext-authz/README.md#store-topologies) say what the service expects of
  it. The Redis egress of `networkPolicy` must then reach every node of the cluster on its client port, because the
  service talks to the primary of each key's slot.
- A secret is never a value: `secrets.*` names an existing Secret and the key in it, and a reference without a name is
  not passed to the pod. The ticket record secret must be the same for every gateway that shares the ticket store, and
  at least 32 bytes long.
- The pods change when the configuration changes (a checksum annotation), because the service reads its file once.
- Every section of `config` is closed, so an unknown or kebab-case key fails the install as it would fail the service,
  and the keys the service requires have no default. Objects written into the pod as they are (`affinity`,
  `resources`, the security contexts, the Cilium rules) only have their keys' style checked. Tickets without
  `secrets.ticketRecordSecret` fail the render. `ci/values-lint.yaml` holds the least the chart renders with.

### How the values schema is made

`make generate/config` (`services/envoy-gateway-ext-authz/cmd/config-schema`) writes `values.schema.json` from the
chart's own values in `values.schema.base.json` and gives `config` the schema the service checks its file against at
start, from its configuration's declarations. Edit those, never the output: `make charts/check` fails on a stale one.

## Values that matter

| Value | Purpose |
| --- | --- |
| `config` | the service's configuration; the keys the service requires have no default, so an install must set them (`ci/values-lint.yaml` shows them) |
| `secrets` | references to existing Secrets for the Redis password, the API key validator token and the ticket record secret |
| `extraVolumes`, `extraVolumeMounts` | files the configuration points to, such as the CA of the ticket store's TLS certificate |
| `replicaCount`, `autoscaling` | two replicas by default; with autoscaling on, the replicas follow CPU |
| `topologySpreadConstraints`, `affinity` | spread over nodes and prefer different nodes; see [Placement](#placement) |
| `podDisruptionBudget` | on by default, at most one pod unavailable |
| `shutdownDelay`, `terminationGracePeriodSeconds`, `minReadySeconds` | how long a stopping pod keeps answering while unready (the service's `--shutdown-delay`), so the proxies leave it first; the render fails unless the grace period is longer than the delay plus the time the service gives the calls in flight; a new pod counts as available only after `minReadySeconds`, so a rollout does not stop the next old pod before the proxies know the new one |
| `networkPolicy` | which flavour (`kubernetes` or `cilium`), which pods may call the service, and the egress to the identity provider, the API key validator and Redis |
| `serviceMonitor` | off by default, because it needs the Prometheus Operator CRDs |
| `image` | repository and tag (the appVersion by default) or a digest, which wins over the tag; a published chart sets the digest of the image of its release ([Versioning](../../docs/reference/versioning.md)) |

## Placement

`topologySpreadConstraints` is a list of Kubernetes constraints, written as they are; a constraint without
`labelSelector` gets the chart's selector labels. The default is one soft spread over nodes (`ScheduleAnyway` keeps a
one-node cluster schedulable), and an empty list turns the spread off. Without `affinity` the pods prefer different
nodes; a set `affinity` replaces that default, so an overlay that adds terms repeats the anti-affinity term.

An overlay can place the service next to the proxies with a soft pod affinity across namespaces, keeping the default
anti-affinity:

```yaml
affinity:
  podAntiAffinity:
    preferredDuringSchedulingIgnoredDuringExecution:
      - weight: 100
        podAffinityTerm:
          topologyKey: kubernetes.io/hostname
          labelSelector:
            matchLabels: {app.kubernetes.io/name: envoy-gateway-ext-authz, app.kubernetes.io/instance: <release>}
  podAffinity:
    preferredDuringSchedulingIgnoredDuringExecution:
      - weight: 50
        podAffinityTerm:
          topologyKey: kubernetes.io/hostname
          namespaceSelector:
            matchLabels: {kubernetes.io/metadata.name: <namespace of the proxies>}
          labelSelector:
            matchLabels: {app.kubernetes.io/component: proxy, app.kubernetes.io/managed-by: envoy-gateway}
```

The current finding with Envoy Gateway v1.10 is that this buys no shorter path: the proxies route to the endpoint
addresses of the Service (the EnvoyProxy's `routingType: Endpoint`), so Envoy picks any pod of the service itself, and
Service features such as `internalTrafficPolicy` do not apply. The only locality Envoy Gateway offers there is zone-aware
routing, `loadBalancer.zoneAware.preferLocal` in `extAuth.backendSettings` of the umbrella chart. A required pod affinity
would also leave a pod pending on every node without a proxy.

## Network policy

With the policy on, the service admits the proxy pods on the gRPC port and nothing else on it; the metrics port is
open only to what `networkPolicy.metrics` lists. Egress is limited to cluster DNS and one rule per dependency. A
dependency rule without a destination opens its port to every destination, so name the pods, CIDRs or names the
dependency runs on (`to` for the `kubernetes` flavour, `cilium` for the `cilium` flavour). The proxy pods are found by
`networkPolicy.proxy`, whose defaults are the labels Envoy Gateway puts on the pods it creates and the namespace its
controller runs them in by default (`envoy-gateway-system`, the namespace of the controller's install guide). A controller
installed elsewhere, or one whose deploy type is `GatewayNamespace` (the proxies then run in the Gateway's namespace),
needs `networkPolicy.proxy.namespace` set to that namespace; otherwise every Check is dropped and the protected routes
answer `extAuth.statusOnError`.

## Security context

The pod:

- runs as a non-root user
- has a read-only root file system
- has no capabilities
- allows no privilege escalation
- uses the runtime's default seccomp profile
- mounts no service account token

The service needs no writable path.
