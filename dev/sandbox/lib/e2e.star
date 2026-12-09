# The e2e stage: black-box tests through the gateway, the last stage of the chain.
load('config.star', 'read_env')

def e2e_env(cfg, module_dirs):
    """The same values make test/e2e computes; the modules' e2e.env files add to them (comma lists are joined,
    other keys: the last module, the gateway, wins)."""
    env = {
        'GATEWAY_DOMAIN': cfg.domain,
        'GATEWAY_PORT': str(cfg.host_port),
        'GATEWAY_FALLBACK_ADDR': '%s:%d' % (cfg.host_ip, cfg.host_port),
        'E2E_INGRESS_MODE': cfg.ingress_mode,
        'E2E_KUBE_CONTEXT': cfg.context,
        'GATEWAY_CA_SECRET': 'cert-manager/sandbox-ca',
    }
    if cfg.host_ip != '127.0.0.1':
        # cilium-l2 without the forwarder: nip.io names resolve to 127.0.0.1, where nothing listens.
        env['GATEWAY_ADDR'] = '%s:%d' % (cfg.host_ip, cfg.host_port)
    for module_dir in module_dirs:
        for key, value in read_env(module_dir + '/e2e.env').items():
            if key in ['E2E_CAPABILITIES', 'E2E_KNOWN_FINDINGS'] and env.get(key):
                value = env[key] + (',' + value if value else '')
            env[key] = value
    if env.get('GATEWAY_METRICS_PATH'):
        env['GATEWAY_METRICS_URL'] = 'http://127.0.0.1:%s%s' % (cfg.settings['SANDBOX_METRICS_HOST_PORT'], env.pop('GATEWAY_METRICS_PATH'))
    return env

def e2e(cfg, module_dirs, deps):
    """short skips the long tests (go test -short); full runs everything, the node-level tests separately and last
    because they restart, kill and drain pods and must not run in parallel with the others; off registers nothing.
    It runs again when test/e2e/ changes."""
    # Built for every depth: a module without e2e.env fails here, also with E2E_DEPTH=off.
    env = e2e_env(cfg, module_dirs)
    depth = cfg.settings['E2E_DEPTH']
    if depth == 'off':
        return
    if depth == 'short':
        cmd = 'go test -count=1 -short ./...'
    else:
        cmd = "go test -count=1 -timeout 60m -skip '^TestT3[4-8]' ./... && go test -count=1 -timeout 60m ./nodelevel/"
    local_resource(
        'e2e',
        cmd=cmd,
        dir=cfg.repo + '/test/e2e',
        env=env,
        deps=[cfg.repo + '/test/e2e'],
        resource_deps=deps,
        labels=['e2e'],
    )
