# The cilium-l2 forwarder (platform/README.md#forwarder).

def forwarder(repo, host_port, deps):
    """Docker Desktop's VM network is not routable from the host, so one Envoy container on the sandbox network
    forwards the host ports to the announced LB IP. Tilt owns it while it runs (make sandbox/forwarder/serve defines the
    container and renders its config from the settings, which reach make as environment variables). Ready while it
    accepts connections on the host port; the gateway's ready check behind it proves the path end to end, so a gateway
    pod a node-level test kills does not fail the forwarder. Returns its resource name."""
    local_resource(
        'forwarder',
        serve_cmd='make --no-print-directory sandbox/forwarder/serve',
        serve_dir=os.path.abspath(repo),
        readiness_probe=probe(period_secs=2, tcp_socket=tcp_socket_action(host_port, host='127.0.0.1')),
        deps=['platform/forwarder'],
        resource_deps=deps,
        labels=['gateway'],
    )
    return 'forwarder'
