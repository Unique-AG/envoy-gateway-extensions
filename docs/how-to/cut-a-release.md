# Cut a release

A release is a version `X.Y.Z` with a git tag `vX.Y.Z` and a GitHub release. You make one by merging the release pull
request. Why every artifact shares one version is in
[decision 0008](../decisions/0008-release-every-artifact-under-one-version.md).

## What starts a release

release-please reads the titles of the merged pull requests. It keeps one pull request titled
`chore(release): release X.Y.Z` up to date, with the new version and the release notes. Only some types start one:

| Type | Release notes section | Starts a release |
| --- | --- | --- |
| `feat` | Features | yes |
| `fix` | Bug Fixes | yes |
| `perf` | Performance Improvements | yes |
| `revert` | Reverts | yes |
| `docs`, `style`, `chore`, `refactor`, `test`, `build`, `ci` | none | no; they ship with the next release |

- A `!` after the scope marks a breaking change. While the major version is 0, it raises the minor version.
- A change only to `dev/`, `test/` or `.claude/` never counts, whatever its type.
- The allowed types and scopes are in the [title convention](../../CONTRIBUTING.md#title-convention).

## Review and merge the release pull request

1. Check the proposed version and the release notes.
2. Review it like any other pull request, then merge it. The merge commit is the release.
3. The release workflow builds, scans and tests the artifacts, then publishes them.
4. It asks a reviewer twice: once to publish the artifacts, once to create the tag and the GitHub release.

5. The documentation site gets the release as a frozen version, next to `next`, which follows `main`
   ([site](https://unique-ag.github.io/envoy-gateway-extensions/)).

The release merge publishes no snapshot. If the release run stops at its plan, nothing was published. See the
[publishing notes](../../.github/PUBLISHING.md#when-a-publication-fails).

## Change the proposed version

release-please derives the version from the commits. To choose another one, for example `1.0.0`:

1. Merge a pull request that sets `"release-as": "1.0.0"` on the `.` package in `release-please-config.json`.
2. The release pull request now proposes that version.
3. Remove the setting in the next pull request. Otherwise every later release proposes the same version.

## Dependency updates

Renovate titles its pull requests `chore(deps): …`. An update alone starts no release; it ships with the next one. When
an update must ship now, such as a security fix, retitle its pull request to `fix(deps): …` before it merges.

## Hotfixes

There are no release branches while the major version is 0. A fix goes to `main` with a `fix` title. It ships as the
next patch release, with everything else merged since the last release.

Maintainers: see the [publishing notes](../../.github/PUBLISHING.md) in the repository for the pipeline, the
approvals and what to do when a run fails.
