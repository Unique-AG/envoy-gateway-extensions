# The images Tilt builds from this repository, defined once for every stage that installs them.

def build_mock_services(cfg):
    """Builds the mock-services image from test/mock-services/ under the name MOCK_SERVICES_IMAGE. The identity
    provider module and the workloads each install a release of it with image=, so Tilt must know the image once, before
    either stage."""
    source = cfg.repo + '/test/mock-services'
    docker_build(cfg.pin('MOCK_SERVICES_IMAGE'), source, dockerfile=source + '/Dockerfile')

def build_ext_authz(cfg):
    """Builds the ext-authz image from services/ext-authz/ under the name EXT_AUTHZ_IMAGE. Only the Envoy Gateway module
    installs it, so that module calls this once from its setup."""
    source = cfg.repo + '/services/ext-authz'
    docker_build(cfg.pin('EXT_AUTHZ_IMAGE'), source, dockerfile=source + '/Dockerfile')
