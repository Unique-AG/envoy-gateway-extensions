# The cilium-l2 forwarder (platform/README.md#forwarder).

def forwarder(settings, domain, host_port, deps):
    """Docker Desktop's VM network is not routable from the host, so one Envoy container on the sandbox network
    forwards the host ports to the announced LB IP. Tilt owns it while it runs. Returns its resource name."""
    s = settings
    config_file = 'platform/forwarder/envoy.yaml'
    if s['LB_IP'] not in str(read_file(config_file)):
        fail('LB_IP %s is not in %s: change both together' % (s['LB_IP'], config_file))
    local_resource(
        'forwarder',
        serve_cmd='docker rm --force gateway-sandbox-fwd >/dev/null 2>&1; exec docker run --rm --name gateway-sandbox-fwd --network %s -p 127.0.0.1:%s:8080 -p 127.0.0.1:%s:8443 -v %s:/etc/envoy/envoy.yaml:ro %s -c /etc/envoy/envoy.yaml --concurrency 1' % (
            s['DOCKER_NETWORK'], s['FORWARDER_HTTP_PORT'], s['FORWARDER_HTTPS_PORT'], os.path.abspath(config_file), s['FORWARDER_IMAGE']),
        readiness_probe=probe(period_secs=2, exec=exec_action([
            'curl', '--fail', '--silent', '--insecure', '--output', '/dev/null', '--max-time', '3',
            '--connect-to', '::127.0.0.1:%d' % host_port, 'https://docs.%s:%d/' % (domain, host_port),
        ])),
        deps=[config_file],
        resource_deps=deps,
        labels=['gateway'],
    )
    return 'forwarder'
