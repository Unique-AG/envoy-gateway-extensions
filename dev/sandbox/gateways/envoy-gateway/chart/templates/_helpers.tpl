{{/* The sandbox domain, required by every host. */}}
{{- define "sandbox-envoy-gateway.domain" -}}
{{ required "domain is required: the sandbox domain every host is built from" .Values.domain }}
{{- end }}

{{/* The name of the Gateway, from the sandbox object. */}}
{{- define "sandbox-envoy-gateway.gateway" -}}
{{ required "sandbox.gateway.name is required: the Gateway the workloads attach to" (.Values.sandbox.gateway).name }}
{{- end }}

{{/* The host of an entry with host or hostFrom (dict entry root): the name under the domain, or the domain itself for an
empty host; hostFrom names a test host of the sandbox object (services, web, idp, docs). */}}
{{- define "sandbox-envoy-gateway.host" -}}
{{- $domain := include "sandbox-envoy-gateway.domain" .root }}
{{- $label := .entry.host }}
{{- if .entry.hostFrom }}
{{- $label = required (printf "sandbox.hosts.%s is required" .entry.hostFrom) (index (.root.Values.sandbox.hosts | default dict) .entry.hostFrom) }}
{{- end }}
{{- if $label }}{{ printf "%s.%s" $label $domain }}{{ else }}{{ $domain }}{{ end }}
{{- end }}
