# Gateway sandbox

A kind cluster for testing a gateway black-box: a CNI, the Gateway API CRDs, cert-manager with a sandbox CA, a gateway
configuration modelled on a typical production setup, an identity provider, then the workloads and the e2e tests. The Makefile only creates
and deletes the cluster and calls Tilt; everything inside the cluster is declared in Tiltfiles as real
`helm upgrade --install --wait` releases, in one strict chain:

```text
make sandbox/cluster   Docker network + kind cluster (nodes stay NotReady until the CNI is installed)
tilt: cni module -> platform -> [monitoring] -> gateway module -> idp module -> workloads -> e2e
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
| `monitoring/` | the optional [monitoring stage](#monitoring): Prometheus and Grafana, and the readiness check of what a gateway module delivers to them |
| `cni/<name>/` | a CNI module, selected by `CNI`, with its own README |
| `gateways/<name>/` | a gateway module, selected by `GATEWAY`, with its own README |
| `idps/<name>/` | an identity provider module, selected by `IDP`, with its own README |
| `workloads/` | the mock services chart and the backend releases every gateway is tested with, whatever the identity provider ([README](workloads/README.md)) |

## Running it

Docker with at least 12 GB of memory (one control-plane and two workers). A few host tools (`python3` is used by Tilt's
Helm extension); `make sandbox/doctor` names a missing one. The sandbox CLIs come from `make tools/install`, which
downloads the versions of `config/tools.env` into `.tools/bin`, each checked against the checksum its project
publishes; every target that needs them runs it first. `eval "$(make -s tools/env)"` puts them
on your own `PATH`. macOS and Linux on amd64 and arm64 only.

| Target | Does |
| --- | --- |
| `make sandbox/doctor` | checks the tools, installs the pinned ones and prints their versions (and checks the forwarder ports) |
| `make sandbox/cluster` | Docker network, kind cluster (a no-op when it exists), kube config in `.tools/` (restored when deleted) |
| `make sandbox/up` | `sandbox/cluster`, then `tilt up` on `SANDBOX_TILT_PORT`, always without the e2e stage (`make test/e2e` runs the tests); with `IDP=zitadel` unless `IDP` is given, see [Variables and precedence](#variables-and-precedence) |
| `make sandbox/start` | `sandbox/cluster`, then `tilt ci` with `START_TIMEOUT`, always without the e2e stage; exits non-zero on the first failed resource |
| `make sandbox/e2e` | `sandbox/cluster`, then `tilt ci` with `CI_TIMEOUT` and the e2e stage per `E2E_DEPTH`; exits non-zero on the first failed resource |
| `make test/e2e` | the suite as plain `go test` against the running sandbox, the node-level package last and on its own (what Tilt's `e2e` resource runs); `GO_TEST_FLAGS=-short` for the short run |
| `make sandbox/idp-token` | for the Zitadel module (the default of this target, like `sandbox/up`): prints a real access token of a machine user (`IDP_USER`, default `sandbox-user-1`) on stdout, for `curl -H "Authorization: Bearer $(make -s sandbox/idp-token)"`; it reads the generated credentials from the cluster and verifies the gateway against the sandbox CA |
| `make sandbox/ca` | writes the public certificate of the sandbox CA to `CA_FILE` (`.tools/sandbox-ca.crt`); only for whoever wants to import it, see [the Zitadel module](idps/zitadel/README.md#browser-walkthrough) for why that is not the default |
| `make sandbox/monitoring-check` | with `MONITORING=on`: waits until Prometheus reports every scrape job of `MONITORING_JOBS` up and Grafana lists every dashboard UID of `MONITORING_DASHBOARDS` (what the Tilt resource `monitoring-ready` runs with the module's lists) |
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
   (`--cni`, `--idp`, `--gateway`, `--depth`, `--monitoring`).
2. A Make variable or an environment variable: `make sandbox/up GATEWAY=kong`, `make sandbox/up GATEWAY_REPLICAS=1`,
   `make sandbox/up FORWARDER=off`.
3. The default in `config/settings.env`.

The defaults are in `config/settings.env`.

| Knob | Takes effect |
| --- | --- |
| `CNI`, `IDP`, `GATEWAY` | the module folders `cni/$CNI`, `idps/$IDP` and `gateways/$GATEWAY`; `CNI` and `IDP` at `make sandbox/cluster` only |
| `UP_IDP` | the `IDP` of `make sandbox/up`, `sandbox/idp-token` and `sandbox/ca` when none is given on the command line or in the environment (`IDP=mock make sandbox/up` for the mock); `sandbox/start`, `sandbox/e2e`, `test/e2e`, CI and the static checks keep `IDP` |
| `E2E_DEPTH` | `short` skips the long tests (those that skip under `-short`), `full` adds them, among them the disruptive node-level tests, `off` stops after the workloads; applies to `make sandbox/e2e` only, `make sandbox/up` and `make sandbox/start` never run the tests (`tilt args -- --depth=short` on the running session adds them) |
| `GATEWAY_REPLICAS` | capped at the two workers, on the next `make sandbox/up` |
| `TICKET_REDIS` | the [ticket store](#ticket-store)'s topology, `single` (default), `replication` or `cluster`, on the next `make sandbox/up` for both gateway modules; switching it leaves the other topology's pods until `make sandbox/down` |
| `API_KEY_STRIP_QUERY` | the Envoy Gateway module's `apiKey.stripQueryKey`: `true` (default, the service's default) removes the `apiKey` query parameter before the backend, `false` forwards it as Kong does; on the next `make sandbox/up`, and `make test/e2e` expects the same at the backend (T-53). Kong cannot remove it, so T-53 skips on the Kong module and runs against the Envoy Gateway side of a combined module |
| `MONITORING` | `on` adds the [monitoring stage](#monitoring), `off` (default) leaves it out; on the next `make sandbox/up` (switching it off leaves an installed stack until `make sandbox/down`) |
| `FORWARDER` | `on` (default) carries the host ports through the forwarder, `off` (Linux only) dials the LB IP directly, see [Ingress](#ingress) |
| `SANDBOX_METRICS_NODE_PORT`, `SANDBOX_METRICS_HOST_PORT` | the NodePort of the gateway's metrics (status) port on worker 1 and the host port the kind config maps to it, at `make sandbox/cluster` only |
| `SANDBOX_HOST_SERVICES`, `SANDBOX_HOST_WEB`, `SANDBOX_HOST_IDP`, `SANDBOX_HOST_DOCS` | the label of each test host under `SANDBOX_DOMAIN`; every label must differ |
| `GATEWAY_REF`, `SANDBOX_CA_SECRET` | the Gateway (`<namespace>/<name>`) the routes attach to and the Secret of the sandbox CA, each defined once |
| `CILIUM_CHART_REPO`, `CERT_MANAGER_CHART_REPO`, `KONG_CHART_REPO`, `CHART_REGISTRY` | where each chart comes from, next to its version; `make policy/repo` keeps them in step with the Renovate comment |

Cluster-shape keys (marked in `config/settings.env`) take effect at `make sandbox/cluster` only; changing them needs
`make sandbox/down` first. The `Tiltfile`
reads the shape from the node labels and fails with "cluster has N workers and CNI X, run make sandbox/down first" when
they differ, and with "cluster was created for IDP X" when the identity provider differs (two of them would both claim
the IdP host), so `make sandbox/up` after a `make sandbox/start` of the mock fails until `make sandbox/down` or `IDP=mock`. `SANDBOX_DOMAIN` is the one source of every sandbox host: the library passes it to every local chart as
its `domain` value, and the readiness checks, the in-cluster names and the e2e tests derive their hosts from it. It
takes effect on the next `make sandbox/up`; [Hostnames](platform/README.md#hostnames) covers a name without public DNS.
`make sandbox/values` prints the `sandbox` object (the Gateway, the CA Secret, the hosts, the listeners, the endpoints of
the mock services, the issuer of the identity provider and the origins browsers call from) that Tilt and the static render both pass to every local chart as its `sandbox` value; the gateway
module's `chart/values.yaml` (`gateway.listeners`) is the one list of listeners it reads.

## Topology

One control-plane and two workers on the Docker network `DOCKER_NETWORK` (`DOCKER_SUBNET`), never on kind's
shared network.

| Node | Labels | Runs |
| --- | --- | --- |
| control-plane | `sandbox.unique.test/cni` | API server, CNI agent; keeps its NoSchedule taint, no workloads |
| worker 1 | `sandbox.unique.test/ingress=true`, `.../pool=gateway` | the metrics host port mapping, one gateway replica, the gateway controllers; never disrupted |
| worker 2 | `.../pool=apps` | second gateway replica, backend and mock services |

The metrics host port mapping binds to 127.0.0.1 on worker 1 only. Gateway replicas run one per worker; apps prefer
`pool=apps`, so a request crosses nodes.

## Ingress

Cilium announces `LB_IP` for the gateway's LoadBalancer Service over L2 (`externalTrafficPolicy: Local`), so the
gateway pod on the node that holds the announcement serves. Cilium does not take that policy into account when it picks the
node, so a gateway module keeps a gateway pod on every worker (the Kong module's [pod placement](gateways/kong/README.md#pod-placement)). How the host reaches `LB_IP` depends on `FORWARDER`:

| | `FORWARDER=on` (default) | `FORWARDER=off` (Linux and CI) |
| --- | --- | --- |
| URL | `https://<name>.<SANDBOX_DOMAIN>` on `FORWARDER_HTTPS_PORT` (or `FORWARDER_FALLBACK_HTTPS_PORT`) | `https://<name>.<SANDBOX_DOMAIN>` on 443 |
| Host path | the forwarder port to the Envoy forwarder on the sandbox network, to the LB IP, to the gateway pod on the lease holder | the host dials the LB IP on the sandbox network directly |
| Where it works | macOS and Linux (Docker's network is not routable from a macOS host) | Linux only |

Measured on macOS Docker Desktop (arm64, one control-plane and two workers, Kong with two replicas): a gateway rolling
restart has about 5 s of outage at the lease move, 2 to 7 lost requests of about 165; requests do not spread over the
replicas (one serving pod, the other is a standby); the client address at the backend is the forwarder's (never the
Mac's). The forwarder, its ports and the restart of a stopped sandbox are in
[platform/README.md](platform/README.md#forwarder).

## Links in the Tilt UI

The pages a person opens in a browser are links in the Tilt UI (`make sandbox/up`, at `http://localhost:<SANDBOX_TILT_PORT>`, 10351 by
default). They appear on the resources `idp-ready` and `apps-ready` (and `grafana-ready` with [monitoring](#monitoring))
once those are green, and they are built from the hosts `app`, `api` and `id` under `SANDBOX_DOMAIN` and the host port the sandbox resolved. The URLs below are the defaults on port
443; when the forwarder falls back to `FORWARDER_FALLBACK_HTTPS_PORT`, the port is part of every URL, as in the Tilt links.
The sandbox certificates are its own: open each host once in a new tab and accept the warning, or run `make sandbox/ca` and
trust the CA ([Zitadel module](idps/zitadel/README.md#browser-walkthrough) says why that is not the default).

**Sandbox guide**: `https://app.127.0.0.1.nip.io/sandbox-guide/` (`apps-ready`, both identity providers). It is the first
link and is rendered from the sandbox's settings, so it shows what this sandbox runs.

- the components: cluster, CNI, gateway, identity provider, mock services, forwarder
- a table of every endpoint as a link, among them the metrics port on the host and the Tilt UI
- the dummy test credentials, labelled as dummy
- the short flows: sign in, call the echo route with a token, mint a ticket and open the WebSocket, get a token for curl,
  and what a bad token gets

**Sign-in page**: `https://app.127.0.0.1.nip.io/sandbox-client/` (`idp-ready`, Zitadel only). A test client with
Authorization Code and PKCE.

- sign in at the Zitadel login page and read the claims of the access token
- `GET /sandbox-echo/echo` calls the gateway with the token and shows what the echo service saw
- mint a ticket and subscribe: posts to `/sandbox-echo/auth/ticket` and opens the ticketed WebSocket
- sign out, which ends the session at Zitadel

**Zitadel Console**: `https://id.127.0.0.1.nip.io/ui/console` (`idp-ready`, Zitadel only).

- administer the instance as the test user of the guide

**Key set**: `https://id.127.0.0.1.nip.io/oauth/v2/keys` (`idp-ready`, mock only).

- read the keys the gateway checks tokens against

**Discovery**: `https://id.127.0.0.1.nip.io/.well-known/openid-configuration` (`idp-ready`, mock only).

- read the issuer and the key set location the mock publishes

**Grafana**: `https://app.127.0.0.1.nip.io/grafana/` (`grafana-ready`, `MONITORING=on` with the Envoy Gateway module, also
as part of a combined module).

- read the dashboards of the umbrella chart and of Envoy Gateway's control plane and proxies, see [Monitoring](#monitoring)

**Gateway echo probe**: `https://api.127.0.0.1.nip.io/sandbox-echo/probe` (`apps-ready`, both identity providers).

- see the gateway answer 200 on a route without a token, proving the host path from the browser to a backend

The Tilt UI itself is the entry point and is also a row of the guide. A token for a script comes from the machine user of
Zitadel (`make sandbox/idp-token`, which follows `UP_IDP`); the mock mints tokens at `POST /sandbox/token` on the `id` host:

```sh
curl -k -H "Authorization: Bearer $(make -s sandbox/idp-token)" https://api.127.0.0.1.nip.io/sandbox-echo/echo
```

## Combined gateways

A combined gateway module runs two gateway modules in one cluster, the way a migration runs the old and the new
gateway side by side. Its `gateways.env` names them: `GATEWAY_PRIMARY` and `GATEWAY_SECONDARY`. Each has its own
GatewayClass and Gateway. The primary takes `GATEWAY_REF` and `LB_IP`, as a single gateway does, and owns the
in-cluster names, the metrics NodePort and the suite's default dial path. The secondary takes `GATEWAY_REF_ALT` and
`LB_IP_ALT`. Its ready check is its own and it registers no DNS rule. Cilium announces both addresses for every module.

Both gateways serve every route. Every release of a combined module runs a Helm post-renderer, built by
`make sandbox/route-parents` into the Helm plugins under `.tools/`. It gives each HTTPRoute with a parent reference to
`GATEWAY_REF` a copy of that reference to `GATEWAY_REF_ALT`. The charts stay unchanged, and the render that
`make static/render` checks is the one that is installed. Annotations meant for one gateway are ignored by the other:
Kong's plugins by Envoy Gateway, the auth mode of Envoy Gateway's routes by Kong. The post-renderer also sets
annotations a module lists in `gateways.env` on routes whose chart cannot set them. A route whose behaviour lives only in
such an annotation gets an overlay in the module's `workloads/`: one form both gateways understand, or one per gateway,
marked with `sandbox.unique.test/only-gateway: primary` or `secondary` (the module README lists them).

The forwarder moves new connections between the two gateways: `make sandbox/shift`
([two gateways](platform/README.md#two-gateways)). The coexistence tests reach each gateway on its own address and drive
the shift ([coexistence tests](../../test/e2e/README.md#coexistence-tests)). `make sandbox/e2e GATEWAY=<combined module>`
runs them with the rest of the suite. A single-gateway module renders exactly as without this section: no
`gateways.env`, no post-renderer, one forwarder upstream.

## Monitoring

`MONITORING=on` (`make sandbox/up MONITORING=on`, or `tilt args -- --monitoring=on` on a running session) adds a stage
between the platform and the gateway module: kube-prometheus-stack, released as `MONITORING_REF`, with its operator, one
Prometheus and Grafana on worker 1, which the node-level tests never disrupt. Alertmanager, the exporters, the stack's
own rules and dashboards and the scrapes of the control plane stay off; Prometheus scrapes the kubelet's container
series and every ServiceMonitor and PodMonitor of the cluster. The stage runs before the gateway module, so a module's
release can create monitors, whose CRDs the stage installs. It is off by default: measured on macOS Docker Desktop
(arm64) with the Envoy Gateway module and the short suite, the three nodes peaked at about 5.2 GiB with it on, of which
the stack took about 0.85 GiB (Grafana with its sidecars about 0.5 GiB, Prometheus about 0.2 GiB), well inside the 12 GB
Docker needs.

Grafana is served by the sandbox Gateway under `/grafana/` on the web host, like the other pages of
[Links in the Tilt UI](#links-in-the-tilt-ui). Anyone who reaches it reads the dashboards without signing in; the user
`admin` with the dummy password of `monitoring/values-kube-prometheus-stack.yaml` may change them. Both exist for the
local sandbox only. The Grafana sidecar loads every ConfigMap labelled `grafana_dashboard: "1"`, in any namespace.

What a gateway module adds with the stage on:

| Module | Scrapes | Dashboards | Readiness |
| --- | --- | --- | --- |
| Envoy Gateway, also inside a combined module | the service's ServiceMonitor of the umbrella chart, with its metrics port open to this Prometheus; PodMonitors of the proxies (`/stats/prometheus`) and the controller | the umbrella chart's dashboard; the dashboards of Envoy Gateway's add-ons chart (control plane, proxies, clusters, resources), installed with every add-on off | `grafana-ready` proves Grafana through the host port, then `monitoring-ready` waits until the three scrape jobs are up and Grafana lists the umbrella dashboard and the control plane and proxy dashboards |
| Kong | none | none | none: Prometheus holds only the stack's own scrapes |

Kong is left out on purpose: the sandbox has no dashboard for it, and the Kong module's network policy already admits a
Prometheus of this name, so a PodMonitor for its status port is the whole step once one is wanted.

## Ticket store

The Redis that holds the WebSocket tickets is the chart `workloads/ticket-redis`, in the topology `TICKET_REDIS` names.
Its password is the dummy Secret every gateway reads, its traffic is plaintext, and it keeps nothing on disk, so a
restart drops the tickets.

| Topology | What runs | What the gateways get |
| --- | --- | --- |
| `single` | one node | the address of its Service, database 7 |
| `replication` | a primary and a replica that follows it with `replicaof`; the replica turns ready only once its master link is up | the address of the Service that selects the primary alone, database 7 |
| `cluster` | a StatefulSet of three primaries behind a headless Service, each announcing its pod name, joined by a hook Job of the release; no replicas | the pods' names as seed nodes, database 0 |

The sandbox object publishes the topology and, for a cluster, the seed nodes. Both gateway modules build their store
configuration from it, so a module needs no setting of its own. The suite's proofs inside the store are T-48
(replication) and T-49 (cluster); `make test/redis-cluster` runs the service's store test inside a node of the
`cluster` topology. All pods sit on worker 1, so the topologies prove replication, sharding and redirects, not the loss
of a node.

## What the sandbox does not model

The API-key check runs against a mock validator with fixture keys, so it proves the service's handling of the validator's
answers, not the real platform's key store. User-impersonation checks are not modelled: the real platform enforces them
at its own gateway, so the sandbox cannot be used to judge them.

## Module contract

The `Tiltfile` loads `cni/$CNI/Tiltfile`, `idps/$IDP/Tiltfile` and `gateways/$GATEWAY/Tiltfile` with `load_dynamic`; an unknown name fails
with the list of existing folders (`make` checks it before it creates anything). A module is self-contained, and every
module folder has the same shape:

| File | CNI | Identity provider | Gateway |
| --- | --- | --- | --- |
| `Tiltfile` | `setup(cfg)` returns the name of its ready resource | `setup(cfg, deps)` returns `idp-ready`; every resource waits for `deps` | `setup(cfg, deps)` returns the name of its ready resource; every resource waits for `deps` |
| `e2e.env` | the e2e keys it adds, for example `E2E_CAPABILITIES` | `GATEWAY_IDP_SERVICE` and `GATEWAY_IDP_HEALTH_PATH`; the capability `mock-idp` in `E2E_CAPABILITIES` says the identity provider mints tokens through an API, bad ones included, and without it `GATEWAY_IDP_CLIENTS_SECRET` names the machine users' client credentials ([token source](../../test/e2e/README.md#token-source)) | `E2E_KNOWN_FINDINGS` (each with its reason), `E2E_CAPABILITIES`, `GATEWAY_WORKLOAD`, `GATEWAY_POD_SELECTOR`, optional `GATEWAY_METRICS_PATH`, and `GATEWAY_AUTHZ_SERVICE` and `GATEWAY_AUTHZ_WORKLOAD` when the gateway calls an authorization service |
| `static.env` (optional) | `KUBECONFORM_SKIP_RENDERS`: render files of `make static/render` that `make static/kubeconform` skips, with the reason next to it | the same | the same |
| `README.md` | what it installs, measured facts | what it installs, what it can and cannot do for a test | its resources, the deviations from a production setup, the known findings |
| values and charts | `values.yaml`; optional `kind-networking.yaml`, a values file of the kind chart with only a `networking:` block | `values.yaml`, which `make sandbox/values` reads for the identity provider's endpoint (a `roles` entry with `endpoint: idp`) and `browserSignIn`; its charts | the values files of its upstream charts and a local chart of its own objects, with every host taken from the `sandbox` object (`sandbox.hosts`, built on the `domain` value) |
| Ready means | the last release of the CNI is deployed with its pods ready: pods can network (the `cilium-l2` release applies the LB IP pool and policy and does not wait for them) | the key set of the identity provider answers on `SANDBOX_HOST_IDP` through the sandbox Gateway; the gateway stage has proven the host path already | the Gateway `GATEWAY_REF` is Programmed and answers HTTPS on the host port, checked by a curl resource with retries, and a pod reaches it by a sandbox name ([in-cluster names](platform/README.md#hostnames)) |

The `Tiltfile` expects nothing else by name: the ready resource a module returns is the only resource the next stage
waits for. Module resources carry the label `cni`, `idp` or `gateway` and must not reuse a resource name of the platform, the
workloads or the e2e stage. The identity provider is a plain Service behind the sandbox Gateway: its issuer (`sandbox.idp.issuer`) is the one the gateway configuration accepts, and with `browserSignIn: true` it and the web origin carry the host port, which the sandbox object lists in `sandbox.browserOrigins` (empty without it). A gateway module uses the Gateway API CRDs of
the platform (never its own) and the listener Secrets of `platform/base/` in `system`; it serves `type: LoadBalancer`
pinned to `cfg.lb_ip` (annotation `lbipam.cilium.io/ips`) with `externalTrafficPolicy: Local`, optionally metrics on NodePort `cfg.metrics_node_port`, and runs
`gateway_replicas` proxy pods on workers only, one per worker. It names the Service that serves HTTPS on port 443 inside the cluster (`service` of
`gateway_module()`); pods resolve every sandbox name to it. Its proxy pods carry a label set the backends admit
([backend labels](#backend-labels)). Every module gets `cfg`, a struct built once by
`lib/config.star`:

| Attribute | Content |
| --- | --- |
| `settings`, `pin(KEY)` | all of `config/settings.env` after overrides; `pin` returns one value and fails for an unknown key |
| `module_dir`, `module` | the module's folder relative to `dev/sandbox/` (Tilt resolves every relative path against `dev/sandbox/`, also inside `setup`; the library prefixes `module_dir`) and its name |
| `repo` | the repository root relative to `dev/sandbox/` |
| `cluster`, `context` | cluster name and kube context |
| `domain` | `SANDBOX_DOMAIN`; every local chart also gets it as its `domain` value |
| `lb_ip`, `host_port` | the announced address, the port the host dials |
| `host_ip` | the address the host dials: `127.0.0.1`, or `lb_ip` with `FORWARDER=off` |
| `workers`, `gateway_replicas` | counts (`workers` is always 2) |
| `helm_flags` | the Helm flags every `helm_resource` uses (waiting, a timeout, namespace creation) |
| `metrics_node_port` | `SANDBOX_METRICS_NODE_PORT` as a number |
| `hosts` | the full name of each test host (`services`, `web`, `idp`, `docs`) under the domain |
| `registry_chart(name)` | the OCI reference of an application chart under `CHART_REGISTRY` |
| `host_path` | function: `cfg.host_path(deps, url)` returns the resources a readiness check must wait for; unless `FORWARDER=off` it adds the forwarder, ready once it listens on the host port, and the check itself proves `url` through it |
| `gateway_role` | `primary`, or `secondary` for the second gateway of a [combined module](#combined-gateways), whose `cfg` (`secondary(cfg)` of `lib/config.star`) has `GATEWAY_REF_ALT` as the sandbox Gateway and its own `lb_ip`, `host_ip` and `host_port` |
| `gateway_pair`, `route_parents` | the `gateways.env` of a combined module and the post-renderer flags every `release()` adds; both empty for one gateway |

The e2e tests get the environment that `make/test.mk` derives from the settings, merged with the three modules' `e2e.env`
(comma lists are joined, other keys: the gateway wins). It is computed once: Tilt's `e2e` resource runs `make test/e2e`, so the tests run
identically inside and outside Tilt, the node-level package on its own after the others. The resource fails when a
module has no `e2e.env`.

### Backend labels

The backends admit only the gateway: their network policy (`networkPolicy` of
[`workloads/values-echo.yaml`](workloads/values-echo.yaml)) lists the label sets of gateway pods in `system`, one entry
per set, and refuses any other pod (T-26). A gateway module either labels its proxy pods with a set already listed or
adds its own set there, and its README names the set it uses.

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

The workflows run the same make targets as a developer, with the CLIs from `make tools/install`. Only runs on `main`
save caches ([Caching](../../docs/reference/checks.md#caching)). The target behind every quality bar is in
[docs/reference/checks.md](../../docs/reference/checks.md).

The end-to-end workflow runs one setup (Cilium announcing the LB IP, two workers), so the suite and the scenarios are
what vary. The suite is `short` (skips the long tests) or `full` (adds them, among them the node-level tests that
restart, kill and drain pods). A scenario is one gateway module with one identity provider, written out in the
workflow, and is named `Sandbox e2e · <scenario>`; the suite is not part of the name:

| Scenario | Gateway module | Identity provider | Forwarder |
| --- | --- | --- | --- |
| `mock` | Kong | mock | off |
| `zitadel` | Kong | the real Zitadel | off |
| `envoy-gateway` | Envoy Gateway with the service | mock | off |
| `envoy-gateway-replication` | the same, with the `replication` [ticket store](#ticket-store) | mock | off |
| `envoy-gateway-cluster` | the same, with the `cluster` ticket store | mock | off |
| `combined` | both side by side ([Combined gateways](#combined-gateways)) | mock | on |

The combined scenario needs the forwarder, because the traffic shift is the forwarder's. It runs as a container on the
runner.

| Run | Suite | Scenarios |
| --- | --- | --- |
| pull request, no label | short | mock |
| pull request with label e2e/tests-full | full | mock |
| merge queue | full | every scenario |
| push to `main` that changes the Go cache key, to save it | short | mock |
| manual run (`gh workflow run sandbox-e2e.yaml -f tests=full -f idp=both -f gateways=all`) | input `tests` (`full` or `short`) | input `idp` (`both`, `mock` or `zitadel`) for the scenarios on the default gateway, input `gateways` (`all` adds the three `envoy-gateway` scenarios and `combined`, `default` leaves them out) |

A pull request that changes the Zitadel module, the code that provisions it, the suite's token source or the workflow
adds the Zitadel scenario to its mock scenario (`make sandbox/zitadel-changed BASE=origin/main` prints `true` or
`false`), so the module is tested before the merge queue. A pull request that changes anything the `envoy-gateway` and
`combined` scenarios build or run, which is every path the sandbox depends on except the Zitadel module, adds those
four scenarios (`make sandbox/envoy-changed BASE=origin/main`).

A pull request or merge group starts clusters only when a path the sandbox depends on changed (`E2E_PATHS` in
`make/sandbox.mk`; `make sandbox/e2e-changed BASE=origin/main` prints `true` or `false`) or, on a pull request, when the
label is set. Otherwise the plan job reports that no cluster was needed; the `Sandbox e2e` check is green in both
cases, so a required check never stays pending; its summary names the identity providers that ran. The labels survive pushes, and a label change replaces the running
check. The workflow reads no secrets and must keep it that way, because a merge group runs in the context of the base
repository. A failed run uploads the Tilt and suite logs plus nodes, pods, events and the logs of every pod that is not
ready; `make sandbox/down` always runs.
