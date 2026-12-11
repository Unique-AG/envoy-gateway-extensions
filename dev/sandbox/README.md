# Gateway sandbox

A kind cluster for testing a gateway black-box: a CNI, the Gateway API CRDs, cert-manager with a sandbox CA, a gateway
configuration modelled on a typical production setup, an identity provider, then the workloads and the e2e tests. The Makefile only creates
and deletes the cluster and calls Tilt; everything inside the cluster is declared in Tiltfiles as real
`helm upgrade --install --wait` releases, in one strict chain:

```text
make sandbox/cluster   Docker network + kind cluster (nodes stay NotReady until the CNI is installed)
tilt: cni module -> platform -> gateway module -> idp module -> workloads -> e2e
```

Every stage starts only after the previous gate holds, so a green `make sandbox/start` means the whole chain works.

## Layout

| Path | Content |
| --- | --- |
| `Tiltfile` | reads the settings and composes the stages; nothing else |
| `lib/` | the [function library](#function-library) that stages and modules are written with, and the composition steps of the `Tiltfile` |
| `config/` | `settings.env` (every switch and version) and `tools.env` (the pinned CLIs) |
| `platform/` | what every gateway needs ([README](platform/README.md)) and the platform stage, with the cilium-l2 forwarder and the in-cluster DNS of the sandbox names |
| `e2e/` | the e2e stage |
| `cni/<name>/` | a CNI module, selected by `CNI`, with its own README |
| `gateways/<name>/` | a gateway module, selected by `GATEWAY`, with its own README |
| `idps/<name>/` | an identity provider module, selected by `IDP`, with its own README |
| `workloads/` | the mock services chart and the backend releases every gateway is tested with, whatever the identity provider ([README](workloads/README.md)) |

## Running it

Docker with at least 12 GB of memory for the default topology; smaller machines use
`WORKER_NODES=1 GATEWAY_REPLICAS=1`, which skips the node-level tests. A few host tools (`python3` is used by Tilt's
Helm extension); `make sandbox/doctor` names a missing one. The sandbox CLIs come from `make tools/install`, which
downloads the versions of `config/tools.env` into `.tools/bin`, each checked against the checksum its project
publishes; every target that needs them runs it first. `eval "$(make -s tools/env)"` puts them
on your own `PATH`. macOS and Linux on amd64 and arm64 only.

| Target | Does |
| --- | --- |
| `make sandbox/doctor` | checks the tools, installs the pinned ones and prints their versions (and checks the forwarder ports in `cilium-l2` mode) |
| `make sandbox/cluster` | Docker network, kind cluster (a no-op when it exists), kube config in `.tools/` (restored when deleted) |
| `make sandbox/up` | `sandbox/cluster`, then `tilt up` on `SANDBOX_TILT_PORT`, always without the e2e stage (`make test/e2e` runs the tests) |
| `make sandbox/start` | `sandbox/cluster`, then `tilt ci` with `START_TIMEOUT`, always without the e2e stage; exits non-zero on the first failed resource |
| `make sandbox/e2e` | `sandbox/cluster`, then `tilt ci` with `CI_TIMEOUT` and the e2e stage per `E2E_DEPTH`; exits non-zero on the first failed resource |
| `make test/e2e` | the suite as plain `go test` against the running sandbox, the node-level package last and on its own (what Tilt's `e2e` resource runs); `GO_TEST_FLAGS=-short` for the short run |
| `make sandbox/idp-token` | with `IDP=zitadel`: prints a real access token of a machine user (`IDP_USER`, default `sandbox-user-1`) on stdout, for `curl -H "Authorization: Bearer $(make -s sandbox/idp-token)"`; it reads the generated credentials from the cluster and verifies the gateway against the sandbox CA |
| `make sandbox/ca` | writes the public certificate of the sandbox CA to `CA_FILE` (`.tools/sandbox-ca.crt`); only for whoever wants to import it, see [the Zitadel module](idps/zitadel/README.md#browser-walkthrough) for why that is not the default |
| `make sandbox/restore` | after a killed node-level run: uncordons every worker and waits until every Deployment is Available |
| `make sandbox/down` | `tilt down`, the forwarder, the cluster and the Docker network |

`make sandbox/start` and `make sandbox/e2e` print everything Tilt logs (about 1000 lines on a green run), so a failure shows the failing
resource's own output. `TILT_CI_FLAGS="--log-source build"` shortens it to about 300 lines but drops the error text of a
failing local resource; add `--output-snapshot-on-exit snapshot.json` to keep the timestamps of every stage.

## Variables and precedence

`config/settings.env` holds every switch, chart version, tool pin, and port or name the whole sandbox shares. The Makefile
includes and exports it; the `Tiltfile` reads it and passes it to every stage as `cfg`. No module hard-codes one of them;
an image is pinned once, where it is used. Highest wins:

1. A Tilt flag, for the switches only: `tilt up -- --gateway=kong`, or `tilt args -- --gateway=...` on a running session
   (`--cni`, `--idp`, `--gateway`, `--depth`).
2. A Make variable or an environment variable: `make sandbox/up GATEWAY=kong`, `make sandbox/cluster WORKER_NODES=1`,
   `make sandbox/up GATEWAY_REPLICAS=1`, `make sandbox/up INGRESS_MODE=cilium-l2`.
3. The default in `config/settings.env`.

The defaults are in `config/settings.env`.

| Knob | Takes effect |
| --- | --- |
| `CNI`, `IDP`, `GATEWAY` | the module folders `cni/$CNI`, `idps/$IDP` and `gateways/$GATEWAY`; `CNI` at `make sandbox/cluster` only |
| `E2E_DEPTH` | `short` skips the long tests (those that skip under `-short`), `full` adds them, among them the disruptive node-level tests, `off` stops after the workloads; applies to `make sandbox/e2e` only, `make sandbox/up` and `make sandbox/start` never run the tests (`tilt args -- --depth=short` on the running session adds them) |
| `WORKER_NODES` | 1 to 4, at `make sandbox/cluster` only |
| `GATEWAY_REPLICAS` | capped at `WORKER_NODES`, on the next `make sandbox/up` |
| `INGRESS_MODE` | on the next `make sandbox/up`, see [Ingress modes](#ingress-modes) |
| `FORWARDER` | `off` (Linux only) dials the LB IP directly in `cilium-l2` mode |
| `SANDBOX_NODE_PORT`, `SANDBOX_METRICS_NODE_PORT` | the NodePorts of the HTTPS and metrics host ports on worker 1; the kind config and the `nodeport` mode of the gateway module both read them, at `make sandbox/cluster` only |
| `SANDBOX_HOST_SERVICES`, `SANDBOX_HOST_WEB`, `SANDBOX_HOST_IDP`, `SANDBOX_HOST_DOCS` | the label of each test host under `SANDBOX_DOMAIN`; every label must differ |
| `GATEWAY_REF`, `SANDBOX_CA_SECRET` | the Gateway (`<namespace>/<name>`) the routes attach to and the Secret of the sandbox CA, each defined once |
| `CILIUM_CHART_REPO`, `CERT_MANAGER_CHART_REPO`, `KONG_CHART_REPO`, `CHART_REGISTRY` | where each chart comes from, next to its version; `make policy/repo` keeps them in step with the Renovate comment |

Cluster-shape keys (marked in `config/settings.env`) take effect at `make sandbox/cluster` only; changing them needs
`make sandbox/down` first. The `Tiltfile`
reads the shape from the node labels and fails with "cluster has N workers and CNI X, run make sandbox/down first" when
they differ. `SANDBOX_DOMAIN` is the one source of every sandbox host: the library passes it to every local chart as
its `domain` value, and the readiness checks, the in-cluster names and the e2e tests derive their hosts from it. It
takes effect on the next `make sandbox/up`; [Hostnames](platform/README.md#hostnames) covers a name without public DNS.
`make sandbox/values` prints the `sandbox` object (the Gateway, the CA Secret, the hosts, the listeners, the endpoints of
the mock services, the issuer of the identity provider and the origins browsers call from) that Tilt and the static render both pass to every local chart as its `sandbox` value; the gateway
module's `chart/values.yaml` (`gateway.listeners`) is the one list of listeners it reads.

## Topology

One control-plane and `WORKER_NODES` workers on the Docker network `DOCKER_NETWORK` (`DOCKER_SUBNET`), never on kind's
shared network.

| Node | Labels | Runs |
| --- | --- | --- |
| control-plane | `sandbox.unique.test/cni` | API server, CNI agent; keeps its NoSchedule taint, no workloads |
| worker 1 | `sandbox.unique.test/ingress=true`, `.../pool=gateway` | host port mappings, one gateway replica; never disrupted |
| worker 2 | `.../pool=apps` | second gateway replica, backend and mock services |
| worker 3, 4 | pool alternates `gateway`, `apps` | more replicas or apps |

The host port mappings bind to 127.0.0.1 on worker 1 only. Gateway replicas run one per worker; apps prefer
`pool=apps`, so with two workers a request crosses nodes.

## Ingress modes

`INGRESS_MODE` picks the host path; both modes run on the same cluster.

| | `nodeport` (default) | `cilium-l2` (opt-in) |
| --- | --- | --- |
| URL | `https://<name>.<SANDBOX_DOMAIN>:<SANDBOX_HOST_PORT>` | `https://<name>.<SANDBOX_DOMAIN>` on `FORWARDER_HTTPS_PORT` (or `FORWARDER_FALLBACK_HTTPS_PORT`) |
| Host path | `SANDBOX_HOST_PORT` to worker 1 `SANDBOX_NODE_PORT` to any gateway pod (`Cluster`) | the forwarder port to the Envoy forwarder on the sandbox network, to the LB IP, to the gateway pod on the lease holder (`Local`) |
| Gateway rolling restart | no outage expected | about 5 s outage at the lease move, 2 to 7 lost requests of about 165 |
| Spreading over replicas | yes | no: one serving pod, the other is a standby |
| Client IP at the backend | node address | forwarder address (never the Mac's) |
| Linux and CI | same | with `FORWARDER=off` the host dials the LB IP directly; the default keeps the forwarder |

These facts were measured on macOS Docker Desktop (arm64, one control-plane and two workers, Kong with two replicas).
`nodeport` uses `externalTrafficPolicy: Cluster`: the host port reaches worker 1 only, so `Local` would cut traffic while
the pod there restarts. `cilium-l2` keeps `Local`. The forwarder, its ports and the restart of a stopped sandbox are in
[platform/README.md](platform/README.md#forwarder).

## What the sandbox does not model

API-key and user-impersonation checks are not modelled here: the real platform enforces them at its own gateway, so the
sandbox cannot be used to judge them.

## Module contract

The `Tiltfile` loads `cni/$CNI/Tiltfile`, `idps/$IDP/Tiltfile` and `gateways/$GATEWAY/Tiltfile` with `load_dynamic`; an unknown name fails
with the list of existing folders (`make` checks it before it creates anything). A module is self-contained, and every
module folder has the same shape:

| File | CNI | Identity provider | Gateway |
| --- | --- | --- | --- |
| `Tiltfile` | `setup(cfg)` returns the name of its ready resource | `setup(cfg, deps)` returns `idp-ready`; every resource waits for `deps` | `setup(cfg, deps)` returns the name of its ready resource; every resource waits for `deps` |
| `e2e.env` | the e2e keys it adds, for example `E2E_CAPABILITIES` | `GATEWAY_IDP_SERVICE` and `GATEWAY_IDP_HEALTH_PATH`; the capability `mock-idp` in `E2E_CAPABILITIES` says the identity provider mints tokens through an API, bad ones included, and without it `GATEWAY_IDP_CLIENTS_SECRET` names the machine users' client credentials ([token source](../../test/e2e/README.md#token-source)) | `E2E_KNOWN_FINDINGS` (each with its reason), `E2E_CAPABILITIES`, `GATEWAY_WORKLOAD`, `GATEWAY_POD_SELECTOR`, optional `GATEWAY_METRICS_PATH` |
| `README.md` | what it installs, measured facts | what it installs, what it can and cannot do for a test | its resources, the deviations from a production setup, the known findings |
| values and charts | `values.yaml`; optional `kind-networking.yaml`, a values file of the kind chart with only a `networking:` block | `values.yaml`, which `make sandbox/values` reads for the identity provider's endpoint (a `roles` entry with `endpoint: idp`) and `browserSignIn`; its charts | the values files of its upstream charts and a local chart of its own objects, with every host taken from the `sandbox` object (`sandbox.hosts`, built on the `domain` value) |
| Ready means | the last release of the CNI is deployed with its pods ready: pods can network (the `cilium-l2` release applies the LB IP pool and policy and does not wait for them) | the key set of the identity provider answers on `SANDBOX_HOST_IDP` through the sandbox Gateway; the gateway stage has proven the host path already | the Gateway `GATEWAY_REF` is Programmed and answers HTTPS on the mode's host port, checked by a curl resource with retries, and a pod reaches it by a sandbox name ([in-cluster names](platform/README.md#hostnames)) |

The `Tiltfile` expects nothing else by name: the ready resource a module returns is the only resource the next stage
waits for. Module resources carry the label `cni`, `idp` or `gateway` and must not reuse a resource name of the platform, the
workloads or the e2e stage. `setup` fails for an ingress mode the module does not support. The identity provider is a plain Service behind the sandbox Gateway: its issuer (`sandbox.idp.issuer`) is the one the gateway configuration accepts, and with `browserSignIn: true` it and the web origin carry the host port, which the sandbox object lists in `sandbox.browserOrigins` (empty without it). A gateway module uses the Gateway API CRDs of
the platform (never its own) and the listener Secrets of `platform/base/` in `system`; per mode it serves `nodeport` as
NodePort `cfg.node_port` with `externalTrafficPolicy: Cluster` and `cilium-l2` as `type: LoadBalancer` pinned to `cfg.lb_ip`
(annotation `lbipam.cilium.io/ips`) with `externalTrafficPolicy: Local`, optionally metrics on NodePort `cfg.metrics_node_port`, and runs
`gateway_replicas` proxy pods on workers only, one per worker. It names the Service that serves HTTPS on port 443 inside the cluster (`service` of
`gateway_module()`); pods resolve every sandbox name to it. Every module gets `cfg`, a struct built once by
`lib/config.star`:

| Attribute | Content |
| --- | --- |
| `settings`, `pin(KEY)` | all of `config/settings.env` after overrides; `pin` returns one value and fails for an unknown key |
| `module_dir`, `module` | the module's folder relative to `dev/sandbox/` (Tilt resolves every relative path against `dev/sandbox/`, also inside `setup`; the library prefixes `module_dir`) and its name |
| `repo` | the repository root relative to `dev/sandbox/` |
| `cluster`, `context` | cluster name and kube context |
| `domain` | `SANDBOX_DOMAIN`; every local chart also gets it as its `domain` value |
| `ingress_mode`, `lb_ip`, `host_port` | the mode, the announced address, the host port of the mode |
| `host_ip` | the address the host dials: `127.0.0.1`, or `lb_ip` in `cilium-l2` mode with `FORWARDER=off` |
| `worker_nodes`, `gateway_replicas` | counts |
| `helm_flags` | the Helm flags every `helm_resource` uses (waiting, a timeout, namespace creation) |
| `node_port`, `metrics_node_port` | `SANDBOX_NODE_PORT` and `SANDBOX_METRICS_NODE_PORT` as numbers |
| `hosts` | the full name of each test host (`services`, `web`, `idp`, `docs`) under the domain |
| `registry_chart(name)` | the OCI reference of an application chart under `CHART_REGISTRY` |
| `host_path` | function: `cfg.host_path(deps, url)` returns the resources a readiness check must wait for; in `cilium-l2` mode (unless `FORWARDER=off`) it adds the forwarder, which probes `url` |

The e2e tests get the environment that `make/test.mk` derives from the settings, merged with the three modules' `e2e.env`
(comma lists are joined, other keys: the gateway wins). It is computed once: Tilt's `e2e` resource runs `make test/e2e`, so the tests run
identically inside and outside Tilt, the node-level package on its own after the others. The resource fails when a
module has no `e2e.env`.

### Adding a module

Copy an existing module folder (`cp -R gateways/kong gateways/<name>`, `cni/cilium cni/<name>` or `idps/mock idps/<name>`), replace its values,
manifests and `README.md`, declare its releases in `setup` with the [function library](#function-library), add its
version lines to `config/settings.env` (each with a `# renovate:` comment), then run
`make sandbox/down && make sandbox/start GATEWAY=<name>` (`CNI=<name>` or `IDP=<name>`; `sandbox/start` creates the cluster with the same
selection). The `Tiltfile` and the Makefile do not change. A gateway lists its known gaps in `e2e.env`, each with a
one-line reason in its README.

## Function library

`lib/` holds what every stage and module is written with, one file per purpose; each file's header and each function's
docstring state the contract, so this README does not repeat the signatures. `resources.star` has the functions that each
describe one resource and register nothing; `stage.star` has the one that registers a list of them in order with one
label, every path relative to `cfg.module_dir` and every release with `cfg.helm_flags`. A resource without `after=` waits
for the one declared before it, the first for `deps`, so a list reads as the install order. `modules.star` builds the
`setup` of a CNI, identity provider or gateway module on them, `images.star` defines the image the identity provider module and the workloads share, and `derive.star` has the values a module derives before it declares its
releases. What serves one stage only lives in that stage's folder. A module that does not fit the library may call
`helm_resource` directly, with `cfg.helm_flags`.

## CI

The workflows run the same make targets as a developer, with the CLIs from `make tools/install`. They cache what costs
time to fetch, each keyed on what it was built from. Caches are restored only in jobs that read the repository and
nothing more; the image publishing job uses none. The target behind every quality bar is in
[docs/reference/checks.md](../../docs/reference/checks.md).

The end-to-end workflow has two independent axes. The suite is `short` (skips the long tests) or
`full` (adds them, among them the node-level tests that restart, kill and drain pods). The setups are `default` (`make sandbox/default-setup` prints it) or `all`
(`nodeport` and `cilium-l2` with `FORWARDER=off`, each with 1 and 2 workers). The identity provider (`IDP`) follows the
setups: every leg runs the mock, and `all` adds two legs on the real Zitadel, `nodeport` and `cilium-l2` with 2 workers, because
the identity provider touches the ingress mode but not the worker count. A leg is named
`Sandbox e2e · <ingress mode> · workers <n>`, and `Sandbox e2e · <ingress mode> · workers <n> · zitadel` on the Zitadel legs; the suite is not part of the name.

| Run | Suite | Setups |
| --- | --- | --- |
| pull request, no label | short | default |
| pull request with label e2e/tests-full | full | default |
| pull request with label e2e/setups-all | short | all |
| pull request with both labels | full | all |
| merge queue | full | all |
| manual run (`gh workflow run sandbox-e2e.yaml -f tests=full -f setups=all`) | input `tests` (`full` or `short`) | input `setups` (`all` or `default`) |

A pull request that changes the Zitadel module, the code that provisions it, the suite's token source or the workflow adds one Zitadel
leg (`nodeport`, 2 workers) to its default leg (`make sandbox/zitadel-changed BASE=origin/main` prints `true` or `false`), so the module
is tested before the merge queue. The manual input `idp` (`mock` or `zitadel`, default `mock`) picks the identity provider
of the default setup; with `setups=all` the legs above run regardless.

A pull request or merge group starts clusters only when a path the sandbox depends on changed (`E2E_PATHS` in
`make/sandbox.mk`; `make sandbox/e2e-changed BASE=origin/main` prints `true` or `false`) or, on a pull request, when one
of the labels is set. Otherwise the plan job reports that no cluster was needed; the `Sandbox e2e` check is green in both
cases, so a required check never stays pending; its summary names the identity providers that ran. The labels survive pushes, and a label change replaces the running
check. The workflow reads no secrets and must keep it that way, because a merge group runs in the context of the base
repository. A failed run uploads the Tilt and suite logs plus nodes, pods, events and the logs of every pod that is not
ready; `make sandbox/down` always runs.
