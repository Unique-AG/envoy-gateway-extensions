# Gateway sandbox on kind. The cluster exists before Tilt starts (make cluster); this file installs
# everything inside it in one strict chain: CNI -> Gateway API CRDs, namespaces, dummy Secrets ->
# cert-manager, CA, listener Certificates -> gateway -> apps. Module contract: sandbox/README.md.
version_settings(constraint='>=0.37.8', check_updates=False)

# Settings: sandbox/settings.env, with an environment variable of the same name winning.
settings = {}
for line in str(read_file('sandbox/settings.env')).splitlines():
    line = line.strip()
    if line and not line.startswith('#'):
        key, value = line.split('=', 1)
        settings[key] = os.getenv(key, value)

# Switches: a Tilt flag wins over the environment and settings.env.
config.define_string('cni')
config.define_string('gateway')
config.define_string('suite')
flags = config.parse()
cni_name = flags.get('cni', settings['CNI'])
gateway_name = flags.get('gateway', settings['GATEWAY'])
suite = flags.get('suite', settings['SUITE'])
ingress_mode = settings['INGRESS_MODE']

if ingress_mode not in ['nodeport', 'cilium-l2']:
    fail("INGRESS_MODE must be nodeport or cilium-l2, got '%s'" % ingress_mode)
if suite not in ['short', 'full', 'off']:
    fail("SUITE must be short, full or off, got '%s'" % suite)

# Pinned extensions: without a ref, ext:// resolves to whatever the shared per-user cache holds.
v1alpha1.extension_repo(
    name='default',
    url='https://github.com/tilt-dev/tilt-extensions',
    ref=settings['TILT_EXTENSIONS_REF'],
)

# Must come after extension_repo: the first ext:// load would register the unpinned default repo.
load('ext://helm_resource', 'helm_resource')

# Guards: Tilt only ever touches the sandbox cluster, with the sandbox's own kube config.
cluster = settings['SANDBOX_CLUSTER']
context = 'kind-' + cluster
kubeconfig = os.path.abspath('.tools/kubeconfig')
if os.getenv('KUBECONFIG', '') != kubeconfig:
    fail('KUBECONFIG must be %s (run through make, which sets it), got "%s"' % (kubeconfig, os.getenv('KUBECONFIG', '')))
if k8s_context() != context:
    fail('Kubernetes context must be %s, got %s' % (context, k8s_context()))

# The cluster shape is fixed when the cluster is created; the node labels of the kind config record it.
nodes = decode_json(local('kubectl --context %s get nodes -o json' % context, quiet=True))['items']
cluster_workers = len([n for n in nodes if 'sandbox.unique.test/pool' in n['metadata'].get('labels', {})])
cluster_cni = nodes[0]['metadata'].get('labels', {}).get('sandbox.unique.test/cni', 'unknown') if nodes else 'unknown'
if cluster_workers != int(settings['WORKER_NODES']) or cluster_cni != cni_name:
    fail('cluster has %d workers and CNI %s, run make down first (wanted %s workers and CNI %s)' % (
        cluster_workers, cluster_cni, settings['WORKER_NODES'], cni_name))

# Helm: repositories and cache stay in .tools, never in the developer's global Helm config.
os.putenv('HELM_REPOSITORY_CONFIG', os.path.abspath('.tools/helm/repositories.yaml'))
os.putenv('HELM_REPOSITORY_CACHE', os.path.abspath('.tools/helm/cache'))
os.putenv('HELM_REGISTRY_CONFIG', os.path.abspath('.tools/helm/registry.json'))
# helm --wait runs inside Tilt's apply command; the 30 s default kills a slow install and leaves a pending release.
update_settings(k8s_upsert_timeout_secs=600)

domain = settings['NIP_DOMAIN']
if domain != '127.0.0.1.nip.io':
    fail('NIP_DOMAIN must be 127.0.0.1.nip.io: sandbox/certs and the Kong configuration name it, got %s' % domain)
lb_ip = settings['LB_IP']
if settings['FORWARDER'] not in ['on', 'off']:
    fail("FORWARDER must be on or off, got '%s'" % settings['FORWARDER'])
# cilium-l2 without the forwarder: the host dials the LB IP on the sandbox network directly (Linux only).
l2_direct = ingress_mode == 'cilium-l2' and settings['FORWARDER'] == 'off'
host_ip = lb_ip if l2_direct else '127.0.0.1'
if l2_direct:
    host_port = 443
elif ingress_mode == 'cilium-l2':
    host_port = int(settings['FORWARDER_HTTPS_PORT'])
else:
    host_port = int(settings['SANDBOX_HOST_PORT'])

def _host_path(deps):
    """Returns the resources a gateway's readiness check waits for: the deps, plus the forwarder in cilium-l2 mode."""
    if ingress_mode != 'cilium-l2' or l2_direct:
        return deps
    if lb_ip not in str(read_file('sandbox/forwarder/envoy.yaml')):
        fail('LB_IP %s is not in sandbox/forwarder/envoy.yaml: change both together' % lb_ip)
    config_file = os.path.abspath('sandbox/forwarder/envoy.yaml')
    # Docker Desktop's VM network is not routable from the host, so one Envoy container on the sandbox
    # network forwards the host ports to the announced LB IP. Tilt owns it while it runs.
    local_resource(
        'forwarder',
        serve_cmd='docker rm --force gateway-sandbox-fwd >/dev/null 2>&1; exec docker run --rm --name gateway-sandbox-fwd --network %s -p 127.0.0.1:%s:8080 -p 127.0.0.1:%s:8443 -v %s:/etc/envoy/envoy.yaml:ro %s -c /etc/envoy/envoy.yaml --concurrency 1' % (
            settings['DOCKER_NETWORK'], settings['FORWARDER_HTTP_PORT'], settings['FORWARDER_HTTPS_PORT'], config_file, settings['FORWARDER_IMAGE']),
        readiness_probe=probe(period_secs=2, exec=exec_action([
            'curl', '--fail', '--silent', '--insecure', '--output', '/dev/null', '--max-time', '3',
            '--connect-to', '::127.0.0.1:%d' % host_port, 'https://docs.%s:%d/' % (domain, host_port),
        ])),
        deps=['sandbox/forwarder/envoy.yaml'],
        resource_deps=deps,
        labels=['gateway'],
    )
    return ['forwarder']

# Passed to every module.
ctx = {
    'settings': settings,
    'cluster': cluster,
    'context': context,
    'domain': domain,
    'ingress_mode': ingress_mode,
    'lb_ip': lb_ip,
    'host_ip': host_ip,
    'host_port': host_port,
    'worker_nodes': int(settings['WORKER_NODES']),
    'gateway_replicas': int(settings['GATEWAY_REPLICAS']),
    # Every helm_resource of every module uses these: --wait orders the chain, --create-namespace is safe.
    'helm_flags': ['--wait', '--timeout=5m', '--create-namespace'],
    'host_path': _host_path,
}

def _load_module(kind, name):
    path = 'sandbox/modules/%s/%s/Tiltfile' % (kind, name)
    if not os.path.exists(path):
        available = [os.path.basename(p) for p in listdir('sandbox/modules/' + kind)]
        fail("unknown %s module '%s'; available: %s" % (kind, name, ', '.join(available)))
    return load_dynamic(path)

def _objects(docs):
    """k8s_resource object selectors (name:kind[:namespace]) of parsed manifests."""
    out = []
    for doc in docs:
        selector = '%s:%s' % (doc['metadata']['name'], doc['kind'].lower())
        if doc['metadata'].get('namespace'):
            selector += ':' + doc['metadata']['namespace']
        out.append(selector)
    return out

# 1. CNI: ready means pods can network.
cni = _load_module('cni', cni_name)
cni_ready = cni['setup'](dict(ctx, module_dir='sandbox/modules/cni/' + cni_name))

# 2. Gateway API CRDs (shared by every gateway module) and the namespaces and dummy Secrets they need.
# k8s_yaml cannot take a URL, and Tilt does not track CRD conditions: this and certs-ready are the only
# places that call the Kubernetes client directly.
# The bundle is applied only when its sha256 is GATEWAY_API_CRDS_SHA256.
crds_url = 'https://github.com/kubernetes-sigs/gateway-api/releases/download/%s/standard-install.yaml' % settings['GATEWAY_API_VERSION']
crds_file = '.tools/gateway-api-%s.yaml' % settings['GATEWAY_API_VERSION']
local_resource(
    'gateway-api-crds',
    cmd='curl --fail --silent --show-error --location --output %s %s && echo "%s  %s" | shasum -a 256 --check - && kubectl --context %s apply --server-side -f %s && kubectl --context %s wait --for=condition=Established --timeout=60s crd --all' % (
        crds_file, crds_url, settings['GATEWAY_API_CRDS_SHA256'], crds_file, context, crds_file, context),
    resource_deps=[cni_ready],
    labels=['crds'],
)
namespaces = decode_yaml_stream(read_file('sandbox/namespaces.yaml')) + decode_yaml_stream(read_file('sandbox/fixtures/dummy-secrets.yaml'))
k8s_yaml(encode_yaml_stream(namespaces))
k8s_resource(new_name='sandbox-namespaces', objects=_objects(namespaces), resource_deps=['gateway-api-crds'], labels=['crds'])

# 3. cert-manager, the sandbox CA and one Certificate per listener Secret of the Kong configuration.
# The chart's startup check only succeeds once the webhook answers, so the issuers below are not rejected.
helm_resource(
    'cert-manager',
    'oci://quay.io/jetstack/charts/cert-manager',
    namespace='cert-manager',
    release_name='cert-manager',
    flags=['--version=' + settings['CERT_MANAGER_CHART_VERSION'], '--values=sandbox/certs/values.yaml'] + ctx['helm_flags'],
    deps=['sandbox/certs/values.yaml'],
    resource_deps=['sandbox-namespaces'],
    pod_readiness='wait',
    labels=['certs'],
)
certs = decode_yaml_stream(read_file('sandbox/certs/issuers.yaml')) + decode_yaml_stream(read_file('sandbox/certs/certificates.yaml'))
k8s_yaml(encode_yaml_stream(certs))
k8s_resource(new_name='sandbox-certs', objects=_objects(certs), resource_deps=['cert-manager'], labels=['certs'])
local_resource(
    'certs-ready',
    cmd='kubectl --context %s wait --for=condition=Ready --timeout=2m clusterissuer/sandbox-ca && kubectl --context %s wait --for=condition=Ready --timeout=2m certificate --all -n system' % (context, context),
    resource_deps=['sandbox-certs'],
    labels=['certs'],
)

# 4. Gateway: ready means system/sandbox-gateway is Programmed and answers HTTPS on the host port.
gateway = _load_module('gateway', gateway_name)
gateway_ready = gateway['setup'](dict(ctx, module_dir='sandbox/modules/gateway/' + gateway_name), ['certs-ready'])

# 5. Apps: always attach to system/sandbox-gateway, so they never depend on the gateway choice.
apps = load_dynamic('sandbox/apps/Tiltfile')
apps_ready = apps['setup'](dict(ctx, module_dir='sandbox/apps'), [gateway_ready])

def _env_file(path):
    env = {}
    if os.path.exists(path):
        for line in str(read_file(path)).splitlines():
            line = line.strip()
            if line and not line.startswith('#'):
                key, value = line.split('=', 1)
                env[key] = value
    return env

# Environment of the suite stage: the same values make test computes. Module suite.env files add to it;
# comma lists are joined, other keys: the gateway module wins.
suite_env = {
    'GATEWAY_DOMAIN': domain,
    'GATEWAY_PORT': str(host_port),
    'GATEWAY_FALLBACK_ADDR': '%s:%d' % (host_ip, host_port),
    'SUITE_INGRESS_MODE': ingress_mode,
    'SUITE_KUBE_CONTEXT': context,
    'GATEWAY_CA_SECRET': 'cert-manager/sandbox-ca',
}
if l2_direct:
    # nip.io names resolve to 127.0.0.1, where nothing listens without the forwarder.
    suite_env['GATEWAY_ADDR'] = '%s:%d' % (lb_ip, host_port)
for module_env in [
    _env_file('sandbox/modules/cni/%s/suite.env' % cni_name),
    _env_file('sandbox/modules/gateway/%s/suite.env' % gateway_name),
]:
    for key, value in module_env.items():
        if key in ['SUITE_CAPABILITIES', 'SUITE_KNOWN_FINDINGS'] and suite_env.get(key):
            value = suite_env[key] + (',' + value if value else '')
        suite_env[key] = value
if suite_env.get('GATEWAY_METRICS_PATH'):
    suite_env['GATEWAY_METRICS_URL'] = 'http://127.0.0.1:%s%s' % (settings['SANDBOX_METRICS_HOST_PORT'], suite_env.pop('GATEWAY_METRICS_PATH'))

# 6. Suite: black-box tests through the gateway, the last stage of the chain. short skips the long tests
# (go test -short); full runs everything, the node-level tests separately and last because they restart, kill
# and drain pods and must not run in parallel with the others. It runs again when testsuite/ changes.
if suite != 'off':
    if suite == 'short':
        suite_cmd = 'go test -count=1 -short ./...'
    else:
        suite_cmd = "go test -count=1 -timeout 60m -skip '^TestT3[4-8]' ./... && go test -count=1 -timeout 60m ./nodelevel/"
    local_resource(
        'suite',
        cmd=suite_cmd,
        dir='testsuite',
        env=suite_env,
        deps=['testsuite'],
        resource_deps=[apps_ready],
        labels=['suite'],
    )
