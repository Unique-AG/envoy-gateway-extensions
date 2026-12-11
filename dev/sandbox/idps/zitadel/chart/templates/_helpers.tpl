{{/* The identity provider host under the sandbox domain. */}}
{{- define "sandbox-zitadel.host" -}}
{{- $label := required "sandbox.hosts.idp is required" (.Values.sandbox.hosts | default dict).idp }}
{{- printf "%s.%s" $label (required "domain is required: the sandbox domain every host is built from" .Values.domain) }}
{{- end }}

{{/* A required entry of names (the objects this chart and the Zitadel release share). */}}
{{- define "sandbox-zitadel.name" -}}
{{- required (printf "names.%s is required" .key) (index (.root.Values.names | default dict) .key) }}
{{- end }}

{{/* The node every pod of the module runs on: worker 1, which the node-level tests never disrupt. */}}
{{- define "sandbox-zitadel.pinned" -}}
nodeSelector:
  sandbox.unique.test/ingress: "true"
{{- end }}
