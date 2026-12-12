# Guards: refuse bad settings, and any cluster or kube config but the sandbox's own.

def check_settings(settings):
    """Fails on a switch value the stages do not know."""
    if settings['E2E_DEPTH'] not in ['short', 'full', 'off']:
        fail("E2E_DEPTH must be short, full or off, got '%s'" % settings['E2E_DEPTH'])
    if settings['FORWARDER'] not in ['on', 'off']:
        fail("FORWARDER must be on or off, got '%s'" % settings['FORWARDER'])
    if settings['MONITORING'] not in ['on', 'off']:
        fail("MONITORING must be on or off, got '%s'" % settings['MONITORING'])
    if not settings['SANDBOX_DOMAIN']:
        fail('SANDBOX_DOMAIN must not be empty: every sandbox host is a name under it')

def check_cluster(cfg):
    """Tilt only ever touches the sandbox cluster, with the sandbox's own kube config, in the shape of the settings."""
    kubeconfig = os.path.abspath(cfg.repo + '/.tools/kubeconfig')
    if os.getenv('KUBECONFIG', '') != kubeconfig:
        fail('KUBECONFIG must be %s (run through make, which sets it), got "%s"' % (kubeconfig, os.getenv('KUBECONFIG', '')))
    # Helm repositories, cache and plugins stay in .tools, never in the developer's global Helm config.
    for name, path in [('HELM_REPOSITORY_CONFIG', 'helm/repositories.yaml'), ('HELM_REPOSITORY_CACHE', 'helm/cache'),
                       ('HELM_REGISTRY_CONFIG', 'helm/registry.json'), ('HELM_PLUGINS', 'helm/plugins')]:
        want = os.path.abspath(cfg.repo + '/.tools/' + path)
        if os.getenv(name, '') != want:
            fail('%s must be %s (run through make, which sets it), got "%s"' % (name, want, os.getenv(name, '')))
    if k8s_context() != cfg.context:
        fail('Kubernetes context must be %s, got %s' % (cfg.context, k8s_context()))

    # The shape is fixed when the cluster is created; the node labels of the kind config record it.
    nodes = decode_json(local('kubectl --context %s get nodes -o json' % cfg.context, quiet=True))['items']
    workers = len([n for n in nodes if 'sandbox.unique.test/pool' in n['metadata'].get('labels', {})])
    cni = nodes[0]['metadata'].get('labels', {}).get('sandbox.unique.test/cni', 'unknown') if nodes else 'unknown'
    if workers != cfg.workers or cni != cfg.settings['CNI']:
        fail('cluster has %d workers and CNI %s, run make sandbox/down first (wanted %d workers and CNI %s)' % (
            workers, cni, cfg.workers, cfg.settings['CNI']))
    # Two identity providers would both claim the IdP host, so a cluster serves the one it was created for. A cluster
    # created before the label existed records none and is let through.
    idp = nodes[0]['metadata'].get('labels', {}).get('sandbox.unique.test/idp', '') if nodes else ''
    if idp and idp != cfg.settings['IDP']:
        fail('cluster was created for IDP %s, run make sandbox/down first (wanted IDP %s; make sandbox/up defaults to %s, IDP=%s keeps this cluster)' % (
            idp, cfg.settings['IDP'], cfg.settings['UP_IDP'], idp))
