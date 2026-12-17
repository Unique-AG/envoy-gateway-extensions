# Build and contribute

For contributors who change the code, the charts or the docs. Everything runs through make, and a local sandbox tests
the gateway end to end.

- [Contributing](../CONTRIBUTING.md): propose a change, what CI checks and how reviews work.
- [Cut a release](how-to/cut-a-release.md): what starts a release, and how to merge the release pull request.
- [Sandbox](../dev/sandbox/README.md): the local kind cluster, its modules and settings, and what it has shown.
- Tests: the [test suite](../test/e2e/README.md) checks the gateway from outside, against the
  [mock services](../test/mock-services/README.md).
- [Checks](reference/checks.md): which check enforces which rule, and the command that runs it.
- [Decision records](decisions/README.md): why the repository is the way it is.
