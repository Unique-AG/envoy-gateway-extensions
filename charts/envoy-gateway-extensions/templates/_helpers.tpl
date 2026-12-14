{{- define "egx.fullname" -}}
{{- if .Values.fullnameOverride }}
{{- .Values.fullnameOverride | trunc 63 | trimSuffix "-" }}
{{- else }}
{{- $name := default .Chart.Name .Values.nameOverride }}
{{- if contains $name .Release.Name }}
{{- .Release.Name | trunc 63 | trimSuffix "-" }}
{{- else }}
{{- printf "%s-%s" .Release.Name $name | trunc 63 | trimSuffix "-" }}
{{- end }}
{{- end }}
{{- end }}

{{- define "egx.labels" -}}
helm.sh/chart: {{ printf "%s-%s" .Chart.Name .Chart.Version | replace "+" "_" | trunc 63 | trimSuffix "-" }}
app.kubernetes.io/name: {{ default .Chart.Name .Values.nameOverride }}
app.kubernetes.io/instance: {{ .Release.Name }}
app.kubernetes.io/version: {{ .Chart.AppVersion | quote }}
app.kubernetes.io/managed-by: {{ .Release.Service }}
{{- end }}

{{/* The name of the EnvoyProxy. */}}
{{- define "egx.envoyProxyName" -}}
{{- default (include "egx.fullname" .) .Values.envoyProxy.name }}
{{- end }}

{{/* "true" when the chart creates the EnvoyProxy; an empty envoyProxy.create follows gatewayClass.create. */}}
{{- define "egx.envoyProxyCreate" -}}
{{- $create := .Values.envoyProxy.create }}
{{- if kindIs "invalid" $create }}{{ $create = .Values.gatewayClass.create }}{{ end }}
{{- if $create }}true{{ end }}
{{- end }}

{{/* The namespace of the EnvoyProxy: the release's when the chart's class refers to it, else the Gateway's, the only
namespace the controller resolves a Gateway's reference in. */}}
{{- define "egx.envoyProxyNamespace" -}}
{{- if .Values.gatewayClass.create }}{{ .Release.Namespace }}{{ else }}{{ include "egx.gatewayNamespace" . }}{{ end }}
{{- end }}

{{/* The namespace of the Gateway and of its policies. */}}
{{- define "egx.gatewayNamespace" -}}
{{- default .Release.Namespace .Values.gateway.namespace }}
{{- end }}

{{/* The Service of the envoy-gateway-ext-authz release, named as the envoy-gateway-ext-authz chart names it. */}}
{{- define "egx.authzService" -}}
{{- $sub := .Values.extAuthz }}
{{- if $sub.fullnameOverride }}
{{- $sub.fullnameOverride | trunc 63 | trimSuffix "-" }}
{{- else }}
{{- $name := default "envoy-gateway-ext-authz" $sub.nameOverride }}
{{- if contains $name .Release.Name }}
{{- .Release.Name | trunc 63 | trimSuffix "-" }}
{{- else }}
{{- printf "%s-%s" .Release.Name $name | trunc 63 | trimSuffix "-" }}
{{- end }}
{{- end }}
{{- end }}

{{/* A Go or Gateway API duration (list key value) such as 2s, 1m30s or 1500000us in milliseconds, summed in nanoseconds
so every unit the service accepts is exact; anything the service would refuse fails the render. */}}
{{- define "egx.durationMs" -}}
{{- $key := index . 0 }}
{{- $value := toString (index . 1) }}
{{- if not (regexMatch "^\\+?(0|(([0-9]+(\\.[0-9]*)?|\\.[0-9]+)(ns|us|µs|μs|ms|s|m|h))+)$" $value) }}
{{- fail (printf "%s %q is not a duration the service accepts: a number with a unit of ns, us, µs, ms, s, m or h, such as 2s, 500ms or 1m30s" $key $value) }}
{{- end }}
{{- $units := dict "h" 3600000000000.0 "m" 60000000000.0 "s" 1000000000.0 "ms" 1000000.0 "us" 1000.0 "µs" 1000.0 "μs" 1000.0 "ns" 1.0 }}
{{- $total := 0.0 }}
{{- range regexFindAll "[0-9.]+(ns|us|µs|μs|ms|s|m|h)" $value -1 }}
{{- $total = addf $total (mulf (float64 (regexFind "[0-9.]+" .)) (get $units (regexReplaceAll "[0-9.]+" . ""))) }}
{{- end }}
{{- divf $total 1000000.0 }}
{{- end }}

{{/* Fails unless the proxy waits longer than the service may take for a Check: its longest dependency timeout. A
proxy that gives up first answers statusOnError instead of the service's refusal. A zero or empty timeout takes the
service's default as it does: 2s for the dependencies, the dependency timeout for API keys. */}}
{{- define "egx.checkTimeouts" -}}
{{- $config := .Values.extAuthz.config | default dict }}
{{- $budget := include "egx.durationMs" (list "extAuthz.config.timeouts.dependency" (dig "timeouts" "dependency" "" $config | default "0s")) | float64 }}
{{- if eq $budget 0.0 }}{{ $budget = 2000.0 }}{{ end }}
{{- $apiKey := include "egx.durationMs" (list "extAuthz.config.apiKey.timeout" (dig "apiKey" "timeout" "" $config | default "0s")) | float64 }}
{{- if gt $apiKey $budget }}{{ $budget = $apiKey }}{{ end }}
{{- if le (include "egx.durationMs" (list "extAuth.timeout" .Values.extAuth.timeout) | float64) $budget }}
{{- fail (printf "extAuth.timeout %s must be above the longest dependency timeout of the service (%vms): timeouts.dependency and apiKey.timeout of extAuthz.config" .Values.extAuth.timeout $budget) }}
{{- end }}
{{- end }}

{{/* The extAuth block of a SecurityPolicy that calls the service on a port (dict root, port). The backend carries its
namespace, which a ReferenceGrant admits when the policy lives elsewhere. */}}
{{- define "egx.extAuth" -}}
extAuth:
  failOpen: {{ .root.Values.extAuth.failOpen }}
  statusOnError: {{ .root.Values.extAuth.statusOnError }}
  timeout: {{ .root.Values.extAuth.timeout }}
  grpc:
    backendRefs:
      - group: ""
        kind: Service
        name: {{ include "egx.authzService" .root }}
        namespace: {{ .root.Release.Namespace }}
        port: {{ .port }}
    {{- with .root.Values.extAuth.backendSettings }}
    backendSettings:
      {{- toYaml . | nindent 6 }}
    {{- end }}
{{- end }}

{{/* The cors block of a SecurityPolicy; nothing without origins. */}}
{{- define "egx.cors" -}}
{{- with .Values.extAuth.cors }}
{{- if .allowOrigins }}
cors:
  allowOrigins:
    {{- toYaml .allowOrigins | nindent 4 }}
  allowMethods:
    {{- toYaml .allowMethods | nindent 4 }}
  allowHeaders:
    {{- toYaml .allowHeaders | nindent 4 }}
  {{- with .exposeHeaders }}
  exposeHeaders:
    {{- toYaml . | nindent 4 }}
  {{- end }}
  allowCredentials: {{ .allowCredentials }}
  maxAge: {{ .maxAge }}
{{- end }}
{{- end }}
{{- end }}

{{/* What a route policy does in a mode (dict root, mode): api-key calls the service's API-key port, none adds no
check, blocked denies every request. Each repeats the CORS block, because a route's policy replaces the Gateway's. */}}
{{- define "egx.modeSpec" -}}
{{- if eq .mode "api-key" }}
{{- include "egx.extAuth" (dict "root" .root "port" (.root.Values.extAuthz.service.apiKeyGrpcPort | default 9002)) }}
{{- end }}
{{- with include "egx.cors" .root | trim }}
{{ . }}
{{- end }}
{{- if eq .mode "blocked" }}
authorization:
  defaultAction: Deny
{{- end }}
{{- end }}

{{/* The targetRefs of a policy for the HTTPRoutes of a list entry. */}}
{{- define "egx.routeTargets" -}}
targetRefs:
  {{- range required "every route list entry needs routes" .routes }}
  - group: gateway.networking.k8s.io
    kind: HTTPRoute
    name: {{ . }}
  {{- end }}
{{- end }}

{{/* The targetRefs of a policy for the Gateway. */}}
{{- define "egx.gatewayTarget" -}}
targetRefs:
  - group: gateway.networking.k8s.io
    kind: Gateway
    name: {{ .Values.gateway.name }}
{{- end }}
