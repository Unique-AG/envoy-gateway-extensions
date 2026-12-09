# Settings and cfg, the one object every stage and module gets (README.md#module-contract).
load('forwarder.star', 'forwarder')

# Tilt flags for the switches: --cni, --gateway, --depth.
_SWITCHES = {'cni': 'CNI', 'gateway': 'GATEWAY', 'depth': 'E2E_DEPTH'}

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
    flags = config.parse()
    for flag, key in _SWITCHES.items():
        settings[key] = flags.get(flag, settings[key])
    return settings

def new_config(settings, repo):
    """Returns cfg: the settings, the derived ingress values and the shared Helm flags; repo is the repository root."""
    # Helm: repositories and cache stay in .tools, never in the developer's global Helm config.
    os.putenv('HELM_REPOSITORY_CONFIG', os.path.abspath(repo + '/.tools/helm/repositories.yaml'))
    os.putenv('HELM_REPOSITORY_CACHE', os.path.abspath(repo + '/.tools/helm/cache'))
    os.putenv('HELM_REGISTRY_CONFIG', os.path.abspath(repo + '/.tools/helm/registry.json'))
    # helm --wait runs inside Tilt's apply command; the 30 s default kills a slow install and leaves a pending release.
    update_settings(k8s_upsert_timeout_secs=600)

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

    def host_path(deps):
        """The resources a check through the host port waits for: deps, plus the forwarder in cilium-l2 mode."""
        if ingress_mode != 'cilium-l2' or l2_direct:
            return deps
        return [forwarder(settings, settings['NIP_DOMAIN'], host_port, deps)]

    # host_path must not capture cfg: a struct that reaches itself cannot be frozen.
    return struct(
        settings=settings,
        pin=pin,
        repo=repo,
        cluster=settings['SANDBOX_CLUSTER'],
        context='kind-' + settings['SANDBOX_CLUSTER'],
        domain=settings['NIP_DOMAIN'],
        ingress_mode=ingress_mode,
        lb_ip=lb_ip,
        host_ip=lb_ip if l2_direct else '127.0.0.1',
        host_port=host_port,
        worker_nodes=int(settings['WORKER_NODES']),
        gateway_replicas=int(settings['GATEWAY_REPLICAS']),
        # Every helm_resource of every stage uses these: --wait orders the chain, --create-namespace is safe.
        helm_flags=['--wait', '--timeout=5m', '--create-namespace'],
        host_path=host_path,
        module='',
        module_dir='',
    )

def with_dir(cfg, module_dir):
    """cfg for the stage in module_dir: release(), manifests() and sources_checksum() resolve paths against it."""
    fields = {key: getattr(cfg, key) for key in dir(cfg)}
    fields.update(module_dir=module_dir, module=os.path.basename(module_dir))
    return struct(**fields)
