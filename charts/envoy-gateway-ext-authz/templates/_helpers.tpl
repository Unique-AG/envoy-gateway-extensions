{{- define "envoy-gateway-ext-authz.name" -}}
{{- default .Chart.Name .Values.nameOverride | trunc 63 | trimSuffix "-" }}
{{- end }}

{{- define "envoy-gateway-ext-authz.fullname" -}}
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

{{- define "envoy-gateway-ext-authz.selectorLabels" -}}
app.kubernetes.io/name: {{ include "envoy-gateway-ext-authz.name" . }}
app.kubernetes.io/instance: {{ .Release.Name }}
{{- end }}

{{- define "envoy-gateway-ext-authz.labels" -}}
helm.sh/chart: {{ printf "%s-%s" .Chart.Name .Chart.Version | replace "+" "_" | trunc 63 | trimSuffix "-" }}
{{ include "envoy-gateway-ext-authz.selectorLabels" . }}
app.kubernetes.io/version: {{ .Chart.AppVersion | quote }}
app.kubernetes.io/managed-by: {{ .Release.Service }}
{{- end }}

{{- define "envoy-gateway-ext-authz.serviceAccountName" -}}
{{- if .Values.serviceAccount.create }}
{{- default (include "envoy-gateway-ext-authz.fullname" .) .Values.serviceAccount.name }}
{{- else }}
{{- default "default" .Values.serviceAccount.name }}
{{- end }}
{{- end }}

{{/* A digest wins over the tag; the tag defaults to the appVersion. */}}
{{- define "envoy-gateway-ext-authz.image" -}}
{{- if .Values.image.digest }}
{{- printf "%s@%s" .Values.image.repository .Values.image.digest }}
{{- else }}
{{- printf "%s:%s" .Values.image.repository (default .Chart.AppVersion .Values.image.tag) }}
{{- end }}
{{- end }}

{{/* The environment variable of a secret reference ({name, key}); nothing when the reference has no name (dict env, ref). */}}
{{- define "envoy-gateway-ext-authz.secretEnv" -}}
{{- if .ref.name }}
- name: {{ .env }}
  valueFrom:
    secretKeyRef:
      name: {{ .ref.name }}
      key: {{ .ref.key }}
{{- end }}
{{- end }}

{{/* The namespace of the proxy pods; empty is the release namespace. */}}
{{- define "envoy-gateway-ext-authz.proxyNamespace" -}}
{{- default .Release.Namespace .Values.networkPolicy.proxy.namespace }}
{{- end }}

{{/* What joins the configuration to the chart's own values, which the generated schema of the configuration cannot
see: tickets need the record secret. */}}
{{- define "envoy-gateway-ext-authz.checkConfig" -}}
{{- $tickets := or (dig "ticket" "redisAddr" "" .Values.config) (dig "ticket" "redisClusterNodes" list .Values.config) }}
{{- if and $tickets (not .Values.secrets.ticketRecordSecret.name) }}
{{- fail "secrets.ticketRecordSecret.name is required while config.ticket.redisAddr or config.ticket.redisClusterNodes is set: the service refuses tickets without the record secret" }}
{{- end }}
{{- end }}

{{/* Fails unless the grace period outlasts the shutdown: shutdownDelay, then the 10s the service gives the calls in
flight (its stopTimeout). Otherwise the kubelet kills the pod while calls are still being answered. */}}
{{- define "envoy-gateway-ext-authz.checkShutdown" -}}
{{- $units := dict "h" 3600.0 "m" 60.0 "s" 1.0 "ms" 0.001 "us" 0.000001 "µs" 0.000001 "ns" 0.000000001 }}
{{- $delay := 0.0 }}
{{- range regexFindAll "[0-9.]+(ns|us|µs|ms|s|m|h)" (toString .Values.shutdownDelay) -1 }}
{{- $delay = addf $delay (mulf (float64 (regexFind "[0-9.]+" .)) (get $units (regexReplaceAll "[0-9.]+" . ""))) }}
{{- end }}
{{- if le (float64 .Values.terminationGracePeriodSeconds) (addf $delay 10.0) }}
{{- fail (printf "terminationGracePeriodSeconds %v must be above shutdownDelay %s plus the 10s the service gives the calls in flight" .Values.terminationGracePeriodSeconds .Values.shutdownDelay) }}
{{- end }}
{{- end }}
