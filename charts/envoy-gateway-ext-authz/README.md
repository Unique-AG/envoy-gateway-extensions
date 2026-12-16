# envoy-gateway-ext-authz

The service chart runs the authorization service, which decides every request a proxy asks about. What the service
decides is in the [authorization service](../../docs/reference/authorization-service.md) reference, and every key of its
configuration in the [configuration reference](../../docs/reference/authorization-service-configuration.md). This chart
only runs it.

You normally install it through the [gateway chart](../envoy-gateway-extensions/README.md), which also writes the
policies that point the proxies at it. It also works alone, from `oci://ghcr.io/unique-ag/helm-charts/envoy-gateway-ext-authz`,
with the same version as the gateway chart.

> [!WARNING]
> Not released yet: nothing is published under that name. Until the first release, install from a checkout of the
> repository with `helm install envoy-gateway-ext-authz charts/envoy-gateway-ext-authz --values my-values.yaml`. The
> pinned helm comes from `eval "$(make -s tools/env)"`.

## Contract with the service

The chart exposes what the service fixes:

- one gRPC port for every auth mode
- a metrics port
- a health port
- one configuration file
- secrets in environment variables

`config` is written as the service's configuration file, as it is. Its keys are those of the service's
[configuration reference](../../docs/reference/authorization-service-configuration.md). A key left out keeps the
service's default.

What to set, and why:

- **TLS.** Every dependency is reached over TLS unless its section sets `allowPlaintext`. Without TLS, credentials
  travel unencrypted. Opt out only on a trusted, isolated network or in the local sandbox. The service logs a warning
  for each connection without TLS.
- **Audience.** Set `config.jwt.audience` to the audience of the applications behind the gateway. Without it, any token
  the issuer signs passes, even one for another client. It is off by default.
- **Algorithms.** `config.jwt.algorithms` defaults to RS256. Change it only when the identity provider signs with
  another algorithm ([algorithms](../../docs/reference/authorization-service-behaviour.md#algorithms)).
- **Claims.** `config.jwt.claims` defaults to Zitadel's claim names. Change it when the tokens carry the identity under
  other names ([identity claims](../../docs/reference/authorization-service-behaviour.md#identity-claims)).
- **API key in the query.** The service removes the `apiKey` query parameter by default. A backend that reads the key
  from the query needs `config.apiKey.stripQueryKey: false`.
- **Redis Cluster.** Set `config.ticket.redisClusterNodes`, leave `config.ticket.redisAddr` empty and use database 0
  ([store topologies](../../docs/reference/authorization-service-behaviour.md#store-topologies)). The Redis egress of
  `networkPolicy` must then reach every node of the cluster.
- **Secrets.** A secret is never a value: `secrets.*` names an existing Secret and its key. The ticket record secret
  is at least 32 bytes, and the same for every gateway that shares the ticket store.

<details><summary>Details</summary>

- The pods restart when the configuration changes, because the service reads its file once.
- Every section of `config` is closed. An unknown key fails the install, as it would fail the service.
- The keys the service requires have no default. `ci/values-lint.yaml` shows the least the chart renders with.
- Tickets without `secrets.ticketRecordSecret` fail the render.
- An algorithm the service does not verify fails the install.
- `make generate/config` writes the values schema from `values.schema.base.json` and the service's configuration.
  Edit those, never the output: `make charts/check` fails on a stale schema.

</details>

## Values that matter

The [service chart values](../../docs/reference/service-chart-values.md) list every value with its type and default. These
are the ones to look at first:

| Value | Purpose |
| --- | --- |
| `config` | the service's configuration; an install must set the keys the service requires |
| `secrets` | references to existing Secrets for the Redis password and the ticket record secret |
| `extraVolumes`, `extraVolumeMounts` | files the configuration points to, such as the CA of the ticket store's TLS certificate |
| `replicaCount`, `autoscaling` | two replicas by default; with autoscaling on, the replicas follow CPU |
| `topologySpreadConstraints`, `affinity` | spread over nodes and prefer different nodes; see [Placement](#placement) |
| `podDisruptionBudget` | on by default, at most one pod unavailable |
| `shutdownDelay`, `terminationGracePeriodSeconds`, `minReadySeconds` | a stopping pod keeps answering for a while, so the proxies leave it first; a new pod counts as available only after `minReadySeconds`, so a rollout does not stop the next old pod too early |
| `networkPolicy` | which flavour (`kubernetes` or `cilium`), which pods may call the service, and the egress to the identity provider, the API key validator and Redis |
| `serviceMonitor` | off by default, because it needs the Prometheus Operator CRDs |
| `prometheusRule` | alert rules on the refusals of one reason, such as tokens of an untrusted issuer; off by default for the same reason, each rule with its own threshold, window and wait (`make charts/alerts` tests them) |
| `image` | repository and tag, or a digest, which wins over the tag; a published chart sets the digest of its release's image |

## Placement

By default the pods spread softly over nodes, and prefer different nodes. A one-node cluster still schedules them.

- `topologySpreadConstraints` takes Kubernetes constraints as they are. An empty list turns the spread off.
- A set `affinity` replaces the default anti-affinity, so repeat that term when you add others.

An overlay can place the service next to the proxies, keeping the default anti-affinity:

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

With Envoy Gateway v1.10 this buys no shorter path. The proxies pick any pod of the service themselves. The only
locality Envoy Gateway offers is zone-aware routing: `loadBalancer.zoneAware.preferLocal` in `extAuth.backendSettings`
of the gateway chart. A required pod affinity would leave a pod pending on every node without a proxy.

## Network policy

With the policy on:

- Only the proxy pods reach the gRPC port.
- Only what `networkPolicy.metrics` lists reaches the metrics port.
- Egress is limited to cluster DNS and one rule per dependency.

A dependency rule without a destination opens its port to every destination. Name the pods, CIDRs or names the
dependency runs on: `to` for the `kubernetes` flavour, `cilium` for the `cilium` flavour.

`networkPolicy.proxy` finds the proxy pods by Envoy Gateway's labels, in `envoy-gateway-system` by default. If the
proxies run in another namespace, set `networkPolicy.proxy.namespace` to it. Otherwise every check is dropped, and
protected routes answer 503.

## Security context

The pod:

- runs as a non-root user
- has a read-only root file system
- has no capabilities
- allows no privilege escalation
- uses the runtime's default seccomp profile
- mounts no service account token

The service needs no writable path.
