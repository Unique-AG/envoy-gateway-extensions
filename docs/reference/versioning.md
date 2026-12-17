# Versioning

Every release carries one version, `X.Y.Z`, on everything it ships:

- the git tag `vX.Y.Z`
- the GitHub release
- the image `envoy-gateway-ext-authz` (tag `X.Y.Z`, without the `v`)
- the chart `envoy-gateway-ext-authz` (`version` and `appVersion` both `X.Y.Z`)
- the chart `envoy-gateway-extensions` (`version` and `appVersion` both `X.Y.Z`)

Know one of these and you know all of them. Why there is one version for everything is in
[decision 0008](../decisions/0008-release-every-artifact-under-one-version.md).

The version follows [Semantic Versioning 2.0.0](https://semver.org/spec/v2.0.0.html), read against the public interface
below. **The largest change in any artifact decides the version of all.** A renamed chart value makes a breaking
release, even if the rest only fixes the service.

The documentation site at <https://unique-ag.github.io/envoy-gateway-extensions/> has one version per release, named
`X.Y.Z` like the release, and a version `next` that follows `main`. A release version is built from its tag and never
changes afterwards. Snapshots have no documentation version.

## Before and after general availability

| Phase | Breaking change | Feature | Fix |
| --- | --- | --- | --- |
| `0.y.z`, from `0.1.0` until general availability | raises the minor (`0.3.1` to `0.4.0`) | raises the patch | raises the patch |
| `1.0.0` and later | raises the major | raises the minor | raises the patch |

While the major is 0, a raised minor means something breaks. A raised patch is always safe to take. A range such as
`~0.4.0` in Helm keeps you on compatible releases.

The major stays 0 until the maintainers declare general availability. They then set the next version to `1.0.0`
([how](../how-to/cut-a-release.md#change-the-proposed-version)). From then on the full rules apply.

## The public interface

A change is breaking when a consumer who changes nothing gets one of these:

- a failed install or upgrade
- a different decision for the same request
- a broken dashboard or alert

The table names what counts, per artifact.

| Interface | Breaking | Feature | Fix |
| --- | --- | --- | --- |
| Service configuration file: keys, types, defaults, required keys, validation | a key is removed, renamed or changes its type; an optional key becomes required; a default changes what the service does; a file that was accepted is rejected | a new optional key whose default keeps today's behaviour | the service handles a key as its reference already says |
| Environment variables of the service (the secrets) | a variable is removed or renamed, or its value format changes | a new optional variable | |
| Command line, ports and health endpoints | a flag, a port or a health path is removed, renamed or moved | a new flag or endpoint | |
| Metric names, label names and units | a metric or label is removed or renamed, or its type or unit changes | a new metric, label or label value | a value that was counted wrong is counted as documented |
| `ext_authz` behaviour towards Envoy | the same request gets another decision (allowed, denied, status code), or headers added to or removed from the request or the answer change, except for a security fix | a new mode or decision that applies only when configured | a decision that contradicted the service's documentation; a security fix, also one that denies requests that passed before, which the release notes then call out |
| Chart values of both charts: keys, defaults, schema | a value is removed or renamed; a default changes the rendered objects in a way that needs action; the schema rejects values it accepted | a new value whose default renders the same objects | a template renders what its values documentation says |
| Rendered object names, labels and selectors | a name, a selector or another immutable field changes, so an upgrade fails or a reference elsewhere breaks | a new object behind a value that is off by default | |
| Umbrella chart's dependency on the service chart | the alias under which its values are set (`extAuthz`) changes | | |
| Supported Envoy Gateway and Kubernetes versions | the oldest supported version is raised, or a Gateway API or Envoy Gateway resource version is dropped | a newer version is supported | |
| Images: tags, digests, user, entry point | the binary path, the user or the entry point changes | a new platform | a rebuild on patched base images or dependencies |

Not part of the interface, so a change there never decides the version on its own:

- the sandbox, its modules and settings (`dev/`), the developer tools and the mock services;
- the end-to-end suite and every other test;
- make targets, workflows and repository settings;
- the Go packages of the service, which are internal; log messages and their wording;
- snapshot versions (see [Snapshot versions](#snapshot-versions)), which exist for test environments and are deleted
  after a while.

## Who decides

1. The author of a pull request picks the type in its title. The title becomes the commit on `main`.
   - `fix` or `perf` for a fix
   - `feat` for a feature
   - a `!` after the scope for a breaking change, such as `feat(charts)!: rename the image values`

   Other types start no release on their own ([which types start a release](../how-to/cut-a-release.md#what-starts-a-release)).
2. The reviewer checks the type against the table above. A breaking change ends its description with a
   `BREAKING CHANGE:` paragraph that says what a consumer must change. That paragraph goes into the release notes.
3. The release pull request proposes the version from the merged commits. The maintainer who merges it confirms the
   version, or changes it first.
4. The code owners decide on general availability, and so on `1.0.0`.

## Snapshot versions

A snapshot is published from `main` without a tag. Its version is `X.Y.(Z+1)-dev.YYYYMMDD.N.gSHA`:

- the patch after the last release (before the first release the initial version, `0.1.0`)
- the UTC date
- the run number of the workflow that publishes snapshots
- the first seven hex digits of the commit

An example is `0.2.1-dev.20261212.42.g3f9c2ab`. The image and both charts carry the same value.

- It sorts above the last release and below the next one.
- A later snapshot always sorts higher, because the date and the run number come before the commit.
- A snapshot is never `latest` and, like every published version, never overwritten.

<details><summary>Details</summary>

- It is a SemVer 2.0.0 pre-release without build metadata. Helm accepts it as a chart version, and it is a valid OCI
  tag, which cannot hold a `+`.
- The `g` before the commit keeps that part from being purely numeric. SemVer forbids leading zeros there, and a commit
  can start with `0`. `git describe` writes commits the same way.
- The publishing tool checks these properties in its unit tests, with the SemVer parser Helm uses.

</details>
