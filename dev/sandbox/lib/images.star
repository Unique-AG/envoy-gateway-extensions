# The images Tilt builds from this repository, defined once for every stage that installs them.

def build_mock_services(cfg):
    """Builds the mock-services image from test/mock-services/ under the name MOCK_SERVICES_IMAGE. The identity
    provider module and the workloads each install a release of it with image=, so Tilt must know the image once, before
    either stage."""
    source = cfg.repo + '/test/mock-services'
    docker_build(cfg.pin('MOCK_SERVICES_IMAGE'), source, dockerfile=source + '/Dockerfile')
