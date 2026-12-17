{{/* The mock-services image; untagged unless Tilt sets the tag of the image it built. */}}
{{- define "mock-services.image" -}}
{{ .Values.image.repository }}{{ with .Values.image.tag }}:{{ . }}{{ end }}
{{- end }}

{{/* Whether a roles entry runs the mock-services image; role none needs upstream. */}}
{{- define "mock-services.mock" -}}
{{- if not (has .role (list "idp" "api-key-validator" "webclient" "guide" "hostproxy" "none")) }}
{{- fail (printf "roles %s: role must be idp, api-key-validator, webclient, guide, hostproxy or none, got '%v'" .name .role) }}
{{- end }}
{{- if and (eq .role "none") (not .upstream) }}
{{- fail (printf "roles %s: role none needs upstream" .name) }}
{{- end }}
{{- if ne .role "none" }}true{{ end }}
{{- end }}

{{/* The host label of a roles entry: its route, or the label of the sandbox host that routeFrom names. */}}
{{- define "mock-services.label" -}}
{{- if .role.routeFrom }}
{{- required (printf "roles %s: sandbox.hosts.%s is required" .role.name .role.routeFrom) (index (.root.Values.sandbox.hosts | default dict) .role.routeFrom) }}
{{- else }}
{{- .role.route }}
{{- end }}
{{- end }}

{{/* The host of a roles entry (dict role, root): its route under the sandbox domain. */}}
{{- define "mock-services.host" -}}
{{- $label := include "mock-services.label" . }}
{{- if not $label }}
{{- fail (printf "roles %s: role %s needs route or routeFrom, the host it answers on" .role.name .role.role) }}
{{- end }}
{{- printf "%s.%s" $label (required "domain is required: the sandbox domain every host is built from" .root.Values.domain) }}
{{- end }}

{{/* The port name of a roles entry. */}}
{{- define "mock-services.portName" -}}
{{ if eq .role "none" }}{{ .upstream.name }}{{ else }}http{{ end }}
{{- end }}

{{/* Annotations of a roles entry (dict role, deployment): its own, the latest-tag ignore for the mock-services image,
the no-anti-affinity ignore on a spread Deployment. */}}
{{- define "mock-services.annotations" -}}
{{- $role := .role }}
{{- $annotations := deepCopy ($role.annotations | default dict) }}
{{- if include "mock-services.mock" $role }}
{{- $_ := set $annotations "ignore-check.kube-linter.io/latest-tag" "Tilt replaces the untagged mock-services with the image it just built" }}
{{- end }}
{{- if and .deployment $role.spread }}
{{- $_ := set $annotations "ignore-check.kube-linter.io/no-anti-affinity" "a required topology spread on the hostname places one replica per worker" }}
{{- end }}
{{- with $annotations }}
{{- toYaml . }}
{{- end }}
{{- end }}
