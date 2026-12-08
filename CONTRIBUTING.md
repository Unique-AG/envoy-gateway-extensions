# Contributing

We rely on you to test your changes sufficiently (GitHub Actions will ensure you did).

## Pull Requests

All submissions, including submissions by project members, require review. We use GitHub pull requests for this purpose. Consult [GitHub Help](https://help.github.com/articles/about-pull-requests/) for more information on using pull requests.

### Pull request titles

PR titles follow [Conventional Commits](https://www.conventionalcommits.org/) and a scope is required, e.g. `feat(authz): add token validation`. The `Gatekeeper` workflow checks this.

### Pinned actions

Every action reference in a workflow is pinned to a full commit SHA with a version comment, e.g. `uses: actions/checkout@<sha> # v7.0.1`. The `GitHub · Policies · Verify · Pinned Actions` workflow checks this.

### Dependencies

Dependencies are updated by Renovate only (see [`.github/renovate.json5`](./.github/renovate.json5)). Do not bump them by hand in a feature PR.

## Pull Request Template
Double check this contribution guide vs. the Pull Request Checklist to ensure you forgot no steps to make a sparkling contribution ✨ Thank you 🎉
