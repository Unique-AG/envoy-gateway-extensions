# Service chart values

This page is generated from the chart's values and schema; regenerate it with `make generate/chart-values`.

Every value of the [service chart](../../charts/envoy-gateway-ext-authz/README.md), by section.

## General

Values that belong to no group.

| Key | Type | Default | Description |
| --- | --- | --- | --- |
| `replicaCount` | integer | `2` | Number of pods. The chart ignores it while autoscaling is on. |
| `imagePullSecrets` | array of objects | `[]` | Secrets to pull the image with, each with a name. |
| `nameOverride` | string | `""` | Replaces the chart name in the names of the objects. |
| `fullnameOverride` | string | `""` | Replaces the whole generated name of the objects. |
| `config` | object | `{}` | The service's configuration file, written as it is. The keys the service requires must be set. The [configuration reference](authorization-service-configuration.md) lists the keys. |
| `extraVolumes` | array of objects | `[]` | Volumes added to the pod, written as Kubernetes writes them, such as a ConfigMap with the CA of the ticket store. |
| `extraVolumeMounts` | array of objects | `[]` | Mounts of those volumes in the service's container. |
| `podAnnotations` | map of strings | `{}` | Annotations of the pods. |
| `podLabels` | map of strings | `{}` | Labels of the pods. |
| `priorityClassName` | string | `""` | Priority class of the pods. |
| `shutdownDelay` | string | `"5s"` | How long a stopping pod keeps answering while unready, so the proxies leave it first. A duration such as `5s` or `1m30s`. |
| `terminationGracePeriodSeconds` | integer | `30` | Seconds Kubernetes waits before it kills a stopping pod. The render fails unless it is longer than `shutdownDelay` plus 10 seconds. |
| `minReadySeconds` | integer | `5` | Seconds a new pod must stay ready before it counts as available. |
| `nodeSelector` | map of strings | `{}` | Node labels the pods need. |
| `tolerations` | array of objects | `[]` | Tolerations of the pods, written as Kubernetes writes them. |
| `affinity` | object | `{}` | Affinity of the pods, written as Kubernetes writes it. Empty keeps the default that prefers different nodes. A set affinity replaces that default. |
| `topologySpreadConstraints` | array of objects | long, see the [chart defaults](../../charts/envoy-gateway-ext-authz/values.yaml) | Topology spread constraints of the pods, written as Kubernetes writes them. A constraint without a label selector gets the chart's. |
| `resources` | object | long, see the [chart defaults](../../charts/envoy-gateway-ext-authz/values.yaml) | CPU and memory requests and limits of the container. |
| `podSecurityContext` | object | long, see the [chart defaults](../../charts/envoy-gateway-ext-authz/values.yaml) | Security context of the pod. |
| `securityContext` | object | long, see the [chart defaults](../../charts/envoy-gateway-ext-authz/values.yaml) | Security context of the container. |

## image

The container image.

| Key | Type | Default | Description |
| --- | --- | --- | --- |
| `image.repository` | string | `"ghcr.io/unique-ag/envoy-gateway-ext-authz"` | Repository of the image. |
| `image.tag` | string | `""` | Tag of the image. Empty uses the chart's appVersion. |
| `image.digest` | string | `""` | Digest of the image, which wins over the tag. |
| `image.pullPolicy` | string | `"IfNotPresent"` | When Kubernetes pulls the image. One of `Always`, `IfNotPresent` or `Never`. |

## serviceAccount

The service account of the pods.

| Key | Type | Default | Description |
| --- | --- | --- | --- |
| `serviceAccount.create` | boolean | `true` | Create the service account. |
| `serviceAccount.name` | string | `""` | Name of the service account. Empty uses the release name. |
| `serviceAccount.annotations` | map of strings | `{}` | Annotations of the service account. |

## service

The Service, and the ports of the container and the process.

| Key | Type | Default | Description |
| --- | --- | --- | --- |
| `service.type` | string | `"ClusterIP"` | Type of the Service. One of `ClusterIP`, `NodePort` or `LoadBalancer`. |
| `service.grpcPort` | integer | `9001` | Port of the gRPC ext_authz API and the gRPC health service. |
| `service.metricsPort` | integer | `9090` | Port of the Prometheus metrics. |
| `service.healthPort` | integer | `8081` | Port of the HTTP liveness and readiness probes. |

## secrets

Names of existing Secrets that hold the service's secrets. A secret is never a value.

| Key | Type | Default | Description |
| --- | --- | --- | --- |
| `secrets.redisPassword.name` | string | `""` | Name of the existing Secret that holds the ticket store's password. Empty passes none to the pod. |
| `secrets.redisPassword.key` | string | `"password"` | Key of that Secret that holds the value. |
| `secrets.ticketRecordSecret.name` | string | `""` | Name of the existing Secret that holds the HMAC key of the ticket records, at least 32 bytes and required while tickets are on. Empty passes none to the pod. |
| `secrets.ticketRecordSecret.key` | string | `"secret"` | Key of that Secret that holds the value. |

## podDisruptionBudget

The pod disruption budget. Set one of the two limits and leave the other null.

| Key | Type | Default | Description |
| --- | --- | --- | --- |
| `podDisruptionBudget.enabled` | boolean | `true` | Create the PodDisruptionBudget. |
| `podDisruptionBudget.maxUnavailable` | integer, string or null | `1` | Pods that may be unavailable during a voluntary disruption. |
| `podDisruptionBudget.minAvailable` | integer, string or null | `null` | Pods that must stay available during a voluntary disruption. |

## autoscaling

A HorizontalPodAutoscaler for the pods.

| Key | Type | Default | Description |
| --- | --- | --- | --- |
| `autoscaling.enabled` | boolean | `false` | Scale the pods with a HorizontalPodAutoscaler instead of `replicaCount`. |
| `autoscaling.minReplicas` | integer | `2` | Fewest pods while autoscaling. |
| `autoscaling.maxReplicas` | integer | `6` | Most pods while autoscaling. |
| `autoscaling.targetCPUUtilizationPercentage` | integer | `70` | Average CPU use, in percent of the request, that the autoscaler aims for. |

## serviceMonitor

A Prometheus Operator ServiceMonitor for the metrics port. It needs the Prometheus Operator CRDs.

| Key | Type | Default | Description |
| --- | --- | --- | --- |
| `serviceMonitor.enabled` | boolean | `false` | Create the ServiceMonitor. |
| `serviceMonitor.interval` | string | `"30s"` | Scrape interval. |
| `serviceMonitor.labels` | map of strings | `{}` | Labels of the ServiceMonitor, for the Prometheus that selects on them. |

## prometheusRule

Alert rules on the refusal counters. They need the Prometheus Operator CRDs.

| Key | Type | Default | Description |
| --- | --- | --- | --- |
| `prometheusRule.enabled` | boolean | `false` | Create the PrometheusRule. |
| `prometheusRule.labels` | map of strings | `{}` | Labels of the PrometheusRule and of every alert, for the Prometheus that selects on them. |
| `prometheusRule.rules.ExtAuthzJwtDisallowedIssuer.enabled` | boolean | `true` | Render the alert. |
| `prometheusRule.rules.ExtAuthzJwtDisallowedIssuer.severity` | string | `"warning"` | The severity label of the alert. |
| `prometheusRule.rules.ExtAuthzJwtDisallowedIssuer.threshold` | number | `15` | Refusals within interval above which the alert fires. |
| `prometheusRule.rules.ExtAuthzJwtDisallowedIssuer.interval` | string | `"15m"` | The window the refusals are counted in. |
| `prometheusRule.rules.ExtAuthzJwtDisallowedIssuer.for` | string | `"5m"` | How long the condition must hold before the alert fires. |
| `prometheusRule.rules.ExtAuthzJwtUnexpectedAlgorithm.enabled` | boolean | `true` | Render the alert. |
| `prometheusRule.rules.ExtAuthzJwtUnexpectedAlgorithm.severity` | string | `"critical"` | The severity label of the alert. |
| `prometheusRule.rules.ExtAuthzJwtUnexpectedAlgorithm.threshold` | number | `3` | Refusals within interval above which the alert fires. |
| `prometheusRule.rules.ExtAuthzJwtUnexpectedAlgorithm.interval` | string | `"15m"` | The window the refusals are counted in. |
| `prometheusRule.rules.ExtAuthzJwtUnexpectedAlgorithm.for` | string | `"0m"` | How long the condition must hold before the alert fires. |
| `prometheusRule.rules.ExtAuthzJwtMalformedToken.enabled` | boolean | `true` | Render the alert. |
| `prometheusRule.rules.ExtAuthzJwtMalformedToken.severity` | string | `"warning"` | The severity label of the alert. |
| `prometheusRule.rules.ExtAuthzJwtMalformedToken.threshold` | number | `50` | Refusals within interval above which the alert fires. |
| `prometheusRule.rules.ExtAuthzJwtMalformedToken.interval` | string | `"15m"` | The window the refusals are counted in. |
| `prometheusRule.rules.ExtAuthzJwtMalformedToken.for` | string | `"10m"` | How long the condition must hold before the alert fires. |
| `prometheusRule.rules.ExtAuthzJwtMultipleCredentials.enabled` | boolean | `true` | Render the alert. |
| `prometheusRule.rules.ExtAuthzJwtMultipleCredentials.severity` | string | `"warning"` | The severity label of the alert. |
| `prometheusRule.rules.ExtAuthzJwtMultipleCredentials.threshold` | number | `10` | Refusals within interval above which the alert fires. |
| `prometheusRule.rules.ExtAuthzJwtMultipleCredentials.interval` | string | `"15m"` | The window the refusals are counted in. |
| `prometheusRule.rules.ExtAuthzJwtMultipleCredentials.for` | string | `"5m"` | How long the condition must hold before the alert fires. |
| `prometheusRule.rules.ExtAuthzJwtInvalidClaims.enabled` | boolean | `false` | Render the alert. |
| `prometheusRule.rules.ExtAuthzJwtInvalidClaims.severity` | string | `"warning"` | The severity label of the alert. |
| `prometheusRule.rules.ExtAuthzJwtInvalidClaims.threshold` | number | `2` | Refusals within interval above which the alert fires. |
| `prometheusRule.rules.ExtAuthzJwtInvalidClaims.interval` | string | `"5m"` | The window the refusals are counted in. |
| `prometheusRule.rules.ExtAuthzJwtInvalidClaims.for` | string | `"0m"` | How long the condition must hold before the alert fires. |
| `prometheusRule.rules.ExtAuthzApiKeyRejected.enabled` | boolean | `true` | Render the alert. |
| `prometheusRule.rules.ExtAuthzApiKeyRejected.severity` | string | `"warning"` | The severity label of the alert. |
| `prometheusRule.rules.ExtAuthzApiKeyRejected.threshold` | number | `250` | Refusals within interval above which the alert fires. |
| `prometheusRule.rules.ExtAuthzApiKeyRejected.interval` | string | `"15m"` | The window the refusals are counted in. |
| `prometheusRule.rules.ExtAuthzApiKeyRejected.for` | string | `"10m"` | How long the condition must hold before the alert fires. |
| `prometheusRule.rules.ExtAuthzApiKeyMultipleCredentials.enabled` | boolean | `true` | Render the alert. |
| `prometheusRule.rules.ExtAuthzApiKeyMultipleCredentials.severity` | string | `"warning"` | The severity label of the alert. |
| `prometheusRule.rules.ExtAuthzApiKeyMultipleCredentials.threshold` | number | `10` | Refusals within interval above which the alert fires. |
| `prometheusRule.rules.ExtAuthzApiKeyMultipleCredentials.interval` | string | `"15m"` | The window the refusals are counted in. |
| `prometheusRule.rules.ExtAuthzApiKeyMultipleCredentials.for` | string | `"5m"` | How long the condition must hold before the alert fires. |
| `prometheusRule.rules.ExtAuthzApiKeyMissingHeaders.enabled` | boolean | `true` | Render the alert. |
| `prometheusRule.rules.ExtAuthzApiKeyMissingHeaders.severity` | string | `"warning"` | The severity label of the alert. |
| `prometheusRule.rules.ExtAuthzApiKeyMissingHeaders.threshold` | number | `50` | Refusals within interval above which the alert fires. |
| `prometheusRule.rules.ExtAuthzApiKeyMissingHeaders.interval` | string | `"15m"` | The window the refusals are counted in. |
| `prometheusRule.rules.ExtAuthzApiKeyMissingHeaders.for` | string | `"5m"` | How long the condition must hold before the alert fires. |

## networkPolicy

A network policy that admits only the proxy pods on the gRPC port and limits the egress.

| Key | Type | Default | Description |
| --- | --- | --- | --- |
| `networkPolicy.enabled` | boolean | `true` | Create the policy. |
| `networkPolicy.flavor` | string | `"kubernetes"` | Kind of policy: a Kubernetes NetworkPolicy or a CiliumNetworkPolicy. One of `kubernetes` or `cilium`. |
| `networkPolicy.proxy.namespace` | string | `"envoy-gateway-system"` | Namespace of the proxy pods that call the service. Empty is the release namespace. |
| `networkPolicy.proxy.podLabels` | map of strings | long, see the [chart defaults](../../charts/envoy-gateway-ext-authz/values.yaml) | Labels that find the proxy pods. |
| `networkPolicy.metrics.from` | array of objects | `[]` | Pod peers that may scrape the metrics port, for the `kubernetes` flavour. |
| `networkPolicy.metrics.fromEndpoints` | array of objects | `[]` | Endpoint selectors that may scrape the metrics port, for the `cilium` flavour. |
| `networkPolicy.dns.enabled` | boolean | `true` | Allow egress to the cluster DNS. |
| `networkPolicy.dns.namespace` | string | `"kube-system"` | Namespace of the cluster DNS. |
| `networkPolicy.dns.podLabels` | map of strings | `{"k8s-app":"kube-dns"}` | Labels that find the cluster DNS pods. |
| `networkPolicy.egress.idp.ports` | array of objects | `[{"port":443,"protocol":"TCP"}]` | Ports of the identity provider, each with a port and a protocol. |
| `networkPolicy.egress.idp.to` | array | `[]` | Destinations of the identity provider for the `kubernetes` flavour. With neither this nor `cilium` set, the rule opens its ports to any destination. |
| `networkPolicy.egress.idp.cilium` | object | `{}` | Destination of the identity provider for the `cilium` flavour, merged into the rule as it is. |
| `networkPolicy.egress.apiKeyValidator.ports` | array of objects | `[{"port":8443,"protocol":"TCP"}]` | Ports of the API key validator, each with a port and a protocol. |
| `networkPolicy.egress.apiKeyValidator.to` | array | `[]` | Destinations of the API key validator for the `kubernetes` flavour. With neither this nor `cilium` set, the rule opens its ports to any destination. |
| `networkPolicy.egress.apiKeyValidator.cilium` | object | `{}` | Destination of the API key validator for the `cilium` flavour, merged into the rule as it is. |
| `networkPolicy.egress.redis.ports` | array of objects | `[{"port":6379,"protocol":"TCP"}]` | Ports of the ticket store, each with a port and a protocol. With a Redis Cluster, it must reach every node. |
| `networkPolicy.egress.redis.to` | array | `[]` | Destinations of the ticket store for the `kubernetes` flavour. With neither this nor `cilium` set, the rule opens its ports to any destination. |
| `networkPolicy.egress.redis.cilium` | object | `{}` | Destination of the ticket store for the `cilium` flavour, merged into the rule as it is. |
