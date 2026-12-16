# Authorization service

The authorization service decides every request on the gateway. Envoy Gateway asks it over gRPC with the
[ext_authz](glossary.md#ext_authz) API, and the proxy applies the answer.

> [!TIP]
> **In short**
>
> - It reads the auth mode of the matched route, then checks a bearer token, a WebSocket ticket or an API key.
> - A public route passes without an identity. A blocked route is refused.
> - A request it cannot positively authenticate never reaches the backend.
> - The backend receives the caller's identity as request headers.

## Ports

| Port | Protocol | Serves |
| --- | --- | --- |
| 9001 | gRPC | ext_authz of every mode, and the gRPC health service |
| 9090 | HTTP | `GET /metrics` (Prometheus) |
| 8081 | HTTP | `GET /healthz` (liveness), `GET /readyz` (readiness) |

Each address is a flag; `envoy-gateway-ext-authz --help` lists them.

## Deploy

The [gateway chart](../../charts/envoy-gateway-extensions/README.md) installs the service through the
[service chart](../../charts/envoy-gateway-ext-authz/README.md), which also works on its own. Every value of both is
in the [gateway chart values](gateway-chart-values.md) and the [service chart values](service-chart-values.md).

- The image holds one static binary on a distroless base, without a shell. It runs as user 65532 with a read-only root
  file system.
- One YAML file configures it, and secrets come from environment variables. The
  [configuration reference](authorization-service-configuration.md) lists both.

## Health and shutdown

On shutdown the service first turns unready, so the gateway stops sending it requests. It keeps answering for 5 s, then
gives the calls in flight at most 10 s. The pod's termination grace period must be longer than both together.

Unready means `/readyz` answers 503 and the gRPC health service reports `NOT_SERVING`. A gRPC connection that has not
finished its HTTP/2 setup within 5 s is closed, so a silent client cannot hold the shutdown longer.

## Metrics

The service exports four series: decisions, denials, the time to answer a check, and failed dependency calls. No metric
carries a credential, user or company. The [behaviour reference](authorization-service-behaviour.md#metrics) lists
their labels.

## Read next

[Authorization service behaviour](authorization-service-behaviour.md) describes the modes, the decisions, the identity
headers and the contracts the service keeps.
