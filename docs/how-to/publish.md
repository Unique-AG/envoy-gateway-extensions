# Publish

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

The types and scopes a title may use, and the check that enforces them on every pull request and in the merge queue,
are in the [title convention](../../CONTRIBUTING.md#title-convention). A commit that changes only `dev/`, `test/` or
`.claude/` never counts, whatever its type. Any type with `!` after the
scope is a breaking change; while the major is 0 it raises the minor.

To release, review the release pull request like any other (the version, the notes) and merge it. The merge commit is
the release: the publish workflow sees that it changed the manifest and publishes that version.

## What merging the release pull request does

The `Publish` workflow (`.github/workflows/publish.yaml`) runs on the merge commit. Each job is a make target:

| Job | Does | Make target |
| --- | --- | --- |
| Plan | checks that the merge queue tested this commit (see [What is tested and what is published](#what-is-tested-and-what-is-published)), then decides on a release, because the commit changed the manifest and `vX.Y.Z` does not exist yet | `make publish/verify-tested`, `make publish/plan` |
| Stage | builds the multi-platform image once and pushes it to `STAGING_IMAGE_REGISTRY`; stamps the version and the image's index digest into copies of both charts, packages them and pushes them to `STAGING_CHART_REGISTRY` | `make publish/stamp`, `make publish/stage` |
| Gate | creates the sandbox and installs the staged umbrella chart from the registry, not from the checkout, with the Envoy Gateway module, the mock identity provider and the short suite | `make publish/gate-env`, `make sandbox/start`, `make test/e2e` |
| Promote | copies the tested image and charts by digest to `IMAGE_REGISTRY` and `CHART_REGISTRY` under `X.Y.Z`, then attaches the provenance and SBOM attestations to the image | `make publish/promote` |
| Release | creates the tag `vX.Y.Z` on the merge commit and the GitHub release with the notes of the release pull request | release-please |
| Clean up staging | always runs: deletes the staged version of this run, every staging version older than three days, and the platform manifests no remaining version references | `make publish/prune-staging` |

A failed gate stops the run before promotion, so nothing is public under that version. Runs are not queued behind
each other, so a later push never cancels a waiting release run; each run stages under its own version, and the cleanup
leaves anything another run still references. A version is published once:
promotion skips a public tag that already points at the same digest and fails on one that points at another, so a
rerun can never move what a consumer pinned. The published service chart references its image by digest (`image.digest`,
with `image.tag` set to the version for reading), and the published umbrella chart holds the service chart of the same
version; the charts in the repository keep their tag defaults for local use. `make publish/stamp` writes both only into
the packaged copies.

### What is tested and what is published

Pull requests reach `main` through the merge queue, which squashes a pull request onto the current `main` in a temporary
branch, runs every workflow with a `merge_group` trigger on that commit and then moves `main` to exactly that commit.
The commit the publish workflow builds is therefore the one the queue tested, and the workflow proves it before
anything is staged: `make publish/verify-tested` reads the workflows of the checkout and fails unless each one with a
`merge_group` trigger has a successful run on that very commit. It fails at once on a commit without any merge queue
run, such as a direct push, and on a queue run that failed, with the run's link; it waits up to `QUEUE_WAIT` (an hour)
for runs still going. The job summary records the commit, its tree and the runs that passed.

The two runs test different things. The merge queue runs the repository's checks and the sandbox suite on the
combined commit built from the checkout. The gate of the publish workflow runs the sandbox again on what is published:
the image and charts installed from the staging registry, with the version and digest stamped in. The gate stays the
release gate; the queue check makes sure the gate's input comes from a tested commit.

The queue's end-to-end run blocks a merge only when the ruleset requires its `Sandbox e2e` check (see
[Repository settings](../../CONTRIBUTING.md#repository-settings)). When only `gatekeeper` is required it does not,
because the gatekeeper ignores the end-to-end jobs: a commit can land while that run is still going, or after it
failed. The publish check then waits for it and publishes nothing from a commit whose run failed, but the commit is on
`main`. Making the end-to-end run block merges is a decision for the maintainers, in the ruleset or the gatekeeper's
ignore list.

### Trying a publication without publishing

Run the `Publish` workflow by hand on `main` with `dry-run` checked. It skips the merge queue check, then plans, stages
and runs the gate for real, then
promotion only reports what it would copy, no attestation and no release are created, and the staged versions are
deleted as usual. On a commit that is not a release merge the plan is a snapshot version, so a dry run before the first
release exercises every job except the release one.

## Snapshots for test environments

Every other push to `main` that changes the service, the charts or the publishing itself goes through the same
workflow as a snapshot: the same stage, gate and promotion, without tag and GitHub release. A snapshot carries a
pre-release of the next patch version, `X.Y.(Z+1)-dev.YYYYMMDD.N.gSHA` (UTC date, `N` the run number of the workflow,
`SHA` the first seven hex digits of the commit, for example `0.2.1-dev.20261212.42.g3f9c2ab`), on the image and both
charts; before the first release the base is the initial version, `0.1.0`. It sorts after the last release and before
the next one, it is never `latest`, and like every published version it is never overwritten
([Snapshot versions](../reference/versioning.md#snapshot-versions)). The full commit is the image label
`org.opencontainers.image.revision`.

A test environment pins one snapshot version exactly, like a release:

```sh
helm upgrade --install envoy-gateway-extensions oci://ghcr.io/unique-ag/helm-charts/envoy-gateway-extensions \
  --version 0.2.1-dev.20261212.42.g3f9c2ab --namespace gateway-system
```

The packages page of the chart lists the versions; to follow snapshots automatically, let Renovate update that pin
with unstable versions allowed for this one package, or give Helm a range that admits pre-releases
(`>=0.2.1-0 <0.3.0-0` takes the newest snapshot or patch release of the `0.2` line). A snapshot is not supported:
production pins a release.

The `Registry cleanup` workflow (`.github/workflows/registry-cleanup.yaml`) runs every night and deletes snapshots that
are older than 30 days and not among the newest ten of their package, with their platform manifests and attestations
(`make publish/prune-snapshots`, `SNAPSHOT_MAX_AGE`, `SNAPSHOT_KEEP`). It never deletes a release version, nor a
version that also carries a release tag. A test environment that pins a snapshot either moves on within 30 days or
pins a release. The same workflow deletes what an aborted publish run left in the staging path. A manual run with
`dry-run` only lists what it would delete.

## When a publication fails

- **A transient failure** (a registry or runner error): rerun all jobs of the run. The staged versions of the failed run
  are already deleted, so the run stages again; nothing was public yet, and promotion skips what an earlier attempt
  already copied with the same digest.
- **The merge queue check fails**: the log names each workflow run that failed or is still going. A flaky queue run
  passes once its failed jobs are rerun, and a run still going past the wait finishes on its own; then rerun the failed
  jobs of the publish run. A commit that did not land through the queue is never published: the next change that lands
  through the queue and touches what the publish workflow watches publishes both. There is no switch to skip the
  check; a defect the queue found is fixed in a new pull request.
- **The gate finds a defect in the release**: that version is burned. Nothing was published, but the version is in
  `main`. Remove the label `autorelease: pending` from the merged release pull request, so release-please opens the next
  one, and merge the fix with a `fix` title. The next release pull request proposes the next patch version, and its
  notes list everything since the last published release.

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

For maintainers with admin access. Everything below is a setting, not a file. Do it in this order; nothing is
published until the last step.

1. Create a GitHub App owned by the organisation, installed on this repository only, with the repository permissions
   Contents, Issues and Pull requests set to read and write. Store its client ID in the repository variable
   `RELEASE_APP_CLIENT_ID` and a private key in the repository secret `RELEASE_APP_PRIVATE_KEY`. A pull request that
   `GITHUB_TOKEN` opens starts no workflows; one the App opens does, so the release pull request gets its checks.
   Without the App the workflows fall back to `GITHUB_TOKEN`, and a maintainer closes and reopens the release pull
   request to start its checks.
2. Keep `main` on squash merges only, with the pull request title as the commit subject and the description as its
   body, the merge queue on squash, and `Pull request title` among the required checks (see
   [Repository settings](../../CONTRIBUTING.md#repository-settings)): the title is what release-please reads.
3. Add a tag ruleset for `v*` that blocks updating and deleting tags, so a published tag never moves.
4. Run the `Publish` workflow by hand on `main` with `dry-run` checked, which works before the variable below is set,
   and check that every job passes. Its staging packages under `envoy-gateway-extensions-staging/` stay private: the
   gate pulls them with the workflow's token.
5. Set the repository variable `PUBLISH_ARTIFACTS` to `true`. Unset or any other value, the release pull request is
   not maintained and nothing leaves the repository, except the staging packages of a manual dry run.
6. GHCR creates a package private. After the first publication, make the packages `envoy-gateway-ext-authz`,
   `helm-charts/envoy-gateway-ext-authz` and `helm-charts/envoy-gateway-extensions` public in their package settings,
   once.
