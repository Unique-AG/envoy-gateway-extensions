# Versioning

Every release carries one version, `X.Y.Z`, on everything it ships:

- the git tag `vX.Y.Z`
- the GitHub release
- the image `envoy-gateway-ext-authz` (tag `X.Y.Z`, without the `v`)
- the chart `envoy-gateway-ext-authz` (`version` and `appVersion` both `X.Y.Z`)
- the chart `envoy-gateway-extensions` (`version` and `appVersion` both `X.Y.Z`)

The umbrella chart depends on the service chart at
exactly `X.Y.Z`, and both charts pin the image by its digest. A consumer who knows one of these knows all of them. Why
one version and not one per artifact is in [decision 0008](../decisions/0008-release-every-artifact-under-one-version.md).

The version follows [Semantic Versioning 2.0.0](https://semver.org/spec/v2.0.0.html), read against the public interface
below. Because one release ships several artifacts, **the largest change in any one of them decides the version of
all**: a renamed chart value in a release that otherwise only fixes the service is a breaking release.

## Before and after general availability

| Phase | Breaking change | Feature | Fix |
| --- | --- | --- | --- |
| `0.y.z`, from `0.1.0` until general availability | raises the minor (`0.3.1` to `0.4.0`) | raises the patch | raises the patch |
| `1.0.0` and later | raises the major | raises the minor | raises the patch |

While the major is 0, a raised minor is the one signal that something breaks, and a raised patch is always safe to take;
a version range such as `~0.4.0` (Helm) or a Renovate rule that holds the minor keeps a consumer on compatible releases.
The major stays 0 until the maintainers declare general availability. They do so with a pull request that sets
`release-as` to `1.0.0` in the release-please configuration
([how](../how-to/publish.md#changing-the-proposed-version)); the release after it is `1.0.0`, the setting is removed
again in the next pull request, and from then on the full rules apply.

## The public interface

A change is breaking when a consumer who changes nothing on their side gets a failed install or upgrade, a different
decision for the same request, or a broken dashboard or alert. The table names what counts, per artifact.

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

1. The author of a pull request picks the type of its title, which the squash merge turns into the commit on `main`:
   `fix` and `perf` for a fix, `feat` for a feature, and a `!` after the scope for a breaking change
   (`feat(charts)!: rename the image values`). These types cut no release on their own:
   - `docs`
   - `test`
   - `ci`
   - `chore`
   - `refactor`
   - `style`
   - `build`

   See ([which types start a release](../how-to/publish.md#the-release-pull-request)).
2. The reviewer checks the type against the table above; a breaking change also ends its pull request description with
   a `BREAKING CHANGE:` paragraph that says what a consumer must change. The squash commit carries the description, and
   release-please copies that paragraph into the release notes.
3. The release pull request adds up the merged commits and proposes the version. The maintainer who merges it confirms
   the version, or overrides it before the merge with a pull request that sets `release-as` the same way as for
   general availability.
4. General availability, and so `1.0.0`, is decided by the code owners.

## Snapshot versions

A snapshot is published from `main` without a tag and carries `X.Y.(Z+1)-dev.YYYYMMDD.N.gSHA`, which is made of:

- the patch after the last release (before the first release the initial version, `0.1.0`)
- the UTC date
- the run number of the workflow that publishes snapshots
- the first seven hex digits of the commit

An example is `0.2.1-dev.20261212.42.g3f9c2ab`. The image tag, both chart versions and both `appVersion` fields carry the same value.

- It is a SemVer 2.0.0 pre-release without build metadata, so Helm accepts it as a chart version and it is a valid OCI
  tag, which cannot hold a `+`.
- It sorts above the last release and below the next one. Among snapshots the date and the run number decide, which
  come before the commit and grow with every run, so a later snapshot always sorts higher; the commit only names the
  source.
- The `g` before the commit keeps that identifier alphanumeric: SemVer forbids leading zeros in a purely numeric
  identifier, and a commit can start with `0`. `git describe` writes commits the same way.
- A snapshot is never `latest` and, like every published version, never overwritten.

`dev/tools/publish` checks these properties in its unit tests, with the SemVer parser Helm uses.
