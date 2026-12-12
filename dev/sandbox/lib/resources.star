# What a stage declares its resources with: release(), manifests() and ready_http() each describe one Tilt resource and
# register nothing until stage() does.
load('ext://helm_resource', 'helm_resource', 'helm_repo')

# wait= of release(): pods waits until every pod of the release is ready, none for charts that create no pods (Tilt
# would wait for them forever).
_POD_READINESS = {'pods': 'wait', 'none': 'ignore'}

# Kinds without a namespace; manifests() puts every other object that has none into its namespace argument. A module
# adds the cluster-scoped kinds of its own CRDs with cluster_kinds=.
_CLUSTER_KINDS = ['ClusterIssuer', 'ClusterRole', 'ClusterRoleBinding', 'CustomResourceDefinition', 'GatewayClass',
                  'Namespace']

def module_path(base, path):
    return base + '/' + path if base else path

def release(name, chart, namespace, version=None, values=[], set={}, set_string={}, extra=[], deps=[], repo=None,
            image=None, wait='pods', after=None):
    """A Helm release in namespace, installed with helm upgrade --install and cfg.helm_flags.

    chart is an oci:// reference, a repository chart 'name/chart' with repo= its URL (registers the resource
    helm-repo-<name>), or a local chart folder relative to the stage's folder. values are values files (in order),
    set and set_string map keys to values (--set, --set-string), extra are further helm flags, deps further files that
    re-run the release on a change. image= names a Tilt image whose repository and tag go into image.repository and
    image.tag. wait is pods or none. A local
    chart also gets cfg.domain as its value domain, the one source of every sandbox host, and cfg.sandbox as its value
    sandbox, the names the stages share."""
    if not chart:
        fail('release %s: chart is required' % name)
    if wait not in _POD_READINESS:
        fail("release %s: wait must be pods or none, got '%s'" % (name, wait))
    if repo and len(chart.split('/')) != 2:
        fail("release %s: chart must be 'name/chart' with repo=, got '%s'" % (name, chart))
    def register(cfg, label, resource_deps):
        local = not repo and not chart.startswith('oci://')
        chart_ref = module_path(cfg.module_dir, chart) if local else chart
        if local and not os.path.exists(chart_ref):
            fail('release %s: local chart %s does not exist' % (name, chart_ref))
        value_files = [module_path(cfg.module_dir, v) for v in values]
        if repo:
            repo_name = chart.split('/')[0]
            helm_repo(repo_name, repo, resource_name='helm-repo-' + repo_name, labels=[label])
            resource_deps = ['helm-repo-' + repo_name] + resource_deps
        flags = (['--version=' + version] if version else []) + ['--values=' + v for v in value_files]
        flags += ['--set=domain=' + cfg.domain, '--set-json=sandbox=' + encode_json(cfg.sandbox)] if local else []
        flags += ['--set=%s=%s' % (k, v) for k, v in set.items()]
        flags += ['--set-string=%s=%s' % (k, v) for k, v in set_string.items()]
        if cfg.route_parents:
            flags += cfg.route_parents + ['--post-renderer-args=-namespace=' + namespace]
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
            deps=value_files + [module_path(cfg.module_dir, d) for d in deps] + ([chart_ref] if local else []),
            resource_deps=resource_deps,
            pod_readiness=_POD_READINESS[wait],
            labels=[label],
            **images
        )

    return struct(name=name, after=after, register=register)

def manifests(name, files, namespace=None, cluster_kinds=[], after=None):
    """The objects of the YAML files (relative to the stage's folder) as one resource, selected by
    name:kind[:namespace]. With namespace, a namespaced object without one is applied into it; cluster_kinds names the
    kinds of the files that have no namespace besides those of _CLUSTER_KINDS."""
    if not files:
        fail('manifests %s: files are required' % name)

    def register(cfg, label, resource_deps):
        docs = []
        for path in files:
            docs.extend(decode_yaml_stream(read_file(module_path(cfg.module_dir, path))))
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

def ready_http(name, url, after=None, links=None):
    """A curl check of one URL or a list of URLs that must all answer 2xx or 3xx. --connect-to dials cfg.host_ip and
    cfg.host_port, so it needs no DNS; the suite verifies the certificate chain. Every URL
    retries while the gateway still answers 503, which it does for a few seconds after its Gateway is Programmed.
    Several URLs run as one curl with --fail-early: without it only the last transfer sets curl's exit status.
    links is a list of (URL, name) pairs the Tilt UI shows on the resource, for the pages a person opens."""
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
        local_resource(name, cmd=cmd, resource_deps=resource_deps, labels=[label],
                       links=[link(target, title) for target, title in (links or [])])

    return struct(name=name, after=after, register=register)
