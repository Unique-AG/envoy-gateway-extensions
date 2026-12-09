---
paths:
  - "/sandbox/**"
  - "Tiltfile"
---

# Sandbox and modules

The module contract, the settings, both ingress modes and the readiness gates are defined in `sandbox/README.md`.
Read it before you change a Tiltfile or a module; link to it instead of restating it.

Judgment rules:

- A new CNI or gateway is a new folder under `sandbox/modules/cni/` or `sandbox/modules/gateway/` with the contract
  files. The root `Tiltfile` and the Makefile do not change for a module.
- A module supports both ingress modes (`nodeport` and `cilium-l2`) or fails clearly in `setup` for the one it lacks.
- Every switch, version and port goes into `sandbox/settings.env` (one `KEY=VALUE` per line, no quotes); no module
  hard-codes a version, cluster name or port. A version line carries a `# renovate:` comment.
- Every install is a real `helm_resource` with the `helm_flags` of the context, so a failed release fails the chain.
- Each stage gates the next on a readiness check that proves the behaviour (Programmed and answering HTTPS), not on
  pods merely running.
- Dummy credentials go into `sandbox/fixtures/dummy-secrets.yaml`, and the value says it is not real.
- Cluster-shape keys take effect only at `make cluster`; say so when you change one (`make down` first).
- Isolation: the kube config and Helm repositories stay under `.tools/`; never write the global ones.

Left to the tools:

- Charts and manifests: `make static` (helm lint, kubeconform, kube-linter, yamllint, image pins).
- The whole chain and the suite: `make ci` and `make test`; in CI the Sandbox · E2E workflow (labels for depth).
