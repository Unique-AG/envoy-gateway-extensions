# Publish

Publishing makes the image `envoy-gateway-ext-authz` and the charts `envoy-gateway-ext-authz` and
`envoy-gateway-extensions` available under one version. Which change raises which part of the version is in
[Versioning](../reference/versioning.md); why it works this way is in
[decision 0008](../decisions/0008-release-every-artifact-under-one-version.md).

- A **release** is a version `X.Y.Z` that release-please proposed, with the git tag `vX.Y.Z` and a GitHub release.
- A **snapshot** is a pre-release version from `main` without a tag, for test environments.
- To **publish** is to make a version available under its public names. It takes three steps: **stage** pushes the
  artifacts to a private staging path, the gate tests them there, and **promote** copies the tested digests to the
  public names. **Prune** deletes versions by retention.

```mermaid
flowchart LR
  merge["a pull request merges to main"] --> snapshot["Snapshot workflow"]
  merge --> rp["release-please updates<br/>the release pull request"]
  rp -->|a maintainer merges it| release["Release workflow"]
  snapshot --> publish["Publish pipeline<br/>plan, stage, scan, gate, promote"]
  release --> publish
  publish -->|release only| tag["tag vX.Y.Z and<br/>GitHub release"]
```

## The pipeline

Two workflows start a publication. `Release` (`.github/workflows/release.yaml`) runs when the release pull request is
merged, and `Snapshot` (`.github/workflows/snapshot.yaml`) runs on every other push to `main` that changes the service,
the charts or the publishing itself. Both call the same reusable workflow, `Publish` (`.github/workflows/publish.yaml`),
and every job of it is a make target:

| Job | Does | Make target |
| --- | --- | --- |
| Plan | checks that the merge queue tested this commit (see [What is tested and what is published](#what-is-tested-and-what-is-published)), then plans the version: for a release it fails unless the commit is the merge of the release pull request and `vX.Y.Z` does not exist yet | `make publish/verify-tested`, `make publish/plan` |
| Stage | builds the multi-platform image once and pushes it to `STAGING_IMAGE_REGISTRY`; stamps the version and the image's index digest into copies of both charts, packages them and pushes them to `STAGING_CHART_REGISTRY` | `make publish/stamp`, `make publish/stage` |
| Scan | scans the staged image index with Trivy, once per platform, with the threshold of the pull request scan: a `HIGH` or `CRITICAL` finding that has a fix stops the publication | `make publish/scan` |
| Gate | creates the sandbox and installs the staged umbrella chart from the registry, not from the checkout, with the Envoy Gateway module, the mock identity provider and the short suite | `make publish/gate-env`, `make sandbox/start`, `make test/e2e` |
| Promote | needs both Scan and Gate; copies the tested image and charts by digest to `IMAGE_REGISTRY` and `CHART_REGISTRY`, then attaches the provenance and SBOM attestations to the image | `make publish/promote` |
| Clean up staging | always runs: deletes the staged version of this run once it is promoted, every staging version older than three days, and the platform manifests no remaining version references | `make publish/prune-staging` |

The Scan job checks the digest that is promoted. The pull request scan checks another build, and a vulnerability with a
fix can be published between the merge and the publish run. A failed gate or scan stops the run before promotion, so
nothing is public under that version. Runs are not queued behind each other, so a later push never cancels a waiting
release run. Each run stages under its own version, and the cleanup leaves anything another run still references.

A version is published once. Promotion first looks up every public tag. If a tag points at another digest, the run
fails before anything is copied. A tag on the same digest is skipped, so a rerun finishes a promotion that stopped
halfway and never moves what a consumer pinned. The image is copied before the charts, so a public chart never points
at a missing image. The published service chart references its image by digest (`image.digest`, with `image.tag` set
to the version for reading), and the published umbrella chart holds the service chart of the same version. The charts
in the repository keep their tag defaults for local use; `make publish/stamp` writes the version and digest only into
the packaged copies.

### What is tested and what is published

Pull requests reach `main` through the merge queue, which squashes a pull request onto the current `main` in a temporary
branch, runs every workflow with a `merge_group` trigger on that commit and then moves `main` to exactly that commit.
The commit the pipeline builds is therefore the one the queue tested, and the pipeline proves it before anything is
staged, for a release as for a snapshot: `make publish/verify-tested` reads the workflows of the checkout and fails
unless each one with a `merge_group` trigger has a successful run on that very commit. It fails at once on a commit
without any merge queue run, such as a direct push, and on a queue run that failed, with the run's link; it waits up to
`QUEUE_WAIT` (an hour) for runs still going. The job summary records the commit, its tree and the runs that passed.

The two runs test different things. The merge queue runs the repository's checks and the sandbox suite on the
combined commit built from the checkout. The gate of the pipeline runs the sandbox again on what is published: the
image and charts installed from the staging registry, with the version and digest stamped in. The gate stays the
release gate; the queue check makes sure the gate's input comes from a tested commit.

The queue's end-to-end run blocks a merge only when the ruleset requires its `Sandbox e2e` check (see
[Repository settings](../../CONTRIBUTING.md#repository-settings)). When only `gatekeeper` is required it does not,
because the gatekeeper ignores the end-to-end jobs: a commit can land while that run is still going, or after it
failed. The publish check then waits for it and publishes nothing from a commit whose run failed, but the commit is on
`main`. Making the end-to-end run block merges is a decision for the maintainers, in the ruleset or the gatekeeper's
ignore list.

### The publish environment

The jobs that write public state run in the GitHub environment `publish`: Promote, and for a release the job
`Tag and GitHub release`. With required reviewers on the environment, each of these jobs waits until a reviewer approves
it, after the gate and the scan have passed. A release therefore asks twice, once to promote and once to tag. This is
the human gate for the first publications. Removing the reviewers later needs no change to the repository, and
publishing then runs unattended.

To stop publishing at once, without a commit, disable the workflows:

```sh
gh workflow disable snapshot.yaml
gh workflow disable release.yaml
gh workflow disable release-please.yaml
```

`gh workflow enable` turns them on again. A run that already waits for approval can also simply be rejected.

### Trying a publication without publishing

Run the `Publish` workflow by hand on `main`. A manual run is always a dry run: it skips the merge queue check, plans a
snapshot version of its own, stages, scans and runs the gate for real, skips promotion and deletes its staged versions.
It never writes a public name, so it needs no approval in the `publish` environment and works before the first release.
`DRY_RUN=true` with the make targets does the same locally; promotion and pruning then only report what they would do.

## Releases

### The release pull request

The `Release please` workflow (`.github/workflows/release-please.yaml`) runs on every push to `main`. release-please
reads the commit subjects since the last release, which are the pull request titles because `main` merges by squash
only, and keeps one pull request titled `chore(release): release X.Y.Z` up to date. It raises the version in
`.release-please-manifest.json` and in both `Chart.yaml` files (the lines marked `x-release-please-version`), and writes
the release notes into `CHANGELOG.md`. It opens the pull request with the release GitHub App: checks on a pull request
that `GITHUB_TOKEN` opened or updated do not start until a maintainer approves them, so the required `gatekeeper` check
would not report. Until the App is configured the workflow fails with a message that says so.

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
the release.

### What merging the release pull request does

The merge commit changes the manifest, which starts the `Release` workflow. Its plan checks that the commit changed the
manifest, that its subject is the title release-please gave the pull request, and that `vX.Y.Z` does not exist yet;
anything else fails the run, so a release is always built from the commit its notes describe. The pipeline above then
stages, scans, tests and promotes `X.Y.Z`. The job `Tag and GitHub release` creates the tag `vX.Y.Z` on the merge
commit and the GitHub release with the notes of the release pull request, with `GITHUB_TOKEN`; it checks that the tag
release-please created is the version the artifacts carry. The merge also changes the charts, but the `Snapshot`
workflow leaves a commit with the release title alone, so the release merge publishes no snapshot.

### Changing the proposed version

release-please derives the version from the commits. To override it, for example to declare general availability with
`1.0.0`, merge a pull request that sets `"release-as": "1.0.0"` on the `.` package in `release-please-config.json`. The
release pull request then proposes that version. Remove the setting again in the next pull request, or every later
release pull request proposes the same version.

### Dependency updates

Renovate titles its pull requests `chore(deps): …`, so a dependency update does not start a release on its own and ships
with the next one. When an update must ship now, for example a security fix in the service's Go modules or its base
image, retitle the Renovate pull request to `fix(deps): …` before it merges.

### Hotfixes

There are no release branches while the major is 0: a fix goes to `main` with a `fix` title and ships as the next patch
release, together with whatever else merged since the last release. Maintaining an older minor line would need a release
branch with its own release-please target branch; that is added when a consumer needs it.

## Snapshots

Every other push to `main` that changes the service, the charts or the publishing itself goes through the same
pipeline as a snapshot: the same stage, scan, gate and promotion, without tag and GitHub release. A snapshot carries a
pre-release of the next patch version, `X.Y.(Z+1)-dev.YYYYMMDD.N.gSHA` (UTC date, `N` the run number of the `Snapshot`
workflow, `SHA` the first seven hex digits of the commit, for example `0.2.1-dev.20261212.42.g3f9c2ab`), on the image
and both charts; before the first release the base is the initial version, `0.1.0`. It sorts after the last release
and before the next one, it is never `latest`, and like every published version it is never overwritten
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

The `Registry cleanup` workflow (`.github/workflows/registry-cleanup.yaml`) runs every Monday and deletes snapshots that
are older than 30 days and not among the newest ten of their package, with their platform manifests and attestations
(`make publish/prune-snapshots`, `SNAPSHOT_MAX_AGE`, `SNAPSHOT_KEEP`). Because it runs weekly, a snapshot can stay up
to a week longer than 30 days. It never deletes a release version, nor a version that also carries a release tag. A
test environment that pins a snapshot either moves on within 30 days or pins a release. The same workflow deletes what
an aborted publish run left in the staging path. A manual run with `dry-run` only lists what it would delete. GitHub
disables the scheduled workflows of a public repository after 60 days without activity in it; the manual run still
works, and enabling the workflow again restores the schedule.

## When a publication fails

- **A transient failure** (a registry or runner error): use "Re-run failed jobs" on the run. After a failure the
  staged version stays in the staging path for three days, so the rerun tests and promotes the same digests; a
  promotion that stopped halfway, with the image copied and a chart missing, is completed, and nothing that is already
  public moves. A rerun of Promote waits for approval in the `publish` environment again. "Re-run all jobs" builds and
  stages anew: for a snapshot that is harmless, but for a release whose image is already public the new digest makes
  promotion fail, which is the protection against moving a published version. After three days the staged version is
  pruned and only a new run remains.
- **A version is public on another digest**: promotion lists every public tag that differs and copies nothing. A
  published version is never moved: for a release, treat the version as burned (below); a snapshot is replaced by the
  next one.
- **The merge queue check fails**: the log names each workflow run that failed or is still going. A flaky queue run
  passes once its failed jobs are rerun, and a run still going past the wait finishes on its own; then rerun the failed
  jobs of the publish run. A commit that did not land through the queue is never published: the next change that lands
  through the queue and touches what the `Snapshot` workflow watches publishes both. There is no switch to skip the
  check; a defect the queue found is fixed in a new pull request.
- **The scan finds a vulnerability**: nothing is promoted. Merge the fix (a newer base image or Go module) with a `fix`
  title; it publishes a snapshot, and for a release the next release pull request.
- **The gate or the scan stops a release, or its version is otherwise burned**: nothing was published, but the version
  is in `main`. Remove the label `autorelease: pending` from the merged release pull request, so release-please opens the
  next one, and merge the fix with a `fix` title. The next release pull request proposes the next patch version, and its
  notes list everything since the last published release.
- **Promotion passed but the tag job failed**: the artifacts are public. Rerun the failed job; it creates the tag and
  the GitHub release on the merge commit.

## Maintainer setup

For maintainers with admin access. Everything below is a setting, not a file. Do it in this order, before this
repository's publishing workflows first reach `main`: from then on every merge that changes what is published starts a
publication, and the release pull request workflow fails until the App exists.

1. Create a GitHub App owned by the organisation and install it on this repository only. Repository permissions:
   Contents, Pull requests and Issues set to read and write (the release branch, the pull request, the `autorelease`
   labels); nothing else.
2. Create the environment `publish`. Add the maintainers as required reviewers and limit its deployment branches to
   `main`. Promotion and the tag job wait for their approval; removing the reviewers later lets publishing run
   unattended.
3. Create the environment `release`, limited to the deployment branch `main`. Store the App's client ID in its variable
   `RELEASE_APP_CLIENT_ID` and a private key in its secret `RELEASE_APP_PRIVATE_KEY`; only the release pull request job
   uses this environment, so no other workflow or branch can read the key.
4. Keep `main` on squash merges only, with the pull request title as the commit subject and the description as its
   body, the merge queue on squash, and `Pull request title` among the required checks (see
   [Repository settings](../../CONTRIBUTING.md#repository-settings)): the title is what release-please reads, and the
   release plan checks it.
5. Add a tag ruleset for `v*` that blocks updating and deleting tags, so a published tag never moves. Leave creating
   tags allowed: the tag job creates them with `GITHUB_TOKEN`.
6. In the organisation's package settings, let GitHub Actions create packages, and make sure no package named
   `envoy-gateway-ext-authz`, `helm-charts/envoy-gateway-ext-authz`, `helm-charts/envoy-gateway-extensions` or
   `envoy-gateway-extensions-staging/…` belongs to another repository.
7. After the first publication, link the chart packages `helm-charts/envoy-gateway-ext-authz` and
   `helm-charts/envoy-gateway-extensions` to this repository in their package settings (the image links itself through
   its `org.opencontainers.image.source` label), so they inherit the repository's access.
8. GHCR creates a package private. Make the packages `envoy-gateway-ext-authz`, `helm-charts/envoy-gateway-ext-authz`
   and `helm-charts/envoy-gateway-extensions` public in their package settings, once. The staging packages under
   `envoy-gateway-extensions-staging/` stay private: the gate and the scan pull them with the workflow's token.

A dry run of the pipeline is possible from the first merge on; see
[Trying a publication without publishing](#trying-a-publication-without-publishing).
