# Function library of the sandbox stages and modules (README.md#function-library).
#
# release(), manifests() and ready_http() describe one Tilt resource each and register nothing; stage() registers a
# list of them in order with one label, paths resolved against cfg.module_dir, every helm release with cfg.helm_flags.
# A resource without after= waits for the one declared before it (the first: the stage's deps), so a list reads as the
# install order. cni_module() and gateway_module() wrap stage() with the module contract: they fail for an ingress mode
# the module does not support and return the one resource the next stage waits for. capped_replicas() and
# sources_checksum() derive values a module needs before it declares its releases. What serves one stage only (the
# application releases of the workloads) lives in that stage's folder.
load('ext://helm_resource', 'helm_resource', 'helm_repo')

# wait= of release(): pods waits until every pod of the release is ready, none for charts that create no pods (Tilt
# would wait for them forever).
_POD_READINESS = {'pods': 'wait', 'none': 'ignore'}

# Kinds without a namespace; manifests() puts every other object that has none into its namespace argument. A module
# adds the cluster-scoped kinds of its own CRDs with cluster_kinds=.
_CLUSTER_KINDS = ['ClusterIssuer', 'ClusterRole', 'ClusterRoleBinding', 'CustomResourceDefinition', 'GatewayClass',
                  'Namespace']

def _path(base, path):
    return base + '/' + path if base else path

def release(name, chart, namespace, version=None, values=[], set={}, set_string={}, extra=[], deps=[], repo=None,
            image=None, wait='pods', when=True, after=None):
    """A Helm release in namespace, installed with helm upgrade --install and cfg.helm_flags.

    chart is an oci:// reference, a repository chart 'name/chart' with repo= its URL (registers the resource
    helm-repo-<name>), or a local chart folder relative to the stage's folder. values are values files (in order),
    set and set_string map keys to values (--set, --set-string), extra are further helm flags, deps further files that
    re-run the release on a change. image= names a Tilt image whose repository and tag go into image.repository and
    image.tag. wait is pods or none. when=False drops the release, so a list can hold a mode-specific one. A local
    chart also gets cfg.domain as its value domain, the one source of every sandbox host, and cfg.sandbox as its value
    sandbox, the names the stages share."""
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
        flags += ['--set=domain=' + cfg.domain, '--set-json=sandbox=' + encode_json(cfg.sandbox)] if local else []
        flags += ['--set=%s=%s' % (k, v) for k, v in set.items()]
        flags += ['--set-string=%s=%s' % (k, v) for k, v in set_string.items()]
        cfg.releases.append({
            'name': name, 'namespace': namespace, 'chart': chart.split('/')[1] if repo else chart_ref, 'repo': repo or '',
            'local': local, 'image': image or '', 'args': flags + extra,
        })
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

def write_render_plan(cfg):
    """In render-plan mode, writes every release that release() registered to the plan file, as JSON: what make
    static/render installs offline, so the static checks render the charts with the values Tilt passes and no second
    list of releases exists. Does nothing otherwise."""
    if not cfg.render_plan:
        return
    if not cfg.releases:
        fail('render plan: no release was registered')
    local(['tee', cfg.render_plan], stdin=encode_json(cfg.releases), quiet=True, echo_off=True)

def manifests(name, files, namespace=None, cluster_kinds=[], after=None):
    """The objects of the YAML files (relative to the stage's folder) as one resource, selected by
    name:kind[:namespace]. With namespace, a namespaced object without one is applied into it; cluster_kinds names the
    kinds of the files that have no namespace besides those of _CLUSTER_KINDS."""
    if not files:
        fail('manifests %s: files are required' % name)

    def register(cfg, label, resource_deps):
        docs = []
        for path in files:
            docs.extend(decode_yaml_stream(read_file(_path(cfg.module_dir, path))))
        objects = []
        for doc in docs:
            meta = doc['metadata']
            if namespace and not meta.get('namespace') and doc['kind'] not in _CLUSTER_KINDS and doc['kind'] not in cluster_kinds:
                meta['namespace'] = namespace
            selector = '%s:%s' % (meta['name'], doc['kind'].lower())
            if meta.get('namespace'):
                selector += ':' + meta['namespace']
            objects.append(selector)
        k8s_yaml(encode_yaml_stream(docs))
        k8s_resource(new_name=name, objects=objects, resource_deps=resource_deps, labels=[label])

    return struct(name=name, after=after, register=register)

def ready_http(name, url, after=None):
    """A curl check of one URL or a list of URLs that must all answer 2xx or 3xx. --connect-to dials cfg.host_ip and
    cfg.host_port, so it needs no DNS; the suite verifies the certificate chain. Every URL
    retries while the gateway still answers 503, which it does for a few seconds after its Gateway is Programmed.
    Several URLs run as one curl with --fail-early: without it only the last transfer sets curl's exit status."""
    urls = [url] if type(url) == 'string' else url
    if not urls:
        fail('ready_http %s: url is required' % name)

    def register(cfg, label, resource_deps):
        address = '::%s:%d' % (cfg.host_ip, cfg.host_port)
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
    cni and returns the last one. A release waits for its pods, so the CNI is ready when its agents and operator are;
    node readiness and the announced LB IP are not awaited (the L2 release only applies objects)."""
    _check_modes(cfg, modes)
    return stage(cfg, 'cni', releases)

def gateway_module(cfg, modes, releases, ready_url, deps, service):
    """The setup(cfg, deps) of a gateway module: fails for an ingress mode not in modes, registers the releases as
    stage gateway after deps, then <module>-ready, a ready_http() of ready_url through the host path of the mode.
    service is the namespace/name of the gateway's Service, which serves HTTPS on port 443 inside the cluster:
    gateway-dns makes CoreDNS answer every name under cfg.domain with it (after deps, beside the releases), and
    gateway-dns-check proves from a pod that the host of ready_url resolves to it and answers HTTPS on 443.
    Returns gateway-dns-check: the sandbox Gateway (cfg.sandbox gateway) is Programmed and answers HTTPS on the host
    port and, by a sandbox name, inside the cluster."""
    _check_modes(cfg, modes)
    last = stage(cfg, 'gateway', releases, deps)
    # Offline render-plan mode has no cluster to patch or probe: only the releases matter.
    if cfg.render_plan:
        return last
    ready = cfg.module + '-ready'
    ready_http(ready, ready_url).register(cfg, 'gateway', cfg.host_path([last], ready_url))
    job = decode_yaml(read_file('platform/dns/check-job.yaml'))
    # The Job mounts the public certificate of the sandbox CA, so it runs where that Secret lives.
    job['metadata']['namespace'] = cfg.sandbox['ca']['namespace']
    job['spec']['template']['spec']['volumes'][0]['secret']['secretName'] = cfg.sandbox['ca']['secretName']
    _gateway_dns(cfg, _service_host(service), job, deps)
    return _gateway_dns_check(cfg, _service_host(service), job, ready_url, [ready, 'gateway-dns'])

def _service_host(service):
    parts = service.split('/')
    if len(parts) != 2 or not parts[0] or not parts[1]:
        fail("gateway service must be namespace/name, got '%s'" % service)
    return '%s.%s.svc.cluster.local' % (parts[1], parts[0])

# Marks the lines gateway-dns adds to the Corefile, so a rerun replaces them instead of adding more.
_DNS_MARKER = '# gateway sandbox: names under the sandbox domain answer with the gateway Service'

def _gateway_dns(cfg, service_host, job, deps):
    """gateway-dns: a rewrite rule in the Corefile of kube-system/coredns that answers every name under cfg.domain
    with service_host (the rest of the Corefile stays as kind created it), then a rollout restart of CoreDNS so the
    rule is live when the resource is done. Pods then reach the gateway offline instead of a public answer such as 127.0.0.1,
    which in a pod is the pod itself. It also deletes the check Job of an earlier session: Tilt re-applies an unchanged Job as
    a no-op and would report its old result."""
    corefile = str(local(['kubectl', '--context', cfg.context, '-n', 'kube-system', 'get', 'configmap', 'coredns',
                          '-o', 'jsonpath={.data.Corefile}'], quiet=True, echo_off=True))
    lines = []
    skip = False
    for line in corefile.split('\n'):
        # The marker line and the rule line after it are the ones an earlier run added.
        if line.strip() == _DNS_MARKER:
            skip = True
            continue
        if skip:
            skip = False
            continue
        lines.append(line)
    if '.:53 {' not in lines:
        fail('gateway-dns: the CoreDNS Corefile has no ".:53 {" server block')
    # rewrite runs before the kubernetes plugin whatever its line; answer auto puts the queried name back into the answer.
    rule = 'rewrite name regex ^(.+\\.)?%s\\.$ %s answer auto' % (cfg.domain.replace('.', '\\.'), service_host)
    at = lines.index('.:53 {') + 1
    lines = lines[:at] + ['    ' + _DNS_MARKER, '    ' + rule] + lines[at:]
    patch = encode_json({'data': {'Corefile': '\n'.join(lines)}})
    if "'" in patch:
        fail('gateway-dns: the CoreDNS Corefile contains a single quote')
    kubectl = 'kubectl --context %s -n kube-system ' % cfg.context
    local_resource(
        'gateway-dns',
        cmd='kubectl --context %s -n %s delete job %s --ignore-not-found && ' % (
            cfg.context, job['metadata']['namespace'], job['metadata']['name']) +
            kubectl + "patch configmap coredns --type merge -p '%s' && " % patch.strip() +
            kubectl + 'rollout restart deployment/coredns && ' + kubectl + 'rollout status deployment/coredns --timeout=2m',
        resource_deps=deps,
        labels=['gateway'],
    )

def _gateway_dns_check(cfg, service_host, job, ready_url, deps):
    """gateway-dns-check: the Job of platform/dns/check-job.yaml, with the host and path of ready_url on port 443.
    Ready when the Job has completed; a failed Job fails the run with its log line."""
    url = ready_url if type(ready_url) == 'string' else ready_url[0]
    host = url.split('/')[2].split(':')[0]
    if not host.endswith('.' + cfg.domain):
        fail('gateway-dns-check: the ready URL host %s is not under %s' % (host, cfg.domain))
    job['spec']['template']['spec']['containers'][0]['env'] = [
        {'name': 'CHECK_HOST', 'value': host},
        {'name': 'CHECK_URL', 'value': 'https://%s/%s' % (host, '/'.join(url.split('/')[3:]))},
        {'name': 'GATEWAY_SERVICE', 'value': service_host},
    ]
    k8s_yaml(encode_yaml(job))
    k8s_resource(job['metadata']['name'], resource_deps=deps, labels=['gateway'])
    return job['metadata']['name']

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
