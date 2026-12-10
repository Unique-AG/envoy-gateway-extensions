# Settings and cfg, the one object every stage and module gets (README.md#module-contract).

# Tilt flags for the switches, by flag name.
_SWITCHES = {'cni': 'CNI', 'idp': 'IDP', 'gateway': 'GATEWAY', 'depth': 'E2E_DEPTH'}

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
    names = ['GATEWAY=' + settings['GATEWAY'], 'IDP=' + settings['IDP'], 'GATEWAY_REF=' + settings['GATEWAY_REF'], 'SANDBOX_CA_SECRET=' + settings['SANDBOX_CA_SECRET']]
    # The host labels reach the program as the SANDBOX_HOST_* variables make exports.
    names += ['%s=%s' % (key, value) for key, value in settings.items() if key.startswith('SANDBOX_HOST_')]
    for path in str(local(args + ['sandbox/values-files'] + names, dir=repo, quiet=True, echo_off=True)).split():
        watch_file(repo + '/' + path)
    return decode_json(str(local(args + ['sandbox/values'] + names, dir=repo, quiet=True, echo_off=True)))

def new_config(settings, repo, forwarder):
    """Returns cfg: the settings, the derived ingress values and the shared Helm flags; repo is the repository root and
    forwarder the stage function that cfg.host_path adds in cilium-l2 mode."""
    # helm --wait runs inside Tilt's apply command; the 30 s default kills a slow install and leaves a pending release.
    update_settings(k8s_upsert_timeout_secs=600)

    domain = settings['SANDBOX_DOMAIN']
    sandbox = _sandbox_values(settings, repo)
    ingress_mode = settings['INGRESS_MODE']
    lb_ip = settings['LB_IP']
    # cilium-l2 without the forwarder: the host dials the LB IP on the sandbox network directly (Linux only).
    l2_direct = ingress_mode == 'cilium-l2' and settings['FORWARDER'] == 'off'
    if l2_direct:
        host_port = 443
    elif ingress_mode == 'cilium-l2':
        host_port = int(settings['FORWARDER_HTTPS_PORT'])
    else:
        host_port = int(settings['SANDBOX_HOST_PORT'])

    def pin(key):
        if key not in settings:
            fail('config/settings.env has no %s' % key)
        return settings[key]

    def registry_chart(name):
        """The oci:// reference of the application chart name, in CHART_REGISTRY."""
        return pin('CHART_REGISTRY') + '/' + name

    def host_path(deps, url):
        """The resources a check of url (one URL or a list, as ready_http takes) through the host port waits for:
        deps, plus the forwarder in cilium-l2 mode, which is ready when the first URL answers."""
        if ingress_mode != 'cilium-l2' or l2_direct:
            return deps
        probe_url = url if type(url) == 'string' else url[0]
        # repo is the value of cfg.repo: host_path must not capture cfg, a struct that reaches itself cannot be frozen.
        return [forwarder(repo, host_port, probe_url, deps)]

    return struct(
        settings=settings,
        pin=pin,
        registry_chart=registry_chart,
        repo=repo,
        cluster=settings['SANDBOX_CLUSTER'],
        context='kind-' + settings['SANDBOX_CLUSTER'],
        domain=domain,
        sandbox=sandbox,
        # The full names of the test hosts (services, web, idp, docs), each a label of the sandbox object under the domain.
        hosts=struct(**{role: label + '.' + domain for role, label in sandbox['hosts'].items()}),
        ingress_mode=ingress_mode,
        lb_ip=lb_ip,
        host_ip=lb_ip if l2_direct else '127.0.0.1',
        host_port=host_port,
        node_port=int(settings['SANDBOX_NODE_PORT']),
        metrics_node_port=int(settings['SANDBOX_METRICS_NODE_PORT']),
        worker_nodes=int(settings['WORKER_NODES']),
        gateway_replicas=int(settings['GATEWAY_REPLICAS']),
        # Every helm_resource of every stage uses these: --wait orders the chain, --create-namespace is safe.
        helm_flags=['--wait', '--timeout=5m', '--create-namespace'],
        host_path=host_path,
        # Set in render-plan mode, where no cluster exists: every release() adds its entry to releases.
        render_plan=settings['RENDER_PLAN'],
        releases=[],
        module='',
        module_dir='',
    )

def with_dir(cfg, module_dir):
    """cfg for the stage in module_dir: release(), manifests() and sources_checksum() resolve paths against it."""
    fields = {key: getattr(cfg, key) for key in dir(cfg)}
    fields.update(module_dir=module_dir, module=os.path.basename(module_dir))
    return struct(**fields)
