---
paths:
  - "dev/sandbox/**"
---

# Sandbox and modules

The module contract, the settings, the ingress and the readiness gates are defined in `dev/sandbox/README.md`.
Read it before you change a Tiltfile or a module; link to it instead of restating it.

Judgment rules:

- A new CNI, gateway or identity provider is a new folder under `dev/sandbox/cni/`, `dev/sandbox/gateways/` or
  `dev/sandbox/idps/` with the contract files. `dev/sandbox/Tiltfile` and the Makefile do not change for a module.
- A module works with the LoadBalancer address Cilium announces (`cilium-l2`), the sandbox's only ingress.
- Every switch, chart version, tool pin, and port or name the whole sandbox shares goes into
  `dev/sandbox/config/settings.env` (one `KEY=VALUE` per line, no quotes); no module hard-codes one of them. An image is pinned
  once, where it is used. A version line carries a `# renovate:` comment.
- Every install is a real Helm release with `cfg.helm_flags` (`release()` of `dev/sandbox/lib/resources.star` adds them), so
  a failed release fails the chain.
- Each stage gates the next on a readiness check that proves the behaviour (Programmed and answering HTTPS), not on
  pods merely running.
- Dummy credentials go into `dummySecrets` of `dev/sandbox/platform/base/values.yaml`, or, when only one module uses
  them, into that module's `values.yaml`; either way the value says it is not real.
- Cluster-shape keys (among them `CNI` and `IDP`, recorded in the node labels) take effect only at `make sandbox/cluster`; say so when you change one (`make sandbox/down` first).
- Only `make sandbox/up` and its host-access companions (`sandbox/idp-token`, `sandbox/ca`) default to Zitadel (`UP_IDP`); the headless targets, the suite and CI default to the mock and must stay that way.
- Isolation: the kube config and Helm repositories stay under `.tools/`; never write the global ones.
- A README or header states purpose, contract and measured facts; it does not copy resource names, ports, versions or
  file lists that the settings and the files already show.

Left to the tools:

- Charts and manifests: `make static`.
- The whole chain and the suite: `make sandbox/start` and `make test/e2e`; in CI the Sandbox · E2E workflow (labels for depth).
