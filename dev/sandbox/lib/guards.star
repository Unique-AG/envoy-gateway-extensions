# Guards: refuse bad settings, and any cluster or kube config but the sandbox's own.

def check_settings(settings):
    """Fails on a switch value the stages do not know."""
    if settings['E2E_DEPTH'] not in ['short', 'full', 'off']:
        fail("E2E_DEPTH must be short, full or off, got '%s'" % settings['E2E_DEPTH'])
    if settings['INGRESS_MODE'] not in ['nodeport', 'cilium-l2']:
        fail("INGRESS_MODE must be nodeport or cilium-l2, got '%s'" % settings['INGRESS_MODE'])
    if settings['FORWARDER'] not in ['on', 'off']:
        fail("FORWARDER must be on or off, got '%s'" % settings['FORWARDER'])
    if settings['NIP_DOMAIN'] != '127.0.0.1.nip.io':
        fail('NIP_DOMAIN must be 127.0.0.1.nip.io: platform/certs and the Kong configuration name it, got %s' % settings['NIP_DOMAIN'])

def check_cluster(cfg):
    """Tilt only ever touches the sandbox cluster, with the sandbox's own kube config, in the shape of the settings."""
    kubeconfig = os.path.abspath(cfg.repo + '/.tools/kubeconfig')
    if os.getenv('KUBECONFIG', '') != kubeconfig:
        fail('KUBECONFIG must be %s (run through make, which sets it), got "%s"' % (kubeconfig, os.getenv('KUBECONFIG', '')))
    if k8s_context() != cfg.context:
        fail('Kubernetes context must be %s, got %s' % (cfg.context, k8s_context()))

    # The shape is fixed when the cluster is created; the node labels of the kind config record it.
    nodes = decode_json(local('kubectl --context %s get nodes -o json' % cfg.context, quiet=True))['items']
    workers = len([n for n in nodes if 'sandbox.unique.test/pool' in n['metadata'].get('labels', {})])
    cni = nodes[0]['metadata'].get('labels', {}).get('sandbox.unique.test/cni', 'unknown') if nodes else 'unknown'
    if workers != cfg.worker_nodes or cni != cfg.settings['CNI']:
        fail('cluster has %d workers and CNI %s, run make sandbox/down first (wanted %d workers and CNI %s)' % (
            workers, cni, cfg.worker_nodes, cfg.settings['CNI']))
