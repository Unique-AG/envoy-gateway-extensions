# The release list the Tiltfile writes in render-plan mode, for the offline static checks.

def write_render_plan(cfg):
    """In render-plan mode, writes every release that release() registered to the plan file, as JSON: what make
    static/render installs offline, so the static checks render the charts with the values Tilt passes and no second
    list of releases exists. Does nothing otherwise."""
    if not cfg.render_plan:
        return
    if not cfg.releases:
        fail('render plan: no release was registered')
    local(['tee', cfg.render_plan], stdin=encode_json(cfg.releases), quiet=True, echo_off=True)
