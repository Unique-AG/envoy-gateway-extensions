# Module selection: a module is the folder <folder>/<name> with a Tiltfile (README.md#module-contract).

def load_module(kind, folder, name):
    """Returns a module's Tiltfile and its folder; an unknown name fails with the modules that exist."""
    path = '%s/%s/Tiltfile' % (folder, name)
    if not os.path.exists(path):
        # listdir lists files only, so the modules are the folders that hold a Tiltfile one level down.
        root = os.path.abspath(folder)
        available = [os.path.basename(os.path.dirname(p)) for p in listdir(folder, recursive=True)
                     if os.path.basename(p) == 'Tiltfile' and os.path.dirname(os.path.dirname(p)) == root]
        fail("unknown %s module '%s' (no %s); available: %s" % (kind, name, path, ', '.join(sorted(available))))
    return load_dynamic(path), '%s/%s' % (folder, name)
