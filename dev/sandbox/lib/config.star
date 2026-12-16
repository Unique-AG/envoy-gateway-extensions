# Settings and cfg, the one object every stage and module gets (README.md#module-contract).

# Tilt flags for the switches, by flag name.
_SWITCHES = {'cni': 'CNI', 'idp': 'IDP', 'gateway': 'GATEWAY', 'depth': 'E2E_DEPTH', 'monitoring': 'MONITORING'}

def read_env(path):
    """The KEY=VALUE lines of an env file."""
    env = {}
    for line in str(read_file(path)).splitlines():
        line = line.strip()
        if line and not line.startswith('#'):
            key, value = line.split('=', 1)
            env[key] = value
    return env

def read_settings():
    """config/settings.env, an environment variable of the same name wins, a Tilt flag wins over both."""
    settings = {key: os.getenv(key, value) for key, value in read_env('config/settings.env').items()}
    for flag in _SWITCHES:
        config.define_string(flag)
    # The file make static/render has the Tiltfile write its releases to, offline (see write_render_plan).
    config.define_string('render-plan')
    flags = config.parse()
    for flag, key in _SWITCHES.items():
        settings[key] = flags.get(flag, settings[key])
    settings['RENDER_PLAN'] = flags.get('render-plan', '')
    return settings

def _sandbox_values(settings, repo):
    """The sandbox object every local chart gets: the names the stages share (Gateway, CA Secret, mock endpoints, the
    IdP's issuer and the browser origins, listeners). One program derives it, make static/render uses the same; the files it reads are watched, so a change
    to one reloads the Tiltfile."""
    args = ['make', '--no-print-directory', '-s']
    names = ['GATEWAY=' + settings['GATEWAY'], 'IDP=' + settings['IDP'], 'GATEWAY_REF=' + settings['GATEWAY_REF'], 'SANDBOX_CA_SECRET=' + settings['SANDBOX_CA_SECRET'],
             'TICKET_REDIS=' + settings['TICKET_REDIS']]
    # The host labels reach the program as the SANDBOX_HOST_* variables make exports.
    names += ['%s=%s' % (key, value) for key, value in settings.items() if key.startswith('SANDBOX_HOST_')]
    for path in str(local(args + ['sandbox/values-files'] + names, dir=repo, quiet=True, echo_off=True)).split():
        watch_file(repo + '/' + path)
    return decode_json(str(local(args + ['sandbox/values'] + names, dir=repo, quiet=True, echo_off=True)))

def _ref(value):
    """The namespace and name of a namespace/name setting."""
    namespace, name = value.split('/')
    return {'namespace': namespace, 'name': name}

def _ingress(settings, repo, forwarder, lb_ip, host_port, forwarder_deps):
    """The host-side ingress of one gateway: host_ip and host_port the host dials, url() and host_path(). Without the
    forwarder the host dials lb_ip on the sandbox network directly (Linux only); forwarder_deps are the resources a
    check through the forwarder waits for besides deps (the forwarder itself, once another gateway declared it)."""
    l2_direct = settings['FORWARDER'] == 'off'
    port = 443 if l2_direct else host_port

    def url(host, path=''):
        """The URL a browser opens for a host and path: the host port, left out when it is 443."""
        return 'https://%s%s%s' % (host, '' if port == 443 else ':%d' % port, path)

    def host_path(deps, url):
        """The resources a check of url (one URL or a list, as ready_http takes) through the host port waits for:
        deps, plus the forwarder, which is ready once it listens on the host port (none without the forwarder)."""
        if l2_direct:
            return deps
        if forwarder_deps:
            return deps + forwarder_deps
        # repo is the value of cfg.repo: host_path must not capture cfg, a struct that reaches itself cannot be frozen.
        return [forwarder(repo, port, deps)]

    return struct(host_ip=lb_ip if l2_direct else '127.0.0.1', host_port=port, url=url, host_path=host_path)

def new_config(settings, repo, forwarder):
    """Returns cfg: the settings, the derived ingress values and the shared Helm flags; repo is the repository root and
    forwarder the stage function that cfg.host_path adds unless the host dials the LB IP directly."""
    # helm --wait runs inside Tilt's apply command; the 30 s default kills a slow install and leaves a pending release.
    update_settings(k8s_upsert_timeout_secs=600)

    domain = settings['SANDBOX_DOMAIN']
    sandbox = _sandbox_values(settings, repo)
    lb_ip = settings['LB_IP']
    ingress = _ingress(settings, repo, forwarder, lb_ip, int(settings['FORWARDER_HTTPS_PORT']), [])
    # A combined gateway module names the two modules it runs; every release then gets the route post-renderer.
    pair_file = 'gateways/%s/gateways.env' % settings['GATEWAY']
    pair = read_env(pair_file) if os.path.exists(pair_file) else {}

    def pin(key):
        if key not in settings:
            fail('config/settings.env has no %s' % key)
        return settings[key]

    def registry_chart(name):
        """The oci:// reference of the application chart name, in CHART_REGISTRY."""
        return pin('CHART_REGISTRY') + '/' + name

    # The helm flags of the post-renderer that gives every HTTPRoute on the sandbox Gateway the second Gateway as a
    # further parent (README.md#combined-gateways); release() adds the release namespace.
    route_parents = []
    if pair:
        route_parents = ['--post-renderer=sandbox-route-parents', '--post-renderer-args=-gateway=' + settings['GATEWAY_REF'],
                         '--post-renderer-args=-add=' + settings['GATEWAY_REF_ALT']]
        route_parents += ['--post-renderer-args=-annotate=' + a for a in pair.get('ROUTE_ANNOTATIONS', '').split(',') if a]

    return struct(
        settings=settings,
        pin=pin,
        registry_chart=registry_chart,
        repo=repo,
        cluster=settings['SANDBOX_CLUSTER'],
        context='kind-' + settings['SANDBOX_CLUSTER'],
        domain=domain,
        sandbox=sandbox,
        # The full names of the test hosts (services, web, idp, docs, grafana), each a label of the sandbox object under the domain.
        hosts=struct(**{role: label + '.' + domain for role, label in sandbox['hosts'].items()}),
        lb_ip=lb_ip,
        host_ip=ingress.host_ip,
        host_port=ingress.host_port,
        metrics_node_port=int(settings['SANDBOX_METRICS_NODE_PORT']),
        # The kind config renders two workers, always (platform/kind).
        workers=2,
        gateway_replicas=int(settings['GATEWAY_REPLICAS']),
        # The optional monitoring stage (MONITORING=on): the stack's release as {namespace, name}, else None.
        monitoring=_ref(settings['MONITORING_REF']) if settings['MONITORING'] == 'on' else None,
        # Every helm_resource of every stage uses these: --wait orders the chain, --create-namespace is safe.
        helm_flags=['--wait', '--timeout=5m', '--create-namespace'],
        host_path=ingress.host_path,
        url=ingress.url,
        # primary, or secondary for the second gateway of a combined module (secondary()).
        gateway_role='primary',
        gateway_pair=pair,
        route_parents=route_parents,
        # Set in render-plan mode, where no cluster exists: every release() adds its entry to releases.
        render_plan=settings['RENDER_PLAN'],
        releases=[],
        module='',
        module_dir='',
    )

def secondary(cfg):
    """cfg for the second gateway of a combined module: the sandbox Gateway is GATEWAY_REF_ALT, announced at
    LB_IP_ALT, and the host reaches it on its own forwarder port (LB_IP_ALT without the forwarder). Its checks through
    the host wait for the forwarder the primary declared."""
    settings = cfg.settings
    fields = {key: getattr(cfg, key) for key in dir(cfg)}
    sandbox = dict(cfg.sandbox)
    sandbox['gateway'] = _ref(settings['GATEWAY_REF_ALT'])
    ingress = _ingress(settings, cfg.repo, None, settings['LB_IP_ALT'],
                       int(settings['FORWARDER_SECONDARY_HTTPS_PORT']), ['forwarder'])
    fields.update(sandbox=sandbox, lb_ip=settings['LB_IP_ALT'], host_ip=ingress.host_ip, host_port=ingress.host_port,
                  host_path=ingress.host_path, url=ingress.url, gateway_role='secondary')
    return struct(**fields)

def with_dir(cfg, module_dir):
    """cfg for the stage in module_dir: release(), manifests() and sources_checksum() resolve paths against it."""
    fields = {key: getattr(cfg, key) for key in dir(cfg)}
    fields.update(module_dir=module_dir, module=os.path.basename(module_dir))
    return struct(**fields)
