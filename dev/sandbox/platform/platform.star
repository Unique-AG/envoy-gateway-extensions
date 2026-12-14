# Platform stage: what every gateway needs, whatever the CNI and the gateway module (platform/README.md).
load('../lib/config.star', 'with_dir')
load('../lib/resources.star', 'release')
load('../lib/stage.star', 'stage')

def gateway_api_crds(cfg, deps):
    """The Gateway API CRDs, shared by every gateway module. k8s_yaml cannot take a URL, and Tilt does not track CRD
    conditions: this and certs-ready are the only places that call the Kubernetes client directly. The bundle is
    applied only when its sha256 is GATEWAY_API_CRDS_SHA256."""
    version = cfg.pin('GATEWAY_API_VERSION')
    url = 'https://github.com/kubernetes-sigs/gateway-api/releases/download/%s/standard-install.yaml' % version
    path = '%s/.tools/gateway-api-%s.yaml' % (cfg.repo, version)
    local_resource(
        'gateway-api-crds',
        cmd='curl --fail --silent --show-error --location --output %s %s && echo "%s  %s" | shasum -a 256 --check - && kubectl --context %s apply --server-side -f %s && kubectl --context %s wait --for=condition=Established --timeout=60s crd --all' % (
            path, url, cfg.pin('GATEWAY_API_CRDS_SHA256'), path, cfg.context, path, cfg.context),
        resource_deps=deps,
        labels=['crds'],
    )
    return 'gateway-api-crds'

# The base chart is installed twice, its namespaces part before cert-manager and its certificates part after it (the
# issuers need cert-manager's CRDs). Release namespace default: the chart creates the others itself.
def _base(cfg, name, part):
    return release(name, 'base', 'default', set={'parts': '{%s}' % part}, wait='none')

def namespaces(cfg, deps):
    """The namespaces and the dummy Secrets."""
    return stage(cfg, 'crds', [_base(cfg, 'sandbox-namespaces', 'namespaces')], deps)

def certificates(cfg, deps):
    """cert-manager, the sandbox CA and one Certificate per listener Secret; returns certs-ready."""
    ca = cfg.sandbox['ca']['secretName']
    stage(cfg, 'certs', [
        # The chart's startup check only succeeds once the webhook answers, so the issuers below are not rejected.
        release('cert-manager', cfg.pin('CERT_MANAGER_CHART_REPO'), 'cert-manager',
                version=cfg.pin('CERT_MANAGER_CHART_VERSION'), values=['certs/values.yaml']),
        _base(cfg, 'sandbox-certs', 'certificates'),
    ], deps)
    local_resource(
        'certs-ready',
        # The CA issuer is named after the CA Secret; the listener Certificates are in the Gateway's namespace.
        cmd='kubectl --context %s wait --for=condition=Ready --timeout=2m clusterissuer/%s && kubectl --context %s wait --for=condition=Ready --timeout=2m certificate --all -n %s' % (
            cfg.context, ca, cfg.context, cfg.sandbox['gateway']['namespace']),
        resource_deps=['sandbox-certs'],
        labels=['certs'],
    )
    return 'certs-ready'

def platform(cfg, deps):
    """The platform resources in install order; returns certs-ready."""
    cfg = with_dir(cfg, 'platform')
    ready = gateway_api_crds(cfg, deps)
    ready = namespaces(cfg, [ready])
    return certificates(cfg, [ready])
