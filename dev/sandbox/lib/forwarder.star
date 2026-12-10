# The cilium-l2 forwarder (platform/README.md#forwarder).

def forwarder(repo, host_port, probe_url, deps):
    """Docker Desktop's VM network is not routable from the host, so one Envoy container on the sandbox network
    forwards the host ports to the announced LB IP. Tilt owns it while it runs (make sandbox/forwarder/serve defines the
    container and renders its config from the settings, which reach make as environment variables). Ready when
    probe_url, a URL of the gateway module, answers through the host port. Returns its resource name."""
    local_resource(
        'forwarder',
        serve_cmd='make --no-print-directory sandbox/forwarder/serve',
        serve_dir=os.path.abspath(repo),
        readiness_probe=probe(period_secs=2, exec=exec_action([
            'curl', '--fail', '--silent', '--insecure', '--output', '/dev/null', '--max-time', '3',
            '--connect-to', '::127.0.0.1:%d' % host_port, probe_url,
        ])),
        deps=['platform/forwarder'],
        resource_deps=deps,
        labels=['gateway'],
    )
    return 'forwarder'
