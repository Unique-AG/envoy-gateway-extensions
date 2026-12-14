{{/* The ticket store of the sandbox object, as JSON. */}}
{{- define "ticket-redis.store" -}}
{{- $s := required "sandbox.ticketRedis is required: the ticket store of the sandbox object" (.Values.sandbox).ticketRedis -}}
{{- if not (has $s.topology (list "single" "replication" "cluster")) -}}
{{- fail (printf "sandbox.ticketRedis.topology %q is none of single, replication, cluster (TICKET_REDIS)" (toString $s.topology)) -}}
{{- end -}}
{{- toJson $s -}}
{{- end }}

{{/* Labels of every object; component is primary, replica or cluster-node. The name label is the store's endpoint, so
a network policy that admits the endpoint admits every node of any topology. */}}
{{- define "ticket-redis.labels" -}}
app.kubernetes.io/name: {{ .store.name }}
app.kubernetes.io/part-of: {{ .root.Chart.Name }}
app.kubernetes.io/component: {{ .component }}
{{- end }}

{{/* The pod of one node: pinned to worker 1, which the node-level tests never disrupt, so no restart drops tickets or,
for a cluster, its membership; non-root with a read-only root and the data and test binary (make test/redis-cluster)
on empty dirs. redis-cli authenticates with REDISCLI_AUTH. */}}
{{- define "ticket-redis.pod" -}}
metadata:
  labels:
    {{- include "ticket-redis.labels" . | nindent 4 }}
spec:
  nodeSelector:
    sandbox.unique.test/ingress: "true"
  securityContext:
    runAsNonRoot: true
    runAsUser: 999
    runAsGroup: 1000
    fsGroup: 1000
    seccompProfile:
      type: RuntimeDefault
  containers:
    - name: redis
      image: {{ .root.Values.image }}
      args:
        - --port
        - {{ .store.port | quote }}
        - --requirepass
        - $(REDIS_PASSWORD)
        - --save
        - ""
        - --appendonly
        - "no"
        {{- range .args }}
        - {{ . | quote }}
        {{- end }}
      env:
        - name: REDIS_PASSWORD
          valueFrom:
            secretKeyRef:
              name: {{ .root.Values.passwordSecret }}
              key: password
        - name: REDISCLI_AUTH
          valueFrom:
            secretKeyRef:
              name: {{ .root.Values.passwordSecret }}
              key: password
        {{- if eq .component "cluster-node" }}
        - name: POD_NAME
          valueFrom:
            fieldRef:
              fieldPath: metadata.name
        {{- end }}
      ports:
        - name: redis
          containerPort: {{ .store.port }}
        {{- if eq .component "cluster-node" }}
        - name: cluster-bus
          containerPort: {{ add 10000 .store.port }}
        {{- end }}
      readinessProbe:
        exec:
          {{- if eq .component "replica" }}
          # Ready only while the replication from the primary is up.
          command: ["sh", "-c", "redis-cli -p {{ .store.port }} info replication | grep -q master_link_status:up"]
          {{- else }}
          command: ["redis-cli", "-p", {{ .store.port | quote }}, "ping"]
          {{- end }}
        periodSeconds: 2
      livenessProbe:
        tcpSocket:
          port: redis
        periodSeconds: 10
      securityContext:
        allowPrivilegeEscalation: false
        readOnlyRootFilesystem: true
        capabilities:
          drop: [ALL]
      workingDir: /data
      volumeMounts:
        - name: data
          mountPath: /data
        - name: tmp
          mountPath: /tmp
  volumes:
    - name: data
      emptyDir: {}
    - name: tmp
      emptyDir: {}
{{- end }}
