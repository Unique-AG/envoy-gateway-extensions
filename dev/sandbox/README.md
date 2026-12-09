# Gateway sandbox

A kind cluster for testing a gateway black-box: Cilium, the Gateway API CRDs, cert-manager with a sandbox CA, a Kong
configuration modelled on a typical production setup, then the backend and the test suite. The Makefile only creates and
deletes the cluster and calls Tilt; everything inside the cluster is declared in Tiltfiles as real `helm upgrade --install --wait` releases, in one
strict chain:

```text
make sandbox/cluster      Docker network + kind cluster (nodes stay NotReady until the CNI is installed)
tilt: cilium -> gateway-api-crds -> sandbox-namespaces -> cert-manager -> sandbox-certs -> certs-ready
      -> kong-plugins -> kong-env -> kong -> kong-config -> (forwarder) -> kong-ready -> apps -> e2e
```

Every stage starts only after the previous gate holds, so a green `make sandbox/e2e` means the whole chain works.

## Layout

| Path | Content |
| --- | --- |
| `settings.env` | every switch and version, `KEY=VALUE` |
| `namespaces.yaml` | `system`, `apps`, `cache`, `cert-manager`, `ops` |
| `kind/` | Helm chart that renders the kind config from `WORKER_NODES`, ports and the CNI's networking block |
| `certs/` | cert-manager values, the CA issuers and one Certificate per listener Secret of the Kong configuration |
| `fixtures/` | `dummy-secrets.yaml`: dummy values under the names, namespaces and keys the Kong configuration reads, not secrets |
| `forwarder/` | `envoy.yaml` of the `cilium-l2` ingress mode |
| `modules/cni/<name>/`, `modules/gateway/<name>/` | the pluggable parts, see below |
| `apps/` | the sandbox apps and mock services every gateway is tested with (see Apps) |

## Topology

One control-plane and `WORKER_NODES` workers (default 2, 1 to 4) on the Docker network `DOCKER_NETWORK`
(`DOCKER_SUBNET`), never on kind's shared network.

| Node | Labels | Runs |
| --- | --- | --- |
| control-plane | `sandbox.unique.test/cni` | API server, Cilium agent; keeps its NoSchedule taint, no workloads |
| worker 1 | `sandbox.unique.test/ingress=true`, `.../pool=gateway` | host port mappings (8443 and 18100), one gateway replica; never disrupted |
| worker 2 | `.../pool=apps` | second gateway replica, backend and mock services |
| worker 3, 4 | pool alternates `gateway`, `apps` | more replicas or apps |

The host port mappings bind to 127.0.0.1 on worker 1 only. Gateway replicas (`GATEWAY_REPLICAS`, default 2, capped at
`WORKER_NODES`) run one per worker; apps prefer `pool=apps`, so with two workers a request crosses nodes.

The kind config is rendered by `make sandbox/cluster` into `.tools/kind-config.yaml` when it creates the cluster. The Tiltfile
reads the shape from the node labels of the running cluster and fails with "cluster has N workers and CNI X, run make sandbox/down
first" when `WORKER_NODES` or `--cni` differ, so a deleted `.tools/` needs only `make sandbox/cluster` again.

## Variables and precedence

`settings.env` holds every switch and version. The Makefile includes it and exports it; the sandbox `Tiltfile` reads it and passes
the result to every module as `ctx`. No module hard-codes a version, cluster name or port. The domain is fixed:
`certs/certificates.yaml` and the Kong configuration name `127.0.0.1.nip.io`, so `make` and the Tiltfile refuse another
`NIP_DOMAIN`. Highest wins:

1. A Tilt flag, for the switches only: `tilt up -- --gateway=kong`, or `tilt args -- --gateway=...` on a running session.
2. A Make variable or an environment variable: `make sandbox/up GATEWAY=kong`, `make sandbox/up KONG_CHART_VERSION=...`,
   `make sandbox/cluster WORKER_NODES=1`, `make sandbox/up GATEWAY_REPLICAS=1`, `make sandbox/up INGRESS_MODE=cilium-l2`.
3. The default in `settings.env`.

Cluster-shape keys (`CNI`, `SANDBOX_CLUSTER`, `KIND_NODE_IMAGE`, `WORKER_NODES`, `DOCKER_NETWORK`, `DOCKER_SUBNET`, the host
ports) take effect at `make sandbox/cluster` only; changing them needs `make sandbox/down` first. `GATEWAY_REPLICAS` and `INGRESS_MODE`
apply on the next `make sandbox/up` without a new cluster.

`make sandbox/e2e` prints everything Tilt logs (about 1000 lines on a green run, mostly Kong and Cilium pod logs), so a failure shows
the failing resource's own output. `TILT_CI_FLAGS="--log-source build"` shortens it to about 300 lines but drops the error
text of a failing local resource; add `--output-snapshot-on-exit snapshot.json` to keep the timestamps of every stage.

## Isolation

The sandbox never reads or writes your kube config or Helm configuration. `make` sets `KUBECONFIG=.tools/kubeconfig` and
passes `--kubeconfig` to every kind call; Helm repositories, cache and registry credentials live in `.tools/helm`. The
Tiltfile refuses any other kube config or context. Tilt extensions are pinned by commit (`TILT_EXTENSIONS_REF`), the
Gateway API CRD bundle by its sha256 (`GATEWAY_API_CRDS_SHA256`, update it with `GATEWAY_API_VERSION`). Renovate updates
the annotated pins of `settings.env` and `make/*.mk`, the image digests of the manifests, Helm values and the suite,
the Dockerfile and the Go lines of `go.work`; its pull request for `GATEWAY_API_VERSION` carries a note to update the
checksum. Every image pinned by digest must be a multi-platform index with linux/amd64 and linux/arm64
(`make image/multiarch`, part of `make static`).

## Module contract

The sandbox `Tiltfile` loads `modules/cni/<cni>/Tiltfile` and `modules/gateway/<gateway>/Tiltfile` with `load_dynamic`; an unknown
name fails with the list of existing folders (`make` checks it before it creates anything). It passes `ctx`:

| Key | Content |
| --- | --- |
| `settings` | all of `settings.env` after overrides |
| `module_dir` | the module's folder, relative to `dev/sandbox/`, the folder of the sandbox `Tiltfile` against which Tilt resolves every relative path |
| `cluster`, `context` | cluster name and kube context |
| `domain` | `NIP_DOMAIN` |
| `ingress_mode`, `lb_ip`, `host_port` | the mode, the announced address, the host port of the mode |
| `host_ip` | the address the host dials for the mode: `127.0.0.1`, or `lb_ip` in `cilium-l2` mode with `FORWARDER=off` |
| `worker_nodes`, `gateway_replicas` | counts |
| `helm_flags` | `--wait`, `--timeout=5m`, `--create-namespace`: every module uses them on every `helm_resource` |
| `host_path` | function: `ctx['host_path'](deps)` returns the resources a readiness check must wait for (adds the forwarder in `cilium-l2` mode unless `FORWARDER=off`) |

| Module | Must provide | Ready means |
| --- | --- | --- |
| CNI | `Tiltfile` with `setup(ctx)` returning the ready resource name; `values.yaml`; `README.md`. Optional: `kind-networking.yaml` (a values file for the kind config chart with only a top-level `networking:` block; nodes, labels and port mappings stay in the chart), `suite.env`. `setup` fails for an ingress mode it does not support; Cilium supports both and installs `l2/` in `cilium-l2` mode, other CNIs support `nodeport`. | all CNI workloads Ready and the nodes Ready: pods can network; in `cilium-l2` mode also the pool and policy installed |
| Gateway | `Tiltfile` with `setup(ctx, deps)` returning the ready resource name; values and manifests; `suite.env` (`E2E_KNOWN_FINDINGS`, `E2E_CAPABILITIES`, `GATEWAY_WORKLOAD`, `GATEWAY_POD_SELECTOR`, optional `GATEWAY_METRICS_PATH`); `README.md`. Uses the root's Gateway API CRDs (never installs its own) and the listener Secrets that `certs/` issues in `system` (a module needing other Secret names adds Certificates there). Per mode: `nodeport` = NodePort 30443 for TLS with `externalTrafficPolicy: Cluster`; `cilium-l2` = `type: LoadBalancer` pinned to `ctx['lb_ip']` with the annotation `lbipam.cilium.io/ips` and `externalTrafficPolicy: Local`. Optionally NodePort 30100 for metrics. Runs `gateway_replicas` proxy pods on workers only, one per worker (required anti-affinity on hostname, `maxSurge: 0`). | Gateway `sandbox-gateway` in `system` is Programmed and answers HTTPS on the mode's host port, checked by a curl resource with retries |

The apps stage always attaches its HTTPRoutes to `system/sandbox-gateway`, so it never depends on the gateway choice.

The suite gets `GATEWAY_DOMAIN` (`NIP_DOMAIN`), `GATEWAY_PORT` and `GATEWAY_FALLBACK_ADDR` (`127.0.0.1:<port>`) for the mode,
`E2E_INGRESS_MODE`, `GATEWAY_CA_SECRET` (`cert-manager/sandbox-ca`), `E2E_KUBE_CONTEXT` and `GATEWAY_METRICS_URL`, merged
with both modules' `suite.env` (comma lists are joined, other keys: the gateway wins). `make test/e2e` computes the same values,
so `go test` runs identically inside and outside Tilt.

### Adding a module

Create the folder with the files above, add its version lines to `settings.env`, then run
`make sandbox/down && make sandbox/e2e GATEWAY=<name>` for a gateway or `make sandbox/down && make sandbox/e2e CNI=<name>` for a CNI (`sandbox/e2e` creates the
cluster first, with the same selection). The sandbox `Tiltfile` and the Makefile do not change. A gateway
lists its known gaps in `suite.env`, each with a one-line reason in its README.

## Certificates

A self-signed ClusterIssuer creates the sandbox CA (Secret `sandbox-ca` in `cert-manager`, ten years), a CA ClusterIssuer
signs one Certificate per Gateway listener in `system`, under the Secret name the Gateway references. The suite reads
the `sandbox-ca` Secret (the API returns every key of a Secret) and uses only its `ca.crt`. `certs-ready` waits for the CA issuer and all Certificates and names the stuck
object on failure. A deployment would create the same Secrets through cert-manager's Gateway API support and ACME, which cannot
run on kind.

## Ingress modes

`INGRESS_MODE` picks the host path; both modes run on the same cluster.

| | `nodeport` (default) | `cilium-l2` (opt-in) |
| --- | --- | --- |
| URL | `https://<name>.127.0.0.1.nip.io:8443` | `https://<name>.127.0.0.1.nip.io` (port 443, or 19443) |
| Host path | host 8443 to worker 1 NodePort 30443 to any Kong pod (`Cluster`) | host 443 to the Envoy forwarder on the sandbox network, to the LB IP, to the Kong pod on the lease holder (`Local`) |
| Kong rolling restart | no outage expected | about 5 s outage at the lease move, 2 to 7 lost requests of about 165 |
| Spreading over replicas | yes | no: one serving pod, the other is a standby |
| Client IP at the backend | node address | forwarder address (never the Mac's) |
| Startup and restarts | nothing extra | forwarder under 1 s; the one `make test/e2e` starts has `--restart unless-stopped`, the one Tilt runs ends with Tilt |
| Linux and CI | same | with `FORWARDER=off` the host dials the LB IP directly (see below); the default keeps the forwarder |

These facts were measured on macOS Docker Desktop (arm64, one control-plane and two workers, Kong with two replicas).

`nodeport` uses `externalTrafficPolicy: Cluster` (base values: `Local`): the host port reaches worker 1 only, so `Local` would cut
traffic while the pod there restarts. `cilium-l2` keeps `Local`.

In `cilium-l2` mode Cilium announces `LB_IP` on the sandbox network and one Envoy container, `gateway-sandbox-fwd`,
forwards the host ports `FORWARDER_HTTP_PORT` and `FORWARDER_HTTPS_PORT` (80 and 443, bound to 127.0.0.1 only, like the
kind port mappings) to it, because Docker Desktop's VM network is not routable from the Mac. The forwarder is a Tilt
resource while Tilt runs; `make test/e2e` reuses a running forwarder or starts the same container itself (`make sandbox/forwarder/up`,
`make sandbox/forwarder/down`). `make sandbox/doctor` checks that ports 80 and 443 are free or held by the
forwarder; otherwise it prints `FORWARDER_HTTP_PORT=19480 FORWARDER_HTTPS_PORT=19443` to export. `LB_IP` must lie inside
`DOCKER_SUBNET`, outside the node addresses, and appear in `forwarder/envoy.yaml`; the Tiltfile fails at load when it does
not. If `172.30.0.0/16` clashes with a VPN, change `DOCKER_SUBNET`, `LB_IP` and `envoy.yaml` together.

`FORWARDER=off` (Linux only) skips the forwarder: the host routes the sandbox subnet through its Docker bridge, so it dials
`LB_IP:443` directly. Tilt's readiness checks connect to `LB_IP`, and `make test/e2e` exports `GATEWAY_ADDR=<LB_IP>:443`, so the
suite resolves nothing. The end-to-end workflow runs `cilium-l2` this way; it has not been run on a developer machine. On macOS
keep the default `FORWARDER=on`, because Docker Desktop's network is not reachable from the host.

### After a Docker Desktop restart

A Docker Desktop restart stops every container. kind nodes have restart policy `on-failure`, so they may stay down; the
forwarder of `make test/e2e` (`--restart unless-stopped`) comes back on its own.

1. `docker ps -a --filter name=gateway-sandbox` lists the three nodes (and the forwarder in `cilium-l2` mode); start any
   that is `Exited` with `docker start`.
2. `kubectl --kubeconfig .tools/kubeconfig get nodes` shows all nodes Ready within a few minutes.
3. `make sandbox/e2e` finishes green without recreating the cluster; if not, `make sandbox/down && make sandbox/cluster && make sandbox/e2e`.
4. In `cilium-l2` mode with `FORWARDER=on`, the forwarder Tilt ran during `make sandbox/e2e` ended with it: start the persistent
   one with `make sandbox/forwarder/up` (same `INGRESS_MODE` and forwarder ports). Then the curl to `https://docs.<NIP_DOMAIN>/`
   answers 301 again.

## Apps

`apps/Tiltfile` builds the image `mock-services` from `test/mock-services/` (Tilt loads it into kind) and installs, in
this order: the mock services (`mock-services.yaml`, `idp-route.yaml`), then four releases of the real application charts
`backend-service` and `web-app` from the Unique GHCR chart registry (`BACKEND_SERVICE_CHART_VERSION`,
`WEB_APP_CHART_VERSION`), then `apps-ready`.

| Resource | What | Where |
| --- | --- | --- |
| `zitadel` | identity provider mock service on the Service name the JWT plugin calls; one replica (its signing key is generated at start) | `system`, worker 1 |
| `node-app-repository` | app-repository mock service (API keys), 2 replicas | `apps` |
| `redis-replication-master` | Redis 8 for the WebSocket tickets, password from the dummy Secret | `cache`, worker 1 |
| `sandbox-echo` | `backend-service`: default JWT route with block list, versioned (API key), scoped and probe routes, Cilium network policy that admits only the gateway pods | `gateway.<NIP_DOMAIN>/sandbox-echo`, 2 replicas |
| `sandbox-echo-v2` | `backend-service`: probe route and an extra route on `/public/sandbox-echo` selected by `x-api-version: 2026-03-01` | 1 replica |
| `sandbox-stream` | `backend-service`: default JWT route with a one-hour read timeout, probe route | 2 replicas |
| `sandbox-web` | `web-app` on `next.<NIP_DOMAIN>`: no auth, `unique-strip-upgrade`, root redirect to `/sandbox-web` | 2 replicas |
| `apps-ready` | curl with retries to the probe routes, the IdP key set and the web app, through the host port | |

Placement. The identity provider and Redis are pinned to worker 1 (the node the node-level tests never touch): a
restarted identity provider would invalidate every token, and a restarted Redis would drop tickets. Every other
Deployment has two replicas (except `sandbox-echo-v2`), spread over the workers, so a request through a gateway pod on
one worker can reach a backend on another (T-34) and a drained worker holds one replica of each backend (T-38). The
app repository mock service has a required topology spread on the hostname (`DoNotSchedule`, cordoned nodes left out) and a
PodDisruptionBudget. The backend charts take only an affinity: a preferred anti-affinity on the hostname that counts
the pods of the current revision only (`matchLabelKeys: [pod-template-hash]`); counting the old pods let a rollout put
both replicas on one worker, and a drain of that worker then took every replica. Nothing moves pods back after a drain:
the node-level tests check the spread before the drain (T-38) and restart a backend whose Ready pods sit on one worker
when they restore the cluster (and on their first run). With `WORKER_NODES=1` all replicas share the worker.

## Hostnames: nip.io

`<name>.127.0.0.1.nip.io` resolves to loopback without root or `/etc/hosts` lines. nip.io is external DNS: it needs internet
DNS, and corporate DNS or router DNS-rebind protection can block answers that point at 127.0.0.1. The suite then dials
`GATEWAY_FALLBACK_ADDR` (127.0.0.1 and the mode's port) with the requested Host header and TLS server name and logs the path
it used. A browser needs `/etc/hosts` lines (root) or another resolver in that case.

## Requirements

Docker with at least 12 GB of memory for the default topology (three nodes, Cilium on each, two Kong replicas); smaller
machines use `WORKER_NODES=1 GATEWAY_REPLICAS=1`, which skips the node-level tests. Tools: `docker`, `python3` (used by
Tilt's Helm extension), `go`, `curl`, `git`, `shasum`; `make sandbox/doctor` names a missing one. `kind`, `tilt`, `helm` and the
Kubernetes CLI are not installed by hand: `make tools/install` downloads the versions pinned in `tools.env` into `.tools/bin`,
each checked against the checksum its project publishes, and every target that needs them runs it first (a no-op while
the pins are unchanged). The make recipes and Tilt use them from there; a make target cannot change your own shell, so run
`eval "$(make -s tools/env)"` (bash and zsh) to use the same versions there. macOS and Linux on amd64 and arm64 only.

## Make targets

The targets of the sandbox are in `make/sandbox.mk`; `make help` lists every target of the repository.

| Target | Does |
| --- | --- |
| `make sandbox/doctor` | checks the tools, installs the pinned ones and prints their versions (and checks the forwarder ports in `cilium-l2` mode) |
| `make tools/install` | kind, Tilt, Helm and kubectl at the versions of `tools.env` in `.tools/bin`, checksum-verified; a no-op while the pins are unchanged |
| `make tools/env` | prints only `export PATH="<repo>/.tools/bin:$PATH"` for `eval "$(make -s tools/env)"` |
| `make sandbox/cluster` | Docker network, kind cluster (a no-op when it exists), kube config in `.tools/` (restored when deleted) |
| `make sandbox/up` | `sandbox/cluster`, then `tilt up` on `SANDBOX_TILT_PORT` |
| `make sandbox/e2e` | `sandbox/cluster`, then `tilt ci` with `CI_TIMEOUT` (20m, 50m for `E2E_DEPTH=full`); exits non-zero on the first failed resource |
| `make test/e2e` | the full suite as plain `go test` against the running sandbox: everything except the node-level tests, then `./nodelevel/` on its own (they restart, kill and drain pods); `GO_TEST_FLAGS=-short` for the short run |
| `make sandbox/restore` | after a killed node-level run: uncordons every worker and waits until every Deployment is Available |
| `make sandbox/down` | `tilt down`, the forwarder, the cluster and the Docker network |

## CI

The workflows run the same Make targets as a developer, on `ubuntu-latest`, with kind, Tilt, Helm and kubectl from
`make tools/install` at the versions in `tools.env` (`.github/actions/sandbox-tools`). The workflows cache what costs time to
fetch, each keyed on what it was built from: `.tools/bin` on the runner platform and `tools.env`, the Python venv on the
pinned Python tool versions and the runner's Python, the Trivy database per day, and the Go module and build caches on
the `go.sum` files of the job (`actions/setup-go`). Caches are restored only in jobs that read the repository and nothing
more; the image publishing job uses none.

| Workflow | When | Runs |
| --- | --- | --- |
| `Sandbox · E2E` | pull requests (see the labels below), the merge queue and on demand | per leg: `make sandbox/doctor sandbox/cluster`, `make sandbox/e2e E2E_DEPTH=off`, `make test/e2e` (with `GO_TEST_FLAGS=-short` for the short suite); the aggregate job `Sandbox e2e` reports the result |
| `Sandbox · Static checks` | pull requests touching manifests, charts, workflows or `dev/tools/` | `make image/multiarch static/helm static/kubeconform static/kube-linter static/yaml static/workflows policy/renovate` |

The other workflows (Go, image, repository policy, pinned actions, title check) and the target behind every quality bar are
in [docs/reference/checks.md](../../docs/reference/checks.md).

`Sandbox · E2E` has two independent axes. The suite is `short` (everything except the node-level tests) or `full` (also
the node-level tests, which restart, kill and drain pods and take about 3 minutes on their own). The setups are `default`
(`nodeport`, 2 workers) or `all` (`nodeport` and `cilium-l2` with `FORWARDER=off`, each with 1 and 2 workers). A leg is named
`Sandbox e2e · <ingress mode> · workers <n>`; the suite is not part of the name.

| Run | Suite | Setups |
| --- | --- | --- |
| pull request, no label | short | default |
| pull request with label `e2e/tests-full` | full | default |
| pull request with label `e2e/setups-all` | short | all |
| pull request with both labels | full | all |
| merge queue | full | all |
| manual run (`gh workflow run sandbox-e2e.yaml -f tests=full -f setups=all`) | input `tests` (`full` or `short`) | input `setups` (`all` or `default`) |

A pull request or merge group starts clusters only when a path that the sandbox depends on changed (`E2E_PATHS` in
`make/sandbox.mk`; `make sandbox/e2e-changed BASE=origin/main` prints `true` or `false`) or, on a pull request, when one of the labels is
set. Otherwise the plan job reports that no cluster was needed. The `Sandbox e2e` check is green in both cases, so a
required check never stays pending. The labels survive pushes: every push to a labelled pull request runs what its labels
ask for, and a label change replaces the running check. The workflow reads no secrets and must keep it that way, because a
merge group runs in the context of the base repository.

A failed end-to-end run uploads the Tilt and suite logs plus nodes, pods, events and the logs of every pod that is not
ready (`.github/actions/sandbox-diagnostics`); `make sandbox/down` always runs. The full suite took about 6 minutes locally
(macOS, 2 workers).

`make static` runs the static checks locally: `make image/multiarch` (every image pinned by digest is a multi-platform index), `helm lint` on the charts, `kubeconform` (strict, schemas of the
`KIND_NODE_IMAGE` Kubernetes version plus the CRD catalog pinned by `CRDS_CATALOG_REF`) on the rendered manifests,
`kube-linter` (`.kube-linter.yaml`, per-object exclusions as `ignore-check.kube-linter.io/<check>` annotations with a
reason), `yamllint` (`.yamllint.yaml`) and `actionlint` on the workflows. The rendered manifests land in
`.tools/static/`.
