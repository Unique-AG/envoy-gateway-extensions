# Gateway sandbox

A kind cluster for testing a gateway black-box: a CNI, the Gateway API CRDs, cert-manager with a sandbox CA, a gateway
configuration modelled on a typical production setup, then the workloads and the e2e tests. The Makefile only creates
and deletes the cluster and calls Tilt; everything inside the cluster is declared in Tiltfiles as real
`helm upgrade --install --wait` releases, in one strict chain:

```text
make sandbox/cluster   Docker network + kind cluster (nodes stay NotReady until the CNI is installed)
tilt: cni (cilium) -> platform (gateway-api-crds -> sandbox-namespaces -> cert-manager -> sandbox-certs -> certs-ready)
      -> gateway (kong-plugins -> kong-env -> kong -> kong-config -> (forwarder) -> kong-ready) -> workloads -> e2e
```

Every stage starts only after the previous gate holds, so a green `make sandbox/e2e` means the whole chain works.

## Layout

| Path | Content |
| --- | --- |
| `Tiltfile` | reads the settings and composes the stages; nothing else |
| `lib/` | the [function library](#function-library) of the stages and modules, the settings, guards, platform, forwarder and e2e stage |
| `config/` | `settings.env` (every switch and version) and `tools.env` (the pinned CLIs) |
| `platform/` | what every gateway needs: the kind config chart, the base chart (namespaces, dummy Secrets, certificates), the forwarder ([README](platform/README.md)) |
| `cni/<name>/` | a CNI module, selected by `CNI` ([cilium](cni/cilium/README.md)) |
| `gateways/<name>/` | a gateway module, selected by `GATEWAY` ([kong](gateways/kong/README.md)) |
| `workloads/` | the mock services chart and the backend releases every gateway is tested with ([README](workloads/README.md)) |

## Running it

Docker with at least 12 GB of memory for the default topology (three nodes, two gateway replicas); smaller machines use
`WORKER_NODES=1 GATEWAY_REPLICAS=1`, which skips the node-level tests. Tools: `docker`, `python3` (used by Tilt's Helm
extension), `go`, `curl`, `git`, `shasum`; `make sandbox/doctor` names a missing one. `kind`, `tilt`, `helm` and `kubectl`
come from `make tools/install`, which downloads the versions of `config/tools.env` into `.tools/bin`, each checked against
the checksum its project publishes; every target that needs them runs it first. `eval "$(make -s tools/env)"` puts them
on your own `PATH`. macOS and Linux on amd64 and arm64 only.

| Target | Does |
| --- | --- |
| `make sandbox/doctor` | checks the tools, installs the pinned ones and prints their versions (and checks the forwarder ports in `cilium-l2` mode) |
| `make sandbox/cluster` | Docker network, kind cluster (a no-op when it exists), kube config in `.tools/` (restored when deleted) |
| `make sandbox/up` | `sandbox/cluster`, then `tilt up` on `SANDBOX_TILT_PORT` |
| `make sandbox/e2e` | `sandbox/cluster`, then `tilt ci` with `CI_TIMEOUT` (20m, 50m for `E2E_DEPTH=full`); exits non-zero on the first failed resource |
| `make test/e2e` | the suite as plain `go test` against the running sandbox, the node-level package last and on its own (what Tilt's `e2e` resource runs); `GO_TEST_FLAGS=-short` for the short run |
| `make sandbox/restore` | after a killed node-level run: uncordons every worker and waits until every Deployment is Available |
| `make sandbox/down` | `tilt down`, the forwarder, the cluster and the Docker network |

`make sandbox/e2e` prints everything Tilt logs (about 1000 lines on a green run), so a failure shows the failing
resource's own output. `TILT_CI_FLAGS="--log-source build"` shortens it to about 300 lines but drops the error text of a
failing local resource; add `--output-snapshot-on-exit snapshot.json` to keep the timestamps of every stage.

## Variables and precedence

`config/settings.env` holds every switch and version. The Makefile includes and exports it; the `Tiltfile` reads it and
passes it to every stage as `cfg`. No module hard-codes a version, cluster name or port. Highest wins:

1. A Tilt flag, for the switches only: `tilt up -- --gateway=kong`, or `tilt args -- --gateway=...` on a running session
   (`--cni`, `--gateway`, `--depth`).
2. A Make variable or an environment variable: `make sandbox/up GATEWAY=kong`, `make sandbox/cluster WORKER_NODES=1`,
   `make sandbox/up GATEWAY_REPLICAS=1`, `make sandbox/up INGRESS_MODE=cilium-l2`.
3. The default in `config/settings.env`.

| Knob | Default | Takes effect |
| --- | --- | --- |
| `CNI`, `GATEWAY` | `cilium`, `kong` | the module folders `cni/$CNI` and `gateways/$GATEWAY`; `CNI` at `make sandbox/cluster` only |
| `E2E_DEPTH` | `short` | `short` skips the long tests (T-10, T-16 to T-18, T-36 to T-38), `full` adds them, among them the disruptive node-level tests, `off` stops after the workloads |
| `WORKER_NODES` | `2` (1 to 4) | at `make sandbox/cluster` only |
| `GATEWAY_REPLICAS` | `2`, capped at `WORKER_NODES` | on the next `make sandbox/up` |
| `INGRESS_MODE` | `nodeport` | on the next `make sandbox/up`, see [Ingress modes](#ingress-modes) |
| `FORWARDER` | `on` | `off` (Linux only) dials the LB IP directly in `cilium-l2` mode |

Cluster-shape keys (`CNI`, `SANDBOX_CLUSTER`, `KIND_NODE_IMAGE`, `WORKER_NODES`, `DOCKER_NETWORK`, `DOCKER_SUBNET`, the
host ports) take effect at `make sandbox/cluster` only; changing them needs `make sandbox/down` first. The `Tiltfile`
reads the shape from the node labels and fails with "cluster has N workers and CNI X, run make sandbox/down first" when
they differ. The domain is fixed: the Kong configuration names `127.0.0.1.nip.io`, so `make` and the `Tiltfile` refuse
another `NIP_DOMAIN` (the local charts take it as their `domain` value).

## Topology

One control-plane and `WORKER_NODES` workers on the Docker network `DOCKER_NETWORK` (`DOCKER_SUBNET`), never on kind's
shared network.

| Node | Labels | Runs |
| --- | --- | --- |
| control-plane | `sandbox.unique.test/cni` | API server, CNI agent; keeps its NoSchedule taint, no workloads |
| worker 1 | `sandbox.unique.test/ingress=true`, `.../pool=gateway` | host port mappings (8443 and 18100), one gateway replica; never disrupted |
| worker 2 | `.../pool=apps` | second gateway replica, backend and mock services |
| worker 3, 4 | pool alternates `gateway`, `apps` | more replicas or apps |

The host port mappings bind to 127.0.0.1 on worker 1 only. Gateway replicas run one per worker; apps prefer
`pool=apps`, so with two workers a request crosses nodes.

## Ingress modes

`INGRESS_MODE` picks the host path; both modes run on the same cluster.

| | `nodeport` (default) | `cilium-l2` (opt-in) |
| --- | --- | --- |
| URL | `https://<name>.127.0.0.1.nip.io:8443` | `https://<name>.127.0.0.1.nip.io` (port 443, or 19443) |
| Host path | host 8443 to worker 1 NodePort 30443 to any gateway pod (`Cluster`) | host 443 to the Envoy forwarder on the sandbox network, to the LB IP, to the gateway pod on the lease holder (`Local`) |
| Gateway rolling restart | no outage expected | about 5 s outage at the lease move, 2 to 7 lost requests of about 165 |
| Spreading over replicas | yes | no: one serving pod, the other is a standby |
| Client IP at the backend | node address | forwarder address (never the Mac's) |
| Linux and CI | same | with `FORWARDER=off` the host dials the LB IP directly; the default keeps the forwarder |

These facts were measured on macOS Docker Desktop (arm64, one control-plane and two workers, Kong with two replicas).
`nodeport` uses `externalTrafficPolicy: Cluster`: the host port reaches worker 1 only, so `Local` would cut traffic while
the pod there restarts. `cilium-l2` keeps `Local`. The forwarder, its ports and the restart of a stopped sandbox are in
[platform/README.md](platform/README.md#forwarder).

## Module contract

The `Tiltfile` loads `cni/$CNI/Tiltfile` and `gateways/$GATEWAY/Tiltfile` with `load_dynamic`; an unknown name fails
with the list of existing folders (`make` checks it before it creates anything). A module is self-contained, and every
module folder has the same shape:

| File | CNI | Gateway |
| --- | --- | --- |
| `Tiltfile` | `setup(cfg)` returns the name of its ready resource | `setup(cfg, deps)` returns the name of its ready resource; every resource waits for `deps` |
| `e2e.env` | the e2e keys it adds, for example `E2E_CAPABILITIES` | `E2E_KNOWN_FINDINGS` (each with its reason), `E2E_CAPABILITIES`, `GATEWAY_WORKLOAD`, `GATEWAY_POD_SELECTOR`, optional `GATEWAY_METRICS_PATH` |
| `README.md` | what it installs, measured facts | its resources, the deviations from a production setup, the known findings |
| values and manifests | `values.yaml`; optional `kind-networking.yaml`, a values file of the kind chart with only a `networking:` block | its values and manifests, for example `base/` and `overlays/kind/` |
| Ready means | the last release of the CNI is deployed with its pods ready: pods can network (the `cilium-l2` release applies the LB IP pool and policy and does not wait for them) | Gateway `sandbox-gateway` in `system` is Programmed and answers HTTPS on the mode's host port, checked by a curl resource with retries |

The `Tiltfile` expects nothing else by name: the ready resource a module returns is the only resource the next stage
waits for. Module resources carry the label `cni` or `gateway` and must not reuse the names of the platform
(`gateway-api-crds`, `sandbox-namespaces`, `cert-manager`, `sandbox-certs`, `certs-ready`, `forwarder`), the workloads
or `e2e`. `setup` fails for an ingress mode the module does not support. A gateway module uses the Gateway API CRDs of
the platform (never its own) and the listener Secrets of `platform/base/` in `system`; per mode it serves `nodeport` as
NodePort 30443 with `externalTrafficPolicy: Cluster` and `cilium-l2` as `type: LoadBalancer` pinned to `cfg.lb_ip`
(annotation `lbipam.cilium.io/ips`) with `externalTrafficPolicy: Local`, optionally metrics on NodePort 30100, and runs
`gateway_replicas` proxy pods on workers only, one per worker. Every module gets `cfg`, a struct built once by
`lib/config.star`:

| Attribute | Content |
| --- | --- |
| `settings`, `pin(KEY)` | all of `config/settings.env` after overrides; `pin` returns one value and fails for an unknown key |
| `module_dir`, `module` | the module's folder relative to `dev/sandbox/` (Tilt resolves every relative path against `dev/sandbox/`, also inside `setup`; the library prefixes `module_dir`) and its name |
| `repo` | the repository root relative to `dev/sandbox/` |
| `cluster`, `context` | cluster name and kube context |
| `domain` | `NIP_DOMAIN` |
| `ingress_mode`, `lb_ip`, `host_port` | the mode, the announced address, the host port of the mode |
| `host_ip` | the address the host dials: `127.0.0.1`, or `lb_ip` in `cilium-l2` mode with `FORWARDER=off` |
| `worker_nodes`, `gateway_replicas` | counts |
| `helm_flags` | `--wait`, `--timeout=5m`, `--create-namespace`: every `helm_resource` uses them |
| `host_path` | function: `cfg.host_path(deps)` returns the resources a readiness check must wait for (adds the forwarder in `cilium-l2` mode unless `FORWARDER=off`) |

The e2e tests get `GATEWAY_DOMAIN`, `GATEWAY_PORT`, `GATEWAY_FALLBACK_ADDR`, `E2E_INGRESS_MODE`, `GATEWAY_CA_SECRET`,
`E2E_KUBE_CONTEXT` and `GATEWAY_METRICS_URL`, merged with both modules' `e2e.env` (comma lists are joined, other keys:
the gateway wins). `make/test.mk` computes them once: Tilt's `e2e` resource runs `make test/e2e`, so the tests run
identically inside and outside Tilt, the node-level package on its own after the others. The resource fails when a
module has no `e2e.env`.

### Adding a module

Copy an existing module folder (`cp -R gateways/kong gateways/<name>` or `cni/cilium cni/<name>`), replace its values,
manifests and `README.md`, declare its releases in `setup` with the [function library](#function-library), add its
version lines to `config/settings.env` (each with a `# renovate:` comment), then run
`make sandbox/down && make sandbox/e2e GATEWAY=<name>` (or `CNI=<name>`; `sandbox/e2e` creates the cluster with the same
selection). The `Tiltfile` and the Makefile do not change. A gateway lists its known gaps in `e2e.env`, each with a
one-line reason in its README.

## Function library

`lib/sandbox.star` holds what every stage and module declares its resources with; its header and each function's
docstring state the contract. `release()`, `manifests()` and `ready_http()` each describe one resource and register
nothing; `stage(cfg, label, resources, deps)` registers them in order with one label, every path relative to
`cfg.module_dir` and every release with `cfg.helm_flags`. A resource without `after=` waits for the one declared before
it, the first for `deps`, so a list reads as the install order.

| Function | Declares |
| --- | --- |
| `release(name, chart, namespace, version=, values=, set=, set_string=, extra=, deps=, repo=, image=, wait=, when=, after=)` | a Helm release: an `oci://` chart, `name/chart` with `repo=` (adds `helm-repo-<name>`) or a local chart folder; `wait='pods'` or `'none'` for charts without pods; `when=False` drops it |
| `manifests(name, files, namespace=, cluster_kinds=, after=)` | the objects of YAML files as one resource; `namespace` fills in namespaced objects that have none, `cluster_kinds` names the cluster-scoped kinds of the module's own CRDs |
| `ready_http(name, url, after=)` | a curl check with retries of one URL or a list, dialling the host port without DNS |
| `cni_module(cfg, modes, releases)` | a CNI module's `setup`: fails for an unsupported ingress mode, returns the last release |
| `gateway_module(cfg, modes, releases, ready_url, deps)` | a gateway module's `setup`: the releases after `deps`, then `<module>-ready` through `cfg.host_path`, which it returns |
| `capped_replicas(cfg)`, `sources_checksum(cfg, files, extra=)` | the gateway replicas capped at the workers; a pod-template checksum that rolls pods when their ConfigMaps change |

`backend_service()`, the release of an application chart, lives in `workloads/Tiltfile`, the only stage that uses it. The
other files of `lib/` hold the composition steps of the `Tiltfile`: `config.star` (settings, `cfg`), `guards.star`,
`modules.star`, `platform.star`, `forwarder.star` and `e2e.star`. A module that does not fit the library may call
`helm_resource` directly, with `cfg.helm_flags`.

## CI

The workflows run the same make targets as a developer, on `ubuntu-latest`, with the CLIs from `make tools/install`
(`.github/actions/sandbox-tools`). They cache what costs time to fetch, each keyed on what it was built from:
`.tools/bin` on the runner platform and `config/tools.env`, the Python venv on the pinned tool versions, the Trivy
database per day, and the Go caches on the `go.sum` files of the job. Caches are restored only in jobs that read the
repository and nothing more; the image publishing job uses none.

| Workflow | When | Runs |
| --- | --- | --- |
| `Sandbox · E2E` | pull requests (see the labels below), the merge queue and on demand | per leg: `make sandbox/doctor sandbox/cluster`, `make sandbox/e2e E2E_DEPTH=off`, `make test/e2e` (with `GO_TEST_FLAGS=-short` for the short suite); the aggregate job `Sandbox e2e` reports the result |
| `Sandbox · Static checks` | pull requests touching manifests, charts, workflows or `dev/tools/` | `make image/multiarch static/helm static/kubeconform static/kube-linter static/yaml static/workflows policy/renovate` |

The other workflows and the target behind every quality bar are in [docs/reference/checks.md](../../docs/reference/checks.md).

`Sandbox · E2E` has two independent axes. The suite is `short` (skips the long tests T-10, T-16 to T-18 and T-36 to T-38) or
`full` (adds them, among them the node-level tests that restart, kill and drain pods). The setups are `default` (`nodeport`, 2 workers) or `all`
(`nodeport` and `cilium-l2` with `FORWARDER=off`, each with 1 and 2 workers). A leg is named
`Sandbox e2e · <ingress mode> · workers <n>`; the suite is not part of the name.

| Run | Suite | Setups |
| --- | --- | --- |
| pull request, no label | short | default |
| pull request with label `e2e/tests-full` | full | default |
| pull request with label `e2e/setups-all` | short | all |
| pull request with both labels | full | all |
| merge queue | full | all |
| manual run (`gh workflow run sandbox-e2e.yaml -f tests=full -f setups=all`) | input `tests` (`full` or `short`) | input `setups` (`all` or `default`) |

A pull request or merge group starts clusters only when a path the sandbox depends on changed (`E2E_PATHS` in
`make/sandbox.mk`; `make sandbox/e2e-changed BASE=origin/main` prints `true` or `false`) or, on a pull request, when one
of the labels is set. Otherwise the plan job reports that no cluster was needed; the `Sandbox e2e` check is green in both
cases, so a required check never stays pending. The labels survive pushes, and a label change replaces the running
check. The workflow reads no secrets and must keep it that way, because a merge group runs in the context of the base
repository. A failed run uploads the Tilt and suite logs plus nodes, pods, events and the logs of every pod that is not
ready (`.github/actions/sandbox-diagnostics`); `make sandbox/down` always runs.

`make static` runs the static checks locally: image pins (`make image/multiarch`), `helm lint` on the local charts, `helm template` of the local and the upstream charts (Cilium, Kong in both ingress
modes, kong-plugins and the app charts; the Tilt-computed values are left out),
`kubeconform` (strict, schemas of the `KIND_NODE_IMAGE` Kubernetes version plus the CRD catalog pinned by
`CRDS_CATALOG_REF`) and `kube-linter` (`.kube-linter.yaml`, per-object exclusions as annotations with a reason) on the
rendered manifests in `.tools/static/` (the web-app render is not schema-checked), `yamllint` and `actionlint`.
