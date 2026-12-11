# stage() registers a list of resources in order with one label; a resource without after= waits for the one before it.

def stage(cfg, label, resources, deps=[]):
    """Registers the resources (None entries are skipped) in order with label; each waits for its after= or else
    for the one before it, the first for deps. Returns the name of the last one."""
    previous = deps
    last = None
    for resource in resources:
        if resource == None:
            continue
        resource.register(cfg, label, resource.after if resource.after != None else previous)
        previous = [resource.name]
        last = resource.name
    return last
