# Monitoring stage: the optional Prometheus and Grafana of MONITORING=on (README.md#monitoring).
load('../lib/config.star', 'with_dir')
load('../lib/resources.star', 'release')
load('../lib/stage.star', 'stage')

# Grafana's path on the web host; its route, its root URL and the Tilt link share it.
GRAFANA_PATH = '/grafana/'

def grafana_url(cfg, path=''):
    """The URL of Grafana (and of path under it) as a browser opens it, through the host port of cfg."""
    return cfg.url(cfg.hosts.web, GRAFANA_PATH + path)

def grafana_route(cfg):
    """The namespace and name of Grafana's HTTPRoute, which the chart names after the release."""
    return {'namespace': cfg.monitoring['namespace'], 'name': cfg.monitoring['name'] + '-grafana'}

def prometheus_selector(cfg):
    """The labels of the Prometheus pods of the stack (Cilium endpoint selector form), for a network policy that
    admits them to a metrics port."""
    return {
        'k8s:io.kubernetes.pod.namespace': cfg.monitoring['namespace'],
        'k8s:app.kubernetes.io/name': 'prometheus',
        'k8s:app.kubernetes.io/instance': cfg.monitoring['name'],
    }

def monitoring(cfg, deps):
    """kube-prometheus-stack in the namespace and under the name of MONITORING_REF, after deps; returns its release, or
    deps unchanged (nothing registered) with MONITORING=off. Grafana's route attaches to the sandbox Gateway on the web
    host, which serves it once the gateway stage has run."""
    if not cfg.monitoring:
        return deps[0] if deps else None
    cfg = with_dir(cfg, 'monitoring')
    gateway = cfg.sandbox['gateway']
    grafana = {
        'grafana.route.main.hostnames': [cfg.hosts.web],
        'grafana.route.main.parentRefs': [{'name': gateway['name'], 'namespace': gateway['namespace']}],
        'grafana.grafana\\.ini.server.root_url': grafana_url(cfg),
    }
    return stage(cfg, 'monitoring', [
        release(cfg.monitoring['name'], cfg.pin('KUBE_PROMETHEUS_STACK_CHART_REPO'), cfg.monitoring['namespace'],
                version=cfg.pin('KUBE_PROMETHEUS_STACK_CHART_VERSION'), values=['values-kube-prometheus-stack.yaml'],
                extra=['--set-json=%s=%s' % (k, encode_json(v)) for k, v in grafana.items()]),
    ], deps)
