# Sandbox platform

What every gateway module needs, whatever the CNI and the gateway:

- the kind cluster
- the Gateway API CRDs
- the namespaces
- the dummy Secrets
- the sandbox CA with the listener certificates
- the in-cluster names of the sandbox domain
- the forwarder

This folder holds the data; the stage is `platform()` in [`platform.star`](platform.star), which installs the
resources below and returns `certs-ready`.

| Path | Content |
| --- | --- |
| `kind/` | Helm chart that renders the kind config (one control-plane, two workers, the metrics host port, the CNI's networking block) |
| `base/` | Helm chart of the namespaces, the dummy Secrets (dummy values under the names, namespaces and keys the gateway configuration and Redis read, not secrets), the CA issuers and one Certificate per listener of the `sandbox` object |
| `certs/` | values of the cert-manager chart |
| `forwarder/` | chart of the Envoy config of the forwarder, rendered by `make sandbox/forwarder/config` |
| `dns/` | the Job that checks the in-cluster names ([Hostnames](#hostnames)) |

| Tilt resource | Ready means |
| --- | --- |
| `gateway-api-crds` | the bundle of `GATEWAY_API_VERSION` matches `GATEWAY_API_CRDS_SHA256` and every CRD is Established |
| `sandbox-namespaces` | release of `base/` with `parts={namespaces}`: the namespaces and the dummy Secrets exist |
| `cert-manager` | the release is installed and its webhook answers |
| `sandbox-certs`, `certs-ready` | release of `base/` with `parts={certificates}`, installed after cert-manager because it needs its CRDs; the CA issuer and every Certificate in `system` are Ready |
| `forwarder` | `FORWARDER=on` only: the forwarder accepts connections on the host port; the gateway ready check behind it curls through that port |

## Cluster

`make sandbox/cluster` renders `kind/` into `.tools/kind-config.yaml` and creates the cluster. The node labels record
the shape (`sandbox.unique.test/cni`, `sandbox.unique.test/idp`, `sandbox.unique.test/pool`), and the `Tiltfile` fails with "cluster has N workers
and CNI X, run make sandbox/down first" (or "created for IDP X") when they differ from the settings, so a deleted `.tools/` needs only
`make sandbox/cluster` again.

## Isolation

The sandbox never reads or writes your kube config or Helm configuration. `make` sets `KUBECONFIG=.tools/kubeconfig` and
passes `--kubeconfig` to every kind call; Helm repositories, cache and registry credentials live in `.tools/helm`.
The `Tiltfile` refuses any other kube config or context. Tilt extensions are pinned by commit (`TILT_EXTENSIONS_REF`), the
Gateway API CRD bundle by its sha256 (`GATEWAY_API_CRDS_SHA256`, update it with `GATEWAY_API_VERSION`). Renovate
updates every pin ([pins reference](../../../docs/reference/pins.md)); its pull request for `GATEWAY_API_VERSION`
carries a note to update the checksum. Every image pinned by digest must be a multi-platform index
(`make image/multiarch`).

## Certificates

A self-signed ClusterIssuer creates the sandbox CA (the Secret of `SANDBOX_CA_SECRET`, ten years), a CA ClusterIssuer
signs one Certificate per Gateway listener in `system`, under the Secret name the Gateway references. The e2e tests
read that Secret (the API returns every key of a Secret) and use only its `ca.crt`. `certs-ready` waits for
the CA issuer and all Certificates and names the stuck object on failure. A deployment would create the same Secrets
through cert-manager's Gateway API support and ACME, which cannot run on kind. A gateway module that needs other Secret
names adds a listener to `gateway.listeners` in its own `chart/values.yaml`; `make sandbox/values` hands the list to the base chart, which issues the Certificates.

## Forwarder

Cilium announces `LB_IP` on the sandbox network and one Envoy container, `<SANDBOX_CLUSTER>-fwd`,
forwards the host ports `FORWARDER_HTTP_PORT` and `FORWARDER_HTTPS_PORT` (bound to 127.0.0.1 only, like the
kind port mappings) to it, because Docker Desktop's VM network is not routable from the Mac. The forwarder is a Tilt
resource while Tilt runs (it serves the container through `make sandbox/forwarder/serve`); `make test/e2e` reuses a running forwarder or starts the same container itself, detached with
`--restart unless-stopped` (`make sandbox/forwarder/up`, which calls `make sandbox/forwarder/run`; `make sandbox/forwarder/down`). `make sandbox/doctor` checks
that ports 80 and 443 are free or held by the forwarder; otherwise it prints the `FORWARDER_FALLBACK_*` ports as
`FORWARDER_HTTP_PORT` and `FORWARDER_HTTPS_PORT` to export. The Envoy config is rendered from `LB_IP` at every start.
`LB_IP` must lie inside `DOCKER_SUBNET` (`make sandbox/modules` checks it) and outside the node addresses. If
`DOCKER_SUBNET` clashes with a VPN, change it and `LB_IP` together.

`FORWARDER=off` (Linux only) skips the forwarder: the host routes the sandbox subnet through its Docker bridge, so it
dials `LB_IP:443` directly. Tilt's readiness checks connect to `LB_IP`, and `make test/e2e` exports
`GATEWAY_ADDR=<LB_IP>:443`, so the e2e tests resolve nothing. The end-to-end workflow runs this way; it has
not been run on a developer machine. On macOS keep the default `FORWARDER=on`.

### Two gateways

With a combined gateway module ([combined gateways](../README.md#combined-gateways)) the forwarder is also the switch
between the two gateways. Two more host ports, `FORWARDER_PRIMARY_HTTPS_PORT` and `FORWARDER_SECONDARY_HTTPS_PORT`,
always reach `LB_IP` and `LB_IP_ALT`. `FORWARDER_HTTP_PORT` and `FORWARDER_HTTPS_PORT` spread new connections over both
by weight. The weights live in two endpoint files under `.tools/`, mounted writable into the container. Envoy watches
their folder and reloads on a rename.

`make sandbox/shift WEIGHTS=<primary>/<secondary>` writes both files and renames them inside the container, so 0 to
1000 each, `100/0` rolls back. A rename on the Mac side does not reach the container's file watch through Docker
Desktop's file sharing. The forwarder starts at `100/0`. A weight applies to new TCP connections only: the forwarder
is a TCP proxy, so a connection that is open (a keep-alive client, a WebSocket, an SSE stream) stays on the gateway it
was opened on until it closes. Measured on macOS Docker Desktop, a new weight is in force about 0.1 to 0.2 s after
`make sandbox/shift` starts, the `docker exec` included.

### After a Docker Desktop restart

A Docker Desktop restart stops every container. kind nodes have restart policy `on-failure`, so they may stay down; the
forwarder of `make test/e2e` (`--restart unless-stopped`) comes back on its own.

1. `docker ps -a --filter name=gateway-sandbox` lists the nodes (and the forwarder); start any
   that is `Exited` with `docker start`.
2. `kubectl --kubeconfig .tools/kubeconfig get nodes` shows all nodes Ready within a few minutes.
3. `make sandbox/start` finishes green without recreating the cluster; if not, `make sandbox/down && make sandbox/start`.
4. With `FORWARDER=on`, the forwarder Tilt ran during `make sandbox/start` ended with it: start the
   persistent one with `make sandbox/forwarder/up` (same forwarder ports). Then the curl to
   the docs host (`SANDBOX_HOST_DOCS`) answers 301 again.

## Hostnames

Every sandbox host is a name under `SANDBOX_DOMAIN`. Its default, `127.0.0.1.nip.io`, resolves every name to loopback
through the public wildcard DNS service nip.io, without root or `/etc/hosts` lines. Public DNS needs internet access,
and corporate DNS or router DNS-rebind protection can block answers that point at 127.0.0.1. The e2e tests then dial
`GATEWAY_FALLBACK_ADDR` (127.0.0.1 and the forwarder port) with the requested Host header and TLS server name and log the
path they used; the readiness checks never resolve the names. A domain without public DNS (`SANDBOX_DOMAIN=sandbox.example.test make sandbox/start`)
takes the same path. A browser needs `/etc/hosts` lines (root) or another resolver in either case.

Pods never ask public DNS: inside a pod 127.0.0.1 is the pod itself. CoreDNS answers every name under `SANDBOX_DOMAIN` with
the address of the gateway's Service, which the gateway module declares (`service` of `gateway_module()` in
[`lib/modules.star`](../lib/modules.star)), so `https://<name>.<SANDBOX_DOMAIN>/` from a pod reaches the gateway on port
443, offline. The `gateway-dns` resource adds the rewrite rule to the Corefile in `kube-system` (the rest stays as kind
created it) and restarts CoreDNS; it reruns on every Tilt start, replaces its earlier rule and deletes the earlier
check Job, so the check runs again. Before the workloads
start, the Job of `dns/` (`gateway-dns-check`) proves it from a pod: the host of the gateway's ready URL must resolve to
the Service address, not 127.0.0.1, and answer HTTPS with a certificate of the sandbox CA. Its log line names the
address and the HTTP status, or what failed.
