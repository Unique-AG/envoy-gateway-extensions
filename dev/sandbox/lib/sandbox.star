# Function library of the sandbox stages and modules (README.md#function-library).
#
# release(), manifests() and ready_http() describe one Tilt resource each and register nothing; stage() registers a
# list of them in order with one label, paths resolved against cfg.module_dir, every helm release with cfg.helm_flags.
# A resource without after= waits for the one declared before it (the first: the stage's deps), so a list reads as the
# install order. cni_module() and gateway_module() wrap stage() with the module contract: they fail for an ingress mode
# the module does not support and return the one resource the next stage waits for. capped_replicas() and
# sources_checksum() derive values a module needs before it declares its releases.
load('ext://helm_resource', 'helm_resource', 'helm_repo')

# wait= of release(): pods waits until every pod of the release is ready, none for charts that create no pods (Tilt
# would wait for them forever).
_POD_READINESS = {'pods': 'wait', 'none': 'ignore'}

# Kinds without a namespace; manifests() puts every other object that has none into its namespace argument.
_CLUSTER_KINDS = ['ClusterIssuer', 'ClusterRole', 'ClusterRoleBinding', 'CustomResourceDefinition', 'GatewayClass',
                  'KongClusterPlugin', 'Namespace']

# The registry of the application charts the workloads install.
CHART_REGISTRY = 'oci://ghcr.io/unique-ag/helm-charts/'

def _path(base, path):
    return base + '/' + path if base else path

def release(name, chart, namespace, version=None, values=[], set={}, set_string={}, extra=[], deps=[], repo=None,
            image=None, wait='pods', when=True, after=None):
    """A Helm release in namespace, installed with helm upgrade --install and cfg.helm_flags.

    chart is an oci:// reference, a repository chart 'name/chart' with repo= its URL (registers the resource
    helm-repo-<name>), or a local chart folder relative to the stage's folder. values are values files (in order),
    set and set_string map keys to values (--set, --set-string), extra are further helm flags, deps further files that
    re-run the release on a change. image= names a Tilt image whose repository and tag go into image.repository and
    image.tag. wait is pods or none. when=False drops the release, so a list can hold a mode-specific one."""
    if not chart:
        fail('release %s: chart is required' % name)
    if wait not in _POD_READINESS:
        fail("release %s: wait must be pods or none, got '%s'" % (name, wait))
    if repo and len(chart.split('/')) != 2:
        fail("release %s: chart must be 'name/chart' with repo=, got '%s'" % (name, chart))
    if not when:
        return None

    def register(cfg, label, resource_deps):
        local = not repo and not chart.startswith('oci://')
        chart_ref = _path(cfg.module_dir, chart) if local else chart
        if local and not os.path.exists(chart_ref):
            fail('release %s: local chart %s does not exist' % (name, chart_ref))
        value_files = [_path(cfg.module_dir, v) for v in values]
        if repo:
            repo_name = chart.split('/')[0]
            helm_repo(repo_name, repo, resource_name='helm-repo-' + repo_name, labels=[label])
            resource_deps = ['helm-repo-' + repo_name] + resource_deps
        flags = (['--version=' + version] if version else []) + ['--values=' + v for v in value_files]
        flags += ['--set=%s=%s' % (k, v) for k, v in set.items()]
        flags += ['--set-string=%s=%s' % (k, v) for k, v in set_string.items()]
        images = {'image_deps': [image], 'image_keys': [('image.repository', 'image.tag')]} if image else {}
        helm_resource(
            name,
            chart_ref,
            namespace=namespace,
            release_name=name,
            flags=flags + extra + cfg.helm_flags,
            deps=value_files + [_path(cfg.module_dir, d) for d in deps] + ([chart_ref] if local else []),
            resource_deps=resource_deps,
            pod_readiness=_POD_READINESS[wait],
            labels=[label],
            **images
        )

    return struct(name=name, after=after, register=register)

def manifests(name, files, namespace=None, after=None):
    """The objects of the YAML files (relative to the stage's folder) as one resource, selected by
    name:kind[:namespace]. With namespace, a namespaced object without one is applied into it."""
    if not files:
        fail('manifests %s: files are required' % name)

    def register(cfg, label, resource_deps):
        docs = []
        for path in files:
            docs.extend(decode_yaml_stream(read_file(_path(cfg.module_dir, path))))
        objects = []
        for doc in docs:
            meta = doc['metadata']
            if namespace and not meta.get('namespace') and doc['kind'] not in _CLUSTER_KINDS:
                meta['namespace'] = namespace
            selector = '%s:%s' % (meta['name'], doc['kind'].lower())
            if meta.get('namespace'):
                selector += ':' + meta['namespace']
            objects.append(selector)
        k8s_yaml(encode_yaml_stream(docs))
        k8s_resource(new_name=name, objects=objects, resource_deps=resource_deps, labels=[label])

    return struct(name=name, after=after, register=register)

def ready_http(name, url, host=None, port=None, after=None):
    """A curl check of one URL or a list of URLs that must all answer 2xx or 3xx. --connect-to dials host:port
    (default: cfg.host_ip and cfg.host_port), so it needs no DNS; the suite verifies the certificate chain. Every URL
    retries while the gateway still answers 503, which it does for a few seconds after its Gateway is Programmed.
    Several URLs run as one curl with --fail-early: without it only the last transfer sets curl's exit status."""
    urls = [url] if type(url) == 'string' else url
    if not urls:
        fail('ready_http %s: url is required' % name)

    def register(cfg, label, resource_deps):
        address = '::%s:%d' % (host or cfg.host_ip, port or cfg.host_port)
        cmd = ['curl'] + (['--fail-early'] if len(urls) > 1 else [])
        for i, u in enumerate(urls):
            cmd += (['--next'] if i else []) + [
                '--fail', '--silent', '--show-error', '--insecure', '--output', '/dev/null',
                '--retry', '60', '--retry-all-errors', '--retry-delay', '2', '--retry-max-time', '240',
                '--connect-to', address, u,
            ]
        local_resource(name, cmd=cmd, resource_deps=resource_deps, labels=[label])

    return struct(name=name, after=after, register=register)

def stage(cfg, label, resources, deps=[]):
    """Registers the resources (None entries are skipped) in order with label; each waits for its after= or else
    for the one before it, the first for deps. Returns the name of the last one."""
    previous = deps
    last = None
    for resource in resources:
        if resource == None:
            continue
        resource.register(cfg, label, resource.after if resource.after != None else previous)
        previous = [resource.name]
        last = resource.name
    return last

def _check_modes(cfg, modes):
    if cfg.ingress_mode not in modes:
        fail("%s supports INGRESS_MODE %s, got '%s'" % (cfg.module_dir, ' and '.join(modes), cfg.ingress_mode))

def cni_module(cfg, modes, releases):
    """The setup(cfg) of a CNI module: fails for an ingress mode not in modes, registers the releases as stage
    cni and returns the last one, whose readiness means that pods can network."""
    _check_modes(cfg, modes)
    return stage(cfg, 'cni', releases)

def gateway_module(cfg, modes, releases, ready_url, deps):
    """The setup(cfg, deps) of a gateway module: fails for an ingress mode not in modes, registers the releases as
    stage gateway after deps, then <module>-ready, a ready_http() of ready_url through the host path of the mode.
    Returns <module>-ready: Gateway system/sandbox-gateway is Programmed and answers HTTPS on the host port."""
    _check_modes(cfg, modes)
    last = stage(cfg, 'gateway', releases, deps)
    ready = cfg.module + '-ready'
    ready_http(ready, ready_url).register(cfg, 'gateway', cfg.host_path([last]))
    return ready

def capped_replicas(cfg):
    """cfg.gateway_replicas, capped at the worker count: a required anti-affinity leaves a Pending pod (and a
    timed-out helm --wait) when replicas exceed workers."""
    if cfg.gateway_replicas <= cfg.worker_nodes:
        return cfg.gateway_replicas
    print('%s: gateway replicas capped from %d to %d (WORKER_NODES=%d, one pod per worker)' % (
        cfg.module, cfg.gateway_replicas, cfg.worker_nodes, cfg.worker_nodes))
    return cfg.worker_nodes

def sources_checksum(cfg, files, extra=[]):
    """A short checksum of the files (relative to the stage's folder) and the extra strings, for a pod-template
    annotation that rolls pods which read ConfigMaps only at start when one of their sources changes."""
    paths = [_path(cfg.module_dir, f) for f in files]
    sums = str(local(['shasum', '-a', '256'] + paths, quiet=True, echo_off=True)).strip().split('\n')
    return '-'.join([line.split(' ')[0][:16] for line in sums] + extra)

def _spread(release_name):
    """Spreads the replicas of a release over the workers, with a mild preference for the apps pool. Only the pods of
    the current revision count (pod-template-hash): when the old pods counted, a rollout found them on both workers
    and put both new replicas on the apps worker, and a drain of that worker took every replica. The chart's schema
    takes no topology spread constraints, and a required anti-affinity would leave a drained replica Pending with two
    workers; the node-level tests check the spread before a drain and restore it after one (cluster.Rebalance)."""
    return encode_json({
        'nodeAffinity': {
            'preferredDuringSchedulingIgnoredDuringExecution': [{
                'weight': 50,
                'preference': {'matchExpressions': [{'key': 'sandbox.unique.test/pool', 'operator': 'In', 'values': ['apps']}]},
            }],
        },
        'podAntiAffinity': {
            'preferredDuringSchedulingIgnoredDuringExecution': [{
                'weight': 100,
                'podAffinityTerm': {
                    'topologyKey': 'kubernetes.io/hostname',
                    'labelSelector': {'matchLabels': {'app.kubernetes.io/instance': release_name}},
                    'matchLabelKeys': ['pod-template-hash'],
                },
            }],
        },
    })

def backend_service(name, values, host, version, after, chart='backend-service'):
    """A release of an application chart of CHART_REGISTRY in apps: the mock-services image, its routes on host,
    its replicas spread over the workers."""
    return release(name, CHART_REGISTRY + chart, 'apps', version=version, values=values,
                   set={'routes.hostname': host}, extra=['--set-json=affinity=' + _spread(name)],
                   image='mock-services', after=after)
