# The e2e stage: black-box tests through the gateway, the last stage of the chain.

def e2e(cfg, module_dirs, deps):
    """Runs make test/e2e, which defines the environment and the two-step run once: the black-box packages first, the
    node-level package alone afterwards. short passes -short (skips the long tests), full runs everything, off
    registers nothing. It runs again when test/e2e/ or an e2e.env changes."""
    # Checked for every depth: a module without e2e.env fails here, also with E2E_DEPTH=off.
    env_files = []
    for module_dir in module_dirs:
        env_file = module_dir + '/e2e.env'
        if not os.path.exists(env_file):
            fail('%s has no e2e.env: every module declares its e2e environment (may be empty)' % module_dir)
        env_files.append(env_file)
    depth = cfg.settings['E2E_DEPTH']
    if depth == 'off':
        return
    s = cfg.settings
    local_resource(
        'e2e',
        cmd='make --no-print-directory test/e2e CNI=%s IDP=%s GATEWAY=%s INGRESS_MODE=%s FORWARDER=%s GO_TEST_FLAGS=%s' % (
            s['CNI'], s['IDP'], s['GATEWAY'], s['INGRESS_MODE'], s['FORWARDER'], '-short' if depth == 'short' else "''"),
        dir=cfg.repo,
        deps=[cfg.repo + '/test/e2e'] + env_files,
        resource_deps=deps,
        labels=['e2e'],
    )
