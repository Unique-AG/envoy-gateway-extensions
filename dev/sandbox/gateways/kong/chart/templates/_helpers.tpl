{{/* The sandbox domain, required by every host. */}}
{{- define "sandbox-kong.domain" -}}
{{ required "domain is required: the sandbox domain every host is built from" .Values.domain }}
{{- end }}

{{/* The name of the Gateway, from the sandbox object. */}}
{{- define "sandbox-kong.gateway" -}}
{{ required "sandbox.gateway.name is required: the Gateway the workloads attach to" (.Values.sandbox.gateway).name }}
{{- end }}

{{/* A host (dict host root): the name under the domain, or the domain itself for an empty host. */}}
{{- define "sandbox-kong.host" -}}
{{- $domain := include "sandbox-kong.domain" .root }}
{{- if .host }}{{ printf "%s.%s" .host $domain }}{{ else }}{{ $domain }}{{ end }}
{{- end }}

{{/* The labels of the pods of one component (gateway or controller) of the Kong release. */}}
{{- define "sandbox-kong.selector" -}}
app.kubernetes.io/instance: {{ .root.Values.kongRelease }}
app.kubernetes.io/name: {{ .component }}
{{- end }}

{{/* The ICMP types the base policies allow: diagnostics, and the ICMPv6 neighbour, router and multicast discovery that
IPv6 needs to function. */}}
{{- define "sandbox-kong.icmps" -}}
- icmps:
    - fields:
        - type: Echo
          family: IPv4
        - type: EchoReply
          family: IPv4
        - type: NeighborSolicitation
          family: IPv6
        - type: NeighborAdvertisement
          family: IPv6
        - type: RouterSolicitation
          family: IPv6
        - type: RouterAdvertisement
          family: IPv6
        - type: MulticastListenerQuery
          family: IPv6
        - type: MulticastListenerReport
          family: IPv6
        - type: MulticastListenerDone
          family: IPv6
        - type: 143
          family: IPv6
        - type: EchoRequest
          family: IPv6
        - type: EchoReply
          family: IPv6
{{- end }}

{{/* The egress rule to the cluster DNS that both base policies carry. */}}
{{- define "sandbox-kong.dnsEgress" -}}
- toEndpoints:
    - matchLabels:
        k8s:io.kubernetes.pod.namespace: kube-system
        k8s:k8s-app: kube-dns
  toPorts:
    - ports:
        - port: "53"
          protocol: ANY
      rules:
        dns:
          - matchPattern: "*"
{{- end }}
