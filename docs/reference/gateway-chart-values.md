# Gateway chart values

This page is generated from the chart's values and schema; regenerate it with `make generate/chart-values`.

Every value of the [gateway chart](../../charts/envoy-gateway-extensions/README.md), by section. A duration is a Gateway API duration such as `90s` or `1h30m`.

## General

Values that belong to no group.

| Key | Type | Default | Description |
| --- | --- | --- | --- |
| `nameOverride` | string | `""` | Replaces the chart name in the names of the objects. |
| `fullnameOverride` | string | `""` | Replaces the whole generated name of the objects. |
| `extAuthz` | object | `{"nameOverride":"envoy-gateway-ext-authz"}` | The values of the service chart, under its alias; Helm checks them against that chart's own schema. Its keys are listed in [service chart values](service-chart-values.md). |

## gatewayClass

The cluster-scoped GatewayClass that selects the Envoy Gateway controller.

| Key | Type | Default | Description |
| --- | --- | --- | --- |
| `gatewayClass.create` | boolean | `true` | Create the GatewayClass. Turn it off when the cluster's administrators own it. |
| `gatewayClass.name` | string | `"envoy-gateway"` | Name of the GatewayClass the Gateway uses. |
| `gatewayClass.controllerName` | string | `"gateway.envoyproxy.io/gatewayclass-controller"` | The controller that serves the class. |

## envoyProxy

The proxy fleet the controller runs for every Gateway of the class.

| Key | Type | Default | Description |
| --- | --- | --- | --- |
| `envoyProxy.create` | boolean or null | `null` | Whether to create the EnvoyProxy resource. Null follows `gatewayClass.create`. |
| `envoyProxy.name` | string | `""` | Name of the EnvoyProxy resource. Empty uses the release name. |
| `envoyProxy.replicas` | integer | `2` | Number of proxy pods. The controller ignores it while autoscaling is on. |
| `envoyProxy.autoscaling.enabled` | boolean | `false` | Scale the proxies with a HorizontalPodAutoscaler. |
| `envoyProxy.autoscaling.minReplicas` | integer | `2` | Fewest proxy pods while autoscaling. |
| `envoyProxy.autoscaling.maxReplicas` | integer | `6` | Most proxy pods while autoscaling. |
| `envoyProxy.autoscaling.targetCPUUtilizationPercentage` | integer | `70` | Average CPU use, in percent of the request, that the autoscaler aims for. |
| `envoyProxy.podDisruptionBudget.enabled` | boolean | `true` | Create a PodDisruptionBudget for the proxies. |
| `envoyProxy.podDisruptionBudget.minAvailable` | integer or string | `1` | Proxy pods that must stay available during a voluntary disruption. |
| `envoyProxy.routingType` | string | `"Endpoint"` | How the proxy reaches the pods behind a Service: directly, or through the Service address. One of `Endpoint` or `Service`. |
| `envoyProxy.service.name` | string | `"envoy-gateway-proxy"` | Fixed name of the proxy Service, so a load balancer, a DNS rule or a forwarder can refer to it. |
| `envoyProxy.service.type` | string | `"LoadBalancer"` | Type of the proxy Service. One of `LoadBalancer`, `NodePort` or `ClusterIP`. |
| `envoyProxy.service.externalTrafficPolicy` | string | `"Local"` | Whether the Service keeps the client address and skips the extra hop (`Local`) or not (`Cluster`). One of `Local` or `Cluster`. |
| `envoyProxy.service.annotations` | map of strings | `{}` | Annotations of the proxy Service. |
| `envoyProxy.service.labels` | map of strings | `{}` | Labels of the proxy Service. |
| `envoyProxy.deploymentName` | string | `""` | Name of the proxy Deployment, for a runbook or a test that refers to it. Empty lets the controller generate one. |
| `envoyProxy.strategy` | object | `{}` | Update strategy of the proxy Deployment, written as Kubernetes writes it. Empty keeps the controller's default. |
| `envoyProxy.podLabels` | map of strings | `{}` | Labels added to the proxy pods besides those the controller sets, which a backend's network policy can admit the proxies by. |
| `envoyProxy.podAnnotations` | map of strings | `{}` | Annotations added to the proxy pods. |
| `envoyProxy.nodeSelector` | map of strings | `{}` | Node labels the proxy pods need. |
| `envoyProxy.tolerations` | array of objects | `[]` | Tolerations of the proxy pods, written as Kubernetes writes them. |
| `envoyProxy.affinity` | object | long, see the [chart defaults](../../charts/envoy-gateway-extensions/values.yaml) | Affinity of the proxy pods, written as Kubernetes writes it. By default the pods prefer different nodes. |
| `envoyProxy.topologySpreadConstraints` | array of objects | `[]` | Topology spread constraints of the proxy pods, written as Kubernetes writes them. |
| `envoyProxy.priorityClassName` | string | `""` | Priority class of the proxy pods. |
| `envoyProxy.resources` | object | long, see the [chart defaults](../../charts/envoy-gateway-extensions/values.yaml) | CPU and memory requests and limits of the proxy container. |
| `envoyProxy.shutdown.drainTimeout` | string | `"60s"` | How long a stopping proxy finishes the requests in flight. |
| `envoyProxy.shutdown.minDrainDuration` | string | `"10s"` | How long a stopping proxy stays out of the load balancer's health check. Keep it shorter than `drainTimeout`. |
| `envoyProxy.logLevel` | string | `"warn"` | Log level of the proxies. One of `trace`, `debug`, `info`, `warn` or `error`. |
| `envoyProxy.accessLog.json` | object or null | long, see the [chart defaults](../../charts/envoy-gateway-extensions/values.yaml) | Fields of the JSON access log line and their Envoy command operators. A field set to null is dropped; null keeps Envoy Gateway's default log. |

## gateway

The Gateway the policies attach to.

| Key | Type | Default | Description |
| --- | --- | --- | --- |
| `gateway.create` | boolean | `false` | Create the Gateway. Leave it off to attach the policies to a Gateway someone else owns. |
| `gateway.name` | string | `"gateway"` | Name of the Gateway. |
| `gateway.namespace` | string | `""` | Namespace of the Gateway and its policies. Empty is the release namespace. |
| `gateway.annotations` | map of strings | `{}` | Annotations of the Gateway. |
| `gateway.listeners` | array of objects | `[]` | Gateway API listeners of the Gateway, each with a name, a port and a protocol. At least one is needed when the chart creates the Gateway. |

## extAuth

The SecurityPolicy that sends every request, with its route's metadata, to the authorization service.

| Key | Type | Default | Description |
| --- | --- | --- | --- |
| `extAuth.timeout` | string | `"3s"` | Time the service has to decide. The render fails unless it is longer than the service's longest dependency timeout. |
| `extAuth.failOpen` | boolean | `false` | Never fail open: a request the service cannot decide is denied. |
| `extAuth.statusOnError` | integer | `503` | Status the client gets when the service cannot be reached or does not answer. |
| `extAuth.backendSettings` | object | long, see the [chart defaults](../../charts/envoy-gateway-extensions/values.yaml) | Envoy Gateway's backendSettings of the extAuth gRPC connection, written as they are; the CRD checks the fields. |
| `extAuth.cors.allowOrigins` | array of strings | `[]` | Origins the proxy answers a preflight request for. Without any, no CORS filter is added. |
| `extAuth.cors.allowMethods` | array of strings | long, see the [chart defaults](../../charts/envoy-gateway-extensions/values.yaml) | Methods a cross-origin request may use. |
| `extAuth.cors.allowHeaders` | array of strings | `["*","Authorization"]` | Request headers a cross-origin request may carry. |
| `extAuth.cors.exposeHeaders` | array of strings | `[]` | Response headers a browser may read. |
| `extAuth.cors.allowCredentials` | boolean | `false` | Whether a browser may send credentials in a cross-origin request. |
| `extAuth.cors.maxAge` | string | `"1h"` | How long a browser may cache the answer to a preflight request. |

## clientTraffic

The ClientTrafficPolicy: rules for the connection of the client.

| Key | Type | Default | Description |
| --- | --- | --- | --- |
| `clientTraffic.enabled` | boolean | `true` | Create the policy. Turn it off when the platform already has one on the Gateway. |
| `clientTraffic.removeRequestHeaders` | array of strings | long, see the [chart defaults](../../charts/envoy-gateway-extensions/values.yaml) | Headers removed from every request before routing, so a client cannot spoof them. |
| `clientTraffic.trustedHops` | integer | `0` | How many proxies in front of this one add to `X-Forwarded-For`. With 0 the client is the peer of the connection. |
| `clientTraffic.maxRequestHeaderLimit` | string or integer | `"128Ki"` | Largest size of the request headers together. |
| `clientTraffic.withUnderscoresAction` | string | `"DropHeader"` | What to do with a request header whose name contains an underscore. One of `Allow`, `DropHeader` or `RejectRequest`. |
| `clientTraffic.strictTransportSecurity` | string | `"max-age=31536000; includeSubDomains"` | The `Strict-Transport-Security` value set on every answer; empty sets none. |

## backendTraffic

The BackendTrafficPolicy: timeouts towards the backends.

| Key | Type | Default | Description |
| --- | --- | --- | --- |
| `backendTraffic.enabled` | boolean | `true` | Create the Gateway's policy. The per-route entries stay either way. |
| `backendTraffic.requestTimeout` | string | `"0s"` | Time a backend has for the whole answer; 0s is none. |
| `backendTraffic.streamIdleTimeout` | string | `"60s"` | Time a request may go without a byte in either direction. |
| `backendTraffic.connectTimeout` | string | `"10s"` | Time to open a connection to a backend. |
| `backendTraffic.upstreamIdleTimeout` | string | `"60s"` | How long an idle connection to a backend stays open. Keep it shorter than the backend's keep-alive. |
| `backendTraffic.routes` | array of objects | `[]` | Routes that need other timeouts, each with a name, an optional namespace, the names of its routes, an optional `sectionName` of one rule in them and an optional `requestTimeout` and `streamIdleTimeout`. |
| `backendTraffic.frontendRoutes` | array of objects | `[]` | Routes of browser front ends, each like an entry of `routes`: a WebSocket upgrade to them is refused unless `blockFrontendUpgrade` is false. |
| `backendTraffic.blockFrontendUpgrade` | boolean | `true` | Refuse a WebSocket upgrade to the routes of `frontendRoutes` with 403. |

## podMonitor

A PodMonitor of the proxies' statistics. Needs the Prometheus Operator CRDs.

| Key | Type | Default | Description |
| --- | --- | --- | --- |
| `podMonitor.enabled` | boolean | `false` | Create the PodMonitor. |
| `podMonitor.namespace` | string | `""` | Namespace of the proxy pods and of the PodMonitor. Empty is the Gateway's namespace. |
| `podMonitor.labels` | map of strings | `{}` | Labels of the PodMonitor, such as the one the Prometheus installation selects on. |
| `podMonitor.interval` | string | `""` | Scrape interval, such as 30s. Empty uses the Prometheus installation's. |

## grafana

What the chart adds to a Grafana installation.

| Key | Type | Default | Description |
| --- | --- | --- | --- |
| `grafana.dashboard.enabled` | boolean | `false` | Deliver a dashboard for the service and the proxy as a ConfigMap. |
| `grafana.dashboard.namespace` | string | `""` | Namespace of the ConfigMap. Empty is the release namespace. |
| `grafana.dashboard.labels` | map of strings | `{"grafana_dashboard":"1"}` | Labels of the ConfigMap, which the sidecar of the Grafana installation selects on. |
| `grafana.dashboard.annotations` | map of strings | `{}` | Annotations of the ConfigMap, such as the sidecar's folder annotation. |
