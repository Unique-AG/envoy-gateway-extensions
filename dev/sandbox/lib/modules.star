# Modules: load_module() finds the folder <folder>/<name> with a Tiltfile (README.md#module-contract); cni_module(),
# idp_module() and gateway_module() build the setup() of a CNI, identity provider or gateway module.
load('stage.star', 'stage')
load('resources.star', 'ready_http')
load('../platform/dns/dns.star', 'gateway_dns', 'gateway_dns_check', 'service_host')

def load_module(kind, folder, name):
    """Returns a module's Tiltfile and its folder; an unknown name fails with the modules that exist."""
    path = '%s/%s/Tiltfile' % (folder, name)
    if not os.path.exists(path):
        # listdir lists files only, so the modules are the folders that hold a Tiltfile one level down.
        root = os.path.abspath(folder)
        available = [os.path.basename(os.path.dirname(p)) for p in listdir(folder, recursive=True)
                     if os.path.basename(p) == 'Tiltfile' and os.path.dirname(os.path.dirname(p)) == root]
        fail("unknown %s module '%s' (no %s); available: %s" % (kind, name, path, ', '.join(sorted(available))))
    return load_dynamic(path), '%s/%s' % (folder, name)

def cni_module(cfg, releases):
    """The setup(cfg) of a CNI module: registers the releases as stage cni and returns the last one. A release waits
    for its pods, so the CNI is ready when its agents and operator are; node readiness and the announced LB IP are not
    awaited (the L2 release only applies objects)."""
    return stage(cfg, 'cni', releases)

def idp_module(cfg, releases, ready_url, deps, links=None):
    """The setup(cfg, deps) of an identity provider module: registers the releases as stage idp after deps, then
    idp-ready, a ready_http() of ready_url (the key set of the identity provider, through the sandbox Gateway) that
    waits for the last release. Returns idp-ready: the identity provider answers on
    its host through the gateway. The gateway stage has gated on the host path already, so no forwarder is declared
    here. links, a list of (URL, name) pairs, are the pages of the identity provider a person opens; the Tilt UI shows
    them on idp-ready."""
    return stage(cfg, 'idp', releases + [ready_http('idp-ready', ready_url, links=links)], deps)

def gateway_module(cfg, releases, ready_url, deps, service):
    """The setup(cfg, deps) of a gateway module: registers the releases as stage gateway after deps, then
    <module>-ready, a ready_http() of ready_url through the host path.
    service is the namespace/name of the gateway's Service, which serves HTTPS on port 443 inside the cluster:
    gateway-dns makes CoreDNS answer every name under cfg.domain with it (after deps, beside the releases), and
    gateway-dns-check proves from a pod that the host of ready_url resolves to it and answers HTTPS on 443.
    Returns gateway-dns-check: the sandbox Gateway (cfg.sandbox gateway) is Programmed and answers HTTPS on the host
    port and, by a sandbox name, inside the cluster.
    In the secondary role (cfg.gateway_role, the second gateway of a combined module) the sandbox names inside the
    cluster stay with the primary: no gateway-dns, and it returns <module>-ready."""
    last = stage(cfg, 'gateway', releases, deps)
    # Offline render-plan mode has no cluster to patch or probe: only the releases matter.
    if cfg.render_plan:
        return last
    ready = cfg.module + '-ready'
    ready_http(ready, ready_url).register(cfg, 'gateway', cfg.host_path([last], ready_url))
    if cfg.gateway_role == 'secondary':
        return ready
    job = decode_yaml(read_file('platform/dns/check-job.yaml'))
    # The Job mounts the public certificate of the sandbox CA, so it runs where that Secret lives.
    job['metadata']['namespace'] = cfg.sandbox['ca']['namespace']
    job['spec']['template']['spec']['volumes'][0]['secret']['secretName'] = cfg.sandbox['ca']['secretName']
    gateway_dns(cfg, service_host(service), job, deps)
    return gateway_dns_check(cfg, service_host(service), job, ready_url, [ready, 'gateway-dns'])
