{{/* The sandbox domain, required by every host. */}}
{{- define "sandbox-kong.domain" -}}
{{ required "domain is required: the sandbox domain every host is built from" .Values.domain }}
{{- end }}

{{/* The name of the Gateway, from the sandbox object. */}}
{{- define "sandbox-kong.gateway" -}}
{{ required "sandbox.gateway.name is required: the Gateway the workloads attach to" (.Values.sandbox.gateway).name }}
{{- end }}

{{/* The host of an entry with host or hostFrom (dict entry root): the name under the domain, or the domain itself for an
empty host; hostFrom names a test host of the sandbox object (services, web, idp, docs). */}}
{{- define "sandbox-kong.host" -}}
{{- $domain := include "sandbox-kong.domain" .root }}
{{- $label := .entry.host }}
{{- if .entry.hostFrom }}
{{- $label = required (printf "sandbox.hosts.%s is required" .entry.hostFrom) (index (.root.Values.sandbox.hosts | default dict) .entry.hostFrom) }}
{{- end }}
{{- if $label }}{{ printf "%s.%s" $label $domain }}{{ else }}{{ $domain }}{{ end }}
{{- end }}

{{/* The release of the kong/ingress chart, which the Tiltfile sets. */}}
{{- define "sandbox-kong.release" -}}
{{ required "kongRelease is required: the release name of the kong/ingress chart" .Values.kongRelease }}
{{- end }}

{{/* The status port of the Kong gateway. */}}
{{- define "sandbox-kong.statusPort" -}}
{{ required "statusPort is required: the status port of the kong/ingress chart" .Values.statusPort }}
{{- end }}

{{/* The labels of the pods of one component (gateway or controller) of the Kong release. */}}
{{- define "sandbox-kong.selector" -}}
app.kubernetes.io/instance: {{ include "sandbox-kong.release" .root }}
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

{{/* The plugin's Redis fields for sandbox.ticketRedis: the seed nodes of a cluster, which has database 0 only, or the
one address a single node and a replication's primary-following Service share. */}}
{{- define "sandbox-kong.ticketStore" -}}
{{- $redis := required "sandbox.ticketRedis is required: the ticket store the plugin writes to" .Values.sandbox.ticketRedis }}
{{- if eq $redis.topology "cluster" }}
redis_cluster_enabled: true
redis_cluster_name: {{ $redis.clusterName }}
redis_cluster_nodes:
{{- range $redis.nodes }}
  {{- $hostPort := splitList ":" . }}
  - host: {{ first $hostPort }}
    port: {{ last $hostPort }}
{{- end }}
redis_database: 0
{{- else }}
redis_host: {{ printf "%s.%s.svc.cluster.local" $redis.name $redis.namespace }}
redis_port: {{ $redis.port }}
redis_database: 7
{{- end }}
{{- end }}
