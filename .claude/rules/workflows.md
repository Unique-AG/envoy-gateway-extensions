---
paths:
  - ".github/workflows/**"
  - ".github/actions/**"
---

# Workflows and actions

The requirements for every workflow are in `CONTRIBUTING.md` (Workflow requirements); this file adds the judgment
calls.

Judgment rules:

- A `run:` step is a short `make` call, so CI and a developer run the same thing. Logic goes into a make target or
  Go under `dev/tools/`, never into inline shell or a script.
- Every workflow that runs on `pull_request` also runs on `merge_group`, so the merge queue tests the combined commit.
- Top-level `permissions` are `contents: read` or less; a job that needs more asks for it alone. Every checkout sets
  `persist-credentials: false`, every job a `timeout-minutes`, and no workflow uses `pull_request_target`.
- The end-to-end workflow (`sandbox-e2e.yaml`) reads no secret: a merge group runs in the base repository's context.
- The `ignored` list of `gatekeeper.yaml` equals the job names of `sandbox-e2e.yaml`; change both together.
- End-to-end depth is set by the labels `e2e/tests-full` (full suite) and `e2e/full` (full suite on every scenario); the merge queue always runs the full suite on every scenario.
- A job sets up Go through `.github/actions/go-setup` with a `purpose` naming what it builds, and a job that writes to
  the registry sets `cache: false`. Only a push to `main` saves an entry, so the job that builds a purpose must run there.
- A path filter is fine for checks that only concern some files; repository-wide rules (`repository-policy.yaml`)
  run without one.
- A workflow's file name is the kebab case of its `name:` (`Sandbox · Static checks` is `sandbox-static-checks.yaml`).
- One workflow per service holds its Go checks, fuzz targets and image. A Go module that is no service gets its own
  `go-<name>.yaml`, named after the last segment of its path (`go-e2e.yaml` for `test/e2e`). Job names are check
  names, so keep them when moving a job.
- A step's comment says why the step is there, never what its make target or action does.
- A workflow's header comment says what it is for and why its triggers are as they are; it does not list its jobs,
  steps, targets or tools, which the file shows.

Left to the tools:

- Actions pinned to a full commit SHA with the version as a comment: the pinned-actions workflow.
- Syntax, expressions and the shell of `run:` steps: `make static/workflows` (actionlint with shellcheck).
- File names, and each Go module in exactly one workflow's `.github/actions/go-module` step: `make policy/repo`.
