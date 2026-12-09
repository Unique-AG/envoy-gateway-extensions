# Contributing

Thank you for your interest in `envoy-gateway-extensions`. This document describes how to propose changes and which requirements a pull request must meet.

## Development

The repository contains extensions for Envoy Gateway. The first extension is an external authorization service written in Go. Test your changes before you request a review. GitHub Actions run the repository checks on every pull request.

Run the checks the workflows run before you push:

- Go code: `make lint vet unit cover vuln tidy-check`. `make lint-fix` applies the formatters.
- Sandbox, charts, manifests or workflows: `make static`.
- Any change: `make scan-identifiers`. The repository is public; the scan fails on internal registry hosts, company domains, infrastructure paths, issue keys or real project IDs (patterns in `.github/identifier-denylist.txt`). Use the sandbox's neutral values instead.
- Gateway behaviour: `make cluster && make ci && make test` (see [sandbox/README.md](./sandbox/README.md)).
- Whether a change starts the end-to-end run: `make e2e-changed BASE=origin/main`.

Do not lower a coverage floor or add a linter exclusion without a reason. A linter exclusion carries its reason in a comment next to it (`.golangci.yml`, `.kube-linter.yaml` annotations, `.yamllint.yaml`, `.github/zizmor.yml`).

## Pull requests

All submissions require review, including submissions by project members. Open a pull request against `main` for every change. See [GitHub Help](https://help.github.com/articles/about-pull-requests/) for more information on pull requests.

### Title convention

Pull request titles follow [Conventional Commits](https://www.conventionalcommits.org/). A scope is required.

Example: `feat(authz): add token validation`

The `Gatekeeper` workflow validates the title.

### End-to-end runs and labels

A pull request that touches the sandbox, the sandbox server, the suite, the `Makefile` or the end-to-end workflow gets one
short end-to-end run (`nodeport`, 2 workers). Two labels, set by anyone with triage or write access, ask for more, each on
its own axis:

| Label | Adds |
| --- | --- |
| `e2e/tests-full` | the full suite, including the node-level tests that restart, kill and drain pods |
| `e2e/setups-all` | every setup: `nodeport` and `cilium-l2`, each with 1 and 2 workers |

Use `e2e/tests-full` for a change to the tests or to what they exercise, and `e2e/setups-all` for a change to a topology or
to the Cilium setup. The labels stay on the pull request, so every push runs what they ask for; remove them to go back to the
short run. The merge queue always runs both axes on the combined commit before a pull request merges, so a pull request can
be reviewed and queued after the short run. A run that fails in the queue removes the pull request from it; check the
diagnostics artifact of the failed leg, fix the cause and queue the pull request again.

The `Sandbox e2e` check is the one end-to-end check that always reports, also when no cluster was needed. Every workflow
that runs on `pull_request` also runs on `merge_group`.

### Checklist

Complete the checklist in the [pull request template](./.github/pull_request_template.md) before you request a review.

## Workflow requirements

Pin every action reference in a workflow to a full commit SHA. Add the version as a comment after the SHA.

Example: `uses: actions/checkout@<sha> # v7.0.1`

The `GitHub · Policies · Verify · Pinned Actions` workflow enforces this requirement.

Set the top-level `permissions` to `contents: read` or less and grant more only to the job that needs it. Set `persist-credentials: false` on every checkout. Trigger on `pull_request` (and `merge_group` for the checks of the merge queue), never on `pull_request_target`. The end-to-end workflow must not read any secret: a merge group runs in the context of the base repository. Give every job a `timeout-minutes`. `actionlint` and `zizmor` check the workflows (`make workflow-lint`).

## Repository settings

For maintainers with admin access. The merge queue and the checks it waits for are repository settings, not files:

- Labels `e2e/tests-full` (colour `d93f0b`, description "Sandbox e2e: run the full suite, including the node-level disruption tests") and `e2e/setups-all` (colour `1d76db`, description "Sandbox e2e: run every setup (nodeport and cilium-l2, 1 and 2 workers)").
- In the ruleset of `main`: turn on "Require merge queue" with merge method squash, build concurrency 2, group size 1 to 5, "Only merge non-failing pull requests", a minimum of 1 pull request and a status check timeout of 90 minutes.
- In the same ruleset, require the checks `gatekeeper` and `Sandbox e2e`, both from GitHub Actions. Do not require the leg names (`Sandbox e2e · <mode> · workers <n>`): they change with the labels.
- Without the queue the two labels still work on pull requests, but nothing runs the full suite on every merge; the nightly run on `main` is then the only full run.

## Dependencies

Renovate is the only tool that updates dependencies. Do not update them manually. The configuration is in [`.github/renovate.json5`](./.github/renovate.json5).

## Security

Report security issues as described in the [security policy](./SECURITY.md).

## Code of conduct

All contributors are expected to follow the [Code of Conduct](./CODE_OF_CONDUCT.md).
