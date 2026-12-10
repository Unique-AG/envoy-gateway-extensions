# Values a module derives before it declares its releases.
load('resources.star', 'module_path')

def capped_replicas(cfg):
    """cfg.gateway_replicas, capped at the worker count: a required anti-affinity leaves a Pending pod (and a
    timed-out helm --wait) when replicas exceed workers."""
    if cfg.gateway_replicas <= cfg.worker_nodes:
        return cfg.gateway_replicas
    print('%s: gateway replicas capped from %d to %d (WORKER_NODES=%d, one pod per worker)' % (
        cfg.module, cfg.gateway_replicas, cfg.worker_nodes, cfg.worker_nodes))
    return cfg.worker_nodes

def sources_checksum(cfg, files, extra=[]):
    """A short checksum of the files (relative to the stage's folder) and the extra strings, for a pod-template
    annotation that rolls pods which read ConfigMaps only at start when one of their sources changes."""
    paths = [module_path(cfg.module_dir, f) for f in files]
    sums = str(local(['shasum', '-a', '256'] + paths, quiet=True, echo_off=True)).strip().split('\n')
    return '-'.join([line.split(' ')[0][:16] for line in sums] + extra)
