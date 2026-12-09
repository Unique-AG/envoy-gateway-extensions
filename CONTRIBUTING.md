# Contributing

Thank you for your interest in `envoy-gateway-extensions`. This document describes how to propose changes and which requirements a pull request must meet.

## Development

The repository contains extensions for Envoy Gateway. The first extension is an external authorization service written in Go. Test your changes before you request a review. GitHub Actions run the repository checks on every pull request.

Run the checks the workflows run before you push:

- Go code: `make lint vet unit cover vuln tidy-check`. `make lint-fix` applies the formatters.
- Sandbox, charts, manifests or workflows: `make static`.
- Any change: `make scan-identifiers`. The repository is public; the scan fails on internal registry hosts, company domains, infrastructure paths, issue keys or real project IDs (patterns in `.github/identifier-denylist.txt`). Use the sandbox's neutral values instead.
- Gateway behaviour: `make cluster && make ci && make test` (see [sandbox/README.md](./sandbox/README.md)).

Do not lower a coverage floor or add a linter exclusion without a reason. A linter exclusion carries its reason in a comment next to it (`.golangci.yml`, `.kube-linter.yaml` annotations, `.yamllint.yaml`, `.github/zizmor.yml`).

## Pull requests

All submissions require review, including submissions by project members. Open a pull request against `main` for every change. See [GitHub Help](https://help.github.com/articles/about-pull-requests/) for more information on pull requests.

### Title convention

Pull request titles follow [Conventional Commits](https://www.conventionalcommits.org/). A scope is required.

Example: `feat(authz): add token validation`

The `Gatekeeper` workflow validates the title.

### Checklist

Complete the checklist in the [pull request template](./.github/pull_request_template.md) before you request a review.

## Workflow requirements

Pin every action reference in a workflow to a full commit SHA. Add the version as a comment after the SHA.

Example: `uses: actions/checkout@<sha> # v7.0.1`

The `GitHub · Policies · Verify · Pinned Actions` workflow enforces this requirement.

Set the top-level `permissions` to `contents: read` or less and grant more only to the job that needs it. Set `persist-credentials: false` on every checkout. Trigger on `pull_request`, never on `pull_request_target`. Give every job a `timeout-minutes`. `actionlint` and `zizmor` check the workflows (`make workflow-lint`).

## Dependencies

Renovate is the only tool that updates dependencies. Do not update them manually. The configuration is in [`.github/renovate.json5`](./.github/renovate.json5).

## Security

Report security issues as described in the [security policy](./SECURITY.md).

## Code of conduct

All contributors are expected to follow the [Code of Conduct](./CODE_OF_CONDUCT.md).
