# The in-cluster names of the sandbox: the CoreDNS rule that answers them with the gateway Service and the Job that
# checks it (platform/README.md#hostnames).

def service_host(service):
    parts = service.split('/')
    if len(parts) != 2 or not parts[0] or not parts[1]:
        fail("gateway service must be namespace/name, got '%s'" % service)
    return '%s.%s.svc.cluster.local' % (parts[1], parts[0])

# Marks the lines gateway-dns adds to the Corefile, so a rerun replaces them instead of adding more.
_DNS_MARKER = '# gateway sandbox: names under the sandbox domain answer with the gateway Service'

def gateway_dns(cfg, service_host, job, deps):
    """gateway-dns: a rewrite rule in the Corefile of kube-system/coredns that answers every name under cfg.domain
    with service_host (the rest of the Corefile stays as kind created it), then a rollout restart of CoreDNS so the
    rule is live when the resource is done. Pods then reach the gateway offline instead of a public answer such as 127.0.0.1,
    which in a pod is the pod itself. It also deletes the check Job of an earlier session: Tilt re-applies an unchanged Job as
    a no-op and would report its old result."""
    corefile = str(local(['kubectl', '--context', cfg.context, '-n', 'kube-system', 'get', 'configmap', 'coredns',
                          '-o', 'jsonpath={.data.Corefile}'], quiet=True, echo_off=True))
    lines = []
    skip = False
    for line in corefile.split('\n'):
        # The marker line and the rule line after it are the ones an earlier run added.
        if line.strip() == _DNS_MARKER:
            skip = True
            continue
        if skip:
            skip = False
            continue
        lines.append(line)
    if '.:53 {' not in lines:
        fail('gateway-dns: the CoreDNS Corefile has no ".:53 {" server block')
    # rewrite runs before the kubernetes plugin whatever its line; answer auto puts the queried name back into the answer.
    rule = 'rewrite name regex ^(.+\\.)?%s\\.$ %s answer auto' % (cfg.domain.replace('.', '\\.'), service_host)
    at = lines.index('.:53 {') + 1
    lines = lines[:at] + ['    ' + _DNS_MARKER, '    ' + rule] + lines[at:]
    patch = encode_json({'data': {'Corefile': '\n'.join(lines)}})
    if "'" in patch:
        fail('gateway-dns: the CoreDNS Corefile contains a single quote')
    kubectl = 'kubectl --context %s -n kube-system ' % cfg.context
    local_resource(
        'gateway-dns',
        cmd='kubectl --context %s -n %s delete job %s --ignore-not-found && ' % (
            cfg.context, job['metadata']['namespace'], job['metadata']['name']) +
            kubectl + "patch configmap coredns --type merge -p '%s' && " % patch.strip() +
            kubectl + 'rollout restart deployment/coredns && ' + kubectl + 'rollout status deployment/coredns --timeout=2m',
        resource_deps=deps,
        labels=['gateway'],
    )

def gateway_dns_check(cfg, service_host, job, ready_url, deps):
    """gateway-dns-check: the Job of platform/dns/check-job.yaml, with the host and path of ready_url on port 443.
    Ready when the Job has completed; a failed Job fails the run with its log line."""
    url = ready_url if type(ready_url) == 'string' else ready_url[0]
    host = url.split('/')[2].split(':')[0]
    if not host.endswith('.' + cfg.domain):
        fail('gateway-dns-check: the ready URL host %s is not under %s' % (host, cfg.domain))
    job['spec']['template']['spec']['containers'][0]['env'] = [
        {'name': 'CHECK_HOST', 'value': host},
        {'name': 'CHECK_URL', 'value': 'https://%s/%s' % (host, '/'.join(url.split('/')[3:]))},
        {'name': 'GATEWAY_SERVICE', 'value': service_host},
    ]
    k8s_yaml(encode_yaml(job))
    k8s_resource(job['metadata']['name'], resource_deps=deps, labels=['gateway'])
    return job['metadata']['name']
