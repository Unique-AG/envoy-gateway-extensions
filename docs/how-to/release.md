# Release

A release publishes the image `envoy-gateway-ext-authz` and the charts `envoy-gateway-ext-authz` and
`envoy-gateway-extensions` under one version, with the git tag `vX.Y.Z` and a GitHub release. Which change raises which
part of the version is in [Versioning](../reference/versioning.md); why it works this way is in
[decision 0008](../decisions/0008-release-every-artifact-under-one-version.md).

```mermaid
flowchart LR
  merge["pull requests merge to main<br/>(squash, conventional title)"] --> pr["release-please updates<br/>the release pull request"]
  pr -->|a maintainer merges it| publish["the publish workflow<br/>builds, tests, publishes"]
  publish --> tag["tag vX.Y.Z and<br/>GitHub release"]
```

## The release pull request

The `Release please` workflow (`.github/workflows/release-please.yaml`) runs on every push to `main`. release-please
reads the commit subjects since the last release, which are the pull request titles because `main` merges by squash
only, and keeps one pull request titled `chore(release): release X.Y.Z` up to date. It raises the version in
`.release-please-manifest.json` and in both `Chart.yaml` files (the lines marked `x-release-please-version`), and writes
the release notes into `CHANGELOG.md`.

Only commits that show up in the release notes start a release pull request:

| Type | Release notes section | Starts a release |
| --- | --- | --- |
| `feat` | Features | yes |
| `fix` | Bug Fixes | yes |
| `perf` | Performance Improvements | yes |
| `revert` | Reverts | yes |
| `docs`, `style`, `chore`, `refactor`, `test`, `build`, `ci` | none | no; they ship with the next release |

A commit that changes only `dev/`, `test/` or `.claude/` never counts, whatever its type. Any type with `!` after the
scope is a breaking change; while the major is 0 it raises the minor.

To release, review the release pull request like any other (the version, the notes) and merge it. The merge commit is
the release: the publish workflow sees that it changed the manifest and publishes that version.

## Changing the proposed version

release-please derives the version from the commits. To override it, for example to declare general availability with
`1.0.0`, merge a pull request that sets `"release-as": "1.0.0"` on the `.` package in `release-please-config.json`. The
release pull request then proposes that version. Remove the setting again in the next pull request, or every later
release pull request proposes the same version.

## Dependency updates

Renovate titles its pull requests `chore(deps): …`, so a dependency update does not start a release on its own and ships
with the next one. When an update must ship now, for example a security fix in the service's Go modules or its base
image, retitle the Renovate pull request to `fix(deps): …` before it merges.

## Hotfixes

There are no release branches while the major is 0: a fix goes to `main` with a `fix` title and ships as the next patch
release, together with whatever else merged since the last release. Maintaining an older minor line would need a release
branch with its own release-please target branch; that is added when a consumer needs it.

## Maintainer setup

For maintainers with admin access. Everything below is a setting, not a file; nothing is published until the first step
is done.

- Set the repository variable `PUBLISH_ARTIFACTS` to `true`. Unset or any other value, the release workflows skip every
  job and nothing leaves the repository.
- Create a GitHub App owned by the organisation, installed on this repository only, with the repository permissions
  Contents, Issues and Pull requests set to read and write. Store its client ID in the repository variable
  `RELEASE_APP_CLIENT_ID` and a private key in the repository secret `RELEASE_APP_PRIVATE_KEY`. A pull request that
  `GITHUB_TOKEN` opens starts no workflows; one the App opens does, so the release pull request gets its checks.
  Without the App the workflow falls back to `GITHUB_TOKEN`, and a maintainer closes and reopens the release pull
  request to start its checks.
- Keep `main` on squash merges only, with the pull request title as the commit subject (see
  [Repository settings](../../CONTRIBUTING.md#repository-settings)): the title is what release-please reads.
