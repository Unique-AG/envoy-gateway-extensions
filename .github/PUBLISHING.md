# Publishing notes

For maintainers. These notes describe how the publishing pipeline works and what to do when it fails. What a user of
the gateway needs is on the site: [Versions and snapshots](../docs/how-to/versions-and-snapshots.md) and
[Cut a release](../docs/how-to/cut-a-release.md). The one-time repository setup is in
[Repository settings](REPOSITORY_SETTINGS.md).

## Terms

- To **publish** is to make a version available under its public names.
- **Stage** pushes the artifacts to a private staging path.
- The **gate** tests the staged artifacts in a sandbox.
- **Promote** copies the tested digests to the public names.
- **Prune** deletes versions by retention.

## The pipeline

Two workflows start a publication:

- `Release` (`.github/workflows/release.yaml`) runs when the release pull request is merged.
- `Snapshot` (`.github/workflows/snapshot.yaml`) runs on every other push to `main` that changes the service, the
  charts or the publishing itself. It skips the release merge commit.

Both call the reusable workflow `Publish` (`.github/workflows/publish.yaml`). Every job is a make target:

| Job | What it does | Make target |
| --- | --- | --- |
| Plan | Checks that the merge queue tested this commit. Plans the version. For a release, fails unless the commit is the release merge and `vX.Y.Z` does not exist yet. | `make publish/verify-tested`, `make publish/plan` |
| Stage | Builds the multi-platform image once and pushes it to `STAGING_IMAGE_REGISTRY`. Stamps the version and the image digest into copies of both charts and pushes them to `STAGING_CHART_REGISTRY`. | `make publish/stamp`, `make publish/stage` |
| Scan | Scans the staged image with Trivy, per platform. A `HIGH` or `CRITICAL` finding with a fix stops the run. | `make publish/scan` |
| Gate | Creates the sandbox and installs the staged gateway chart from the registry. Runs the short suite. | `make publish/gate-env`, `make sandbox/start`, `make test/e2e` |
| Notify approvers | Needs Scan and Gate, so it runs while Promote waits for approval. Posts one line with the version and the run link to Slack. A failed post never stops Promote or fails the run. | none (one action step) |
| Promote | Needs Scan and Gate. Copies the image, then the charts, by digest to `IMAGE_REGISTRY` and `CHART_REGISTRY`. Attaches the provenance and SBOM attestations. | `make publish/promote` |
| Clean up staging | Always runs. Deletes this run's staged version once promoted, staging versions older than three days, and unreferenced platform manifests. | `make publish/prune-staging` |

Rules the pipeline keeps:

- The scan checks the digest that is promoted, not the pull request build.
- A failed gate or scan stops the run before promotion. Nothing is public under that version.
- Runs are not queued behind each other, so a later push never cancels a waiting release.
- A version is published once. If a public tag points at another digest, the run fails before it copies anything.
- A public tag on the same digest is skipped, so a rerun finishes a promotion that stopped halfway.
- The image is copied before the charts, so a public chart never points at a missing image.
- The published service chart references its image by digest. The charts in the repository keep their tag defaults;
  only the packaged copies are stamped.

## The merge queue check

Pull requests reach `main` through the merge queue. The queue tests the combined commit, then moves `main` to exactly
that commit. `make publish/verify-tested` proves this before anything is staged:

- Each workflow with a `merge_group` trigger must have a successful run on that commit.
- A commit without any queue run, such as a direct push, fails at once.
- A failed queue run fails the check, with the run's link.
- Runs still going are waited for, up to `QUEUE_WAIT` (an hour).

The job summary records the commit, its tree and the runs that passed.

The queue and the gate test different things. The queue tests the checkout. The gate tests what is published: the
staged image and charts with the version stamped in.

The queue's end-to-end run blocks a merge only when the ruleset requires the `Sandbox e2e` check. When only
`gatekeeper` is required, a commit can land while that run is still going or after it failed. The publish check then
waits for the run, and publishes nothing if it failed. Making the end-to-end run block merges is a maintainer decision.

## The publish environment

Jobs that write public state run in the GitHub environment `publish`: Promote, and for a release `Tag and GitHub
release`. With required reviewers on the environment, each waits for approval after the gate and the scan passed. A
release asks twice. Removing the reviewers later needs no change to the repository.

GitHub tells nobody that a run waits, so a reminder posts to the channel where maintainers review pull requests before
each approval: once for a snapshot, twice for a release (Promote, then the tag job). The reminder jobs run in the
environment `notify`, which holds the secret `SLACK_LEGACY_WEBHOOK_URL`, needs no approval and accepts deployments from
`main` only.

To stop publishing at once, without a commit, disable the workflows:

```sh
gh workflow disable snapshot.yaml
gh workflow disable release.yaml
gh workflow disable release-please.yaml
```

`gh workflow enable` turns them on again. A run that waits for approval can also be rejected.

## The release pull request

The `Release please` workflow runs on every push to `main`:

- It raises the version in `.release-please-manifest.json` and in both `Chart.yaml` files.
- It writes the release notes into `CHANGELOG.md`.
- It opens the pull request with `GITHUB_TOKEN`. GitHub does not start the checks of a pull request that
  `GITHUB_TOKEN` opened or updated, so after each update a maintainer approves or re-runs the workflow runs on it
  (the required `gatekeeper` check does not report before).

When the release pull request merges, the `Release` plan checks three things: the commit changed the manifest, its
subject is the release title, and `vX.Y.Z` does not exist yet. The job `Tag and GitHub release` then creates the tag on
the merge commit and the GitHub release, with `GITHUB_TOKEN`. It checks that the tag matches the version the artifacts
carry.

The release plan reads the last commit of the push to `main`. The merge queue must therefore build groups of one pull
request ([Repository settings](REPOSITORY_SETTINGS.md)). In a larger group the release merge can sit before the last
commit. The `Release` run then starts, the plan fails and nothing is published. A rerun checks out the same commit and
fails the same way.

## The documentation site

The `Docs · pages` workflow (`.github/workflows/docs-pages.yaml`) deploys the site to GitHub Pages at
<https://unique-ag.github.io/envoy-gateway-extensions/>. It runs on every push to `main`, from the `Release` workflow
after the tag exists, and by hand. Only `main` deploys. The Pages source of the repository is "GitHub Actions" and the
environment `github-pages` accepts deployments from `main` only ([Repository settings](REPOSITORY_SETTINGS.md)).

- Each run rebuilds the whole site (`make docs/pages`) and deploys it as one artifact; nothing is kept from an earlier
  run.
- `next` is the head of `main`. Each release tag that is part of `main` and has the form `vX.Y.Z` adds the version
  `X.Y.Z`, built from that tag with the `make/docs.mk` of the tag. Snapshots have no version.
- The root of the site redirects to the highest release, or to `next` while there is none.
- A tag is never changed (the release tag ruleset forbids it), so a released version is rebuilt the same every time.
- The build job has no write permission and the deploy job runs no code from the repository. A version that fails to
  build fails the build, the deploy is skipped and the live site stays as it was.
- The `Release` workflow calls the site workflow after `Tag and GitHub release`, because the tag is created with
  `GITHUB_TOKEN` and starts no workflow itself.

To recover a failed documentation job, run `Docs · pages` by hand on `main` (`gh workflow run docs-pages.yaml --ref
main`); rerunning the failed jobs of a release run works too. The log names the version that failed. A released version
builds with the tooling of its own tag, so a fix on `main` helps `next` only.

## Try a publication without publishing

Run the `Publish` workflow by hand on `main`. A manual run is always a dry run:

- it skips the merge queue check
- it plans a snapshot version of its own
- it stages, scans and runs the gate for real
- it skips promotion
- it deletes its staged versions
- it posts no approval reminder

It writes no public name, so it needs no approval and works before the first release. `DRY_RUN=true` with the make
targets does the same locally; promotion and pruning then only report what they would do.

## Registry cleanup

The `Registry cleanup` workflow runs every Monday (`make publish/prune-snapshots`):

- It deletes snapshots older than `SNAPSHOT_MAX_AGE` (30 days) that are not among the newest `SNAPSHOT_KEEP` (ten),
  with their platform manifests and attestations.
- It never deletes a release version, nor a version that also carries a release tag.
- It deletes what an aborted publish run left in the staging path.
- A manual run with `dry-run` only lists what it would delete.

GitHub disables scheduled workflows of a public repository after 60 days without activity. The manual run still works,
and enabling the workflow again restores the schedule.

## When a publication fails

| What happened | What to do |
| --- | --- |
| No reminder in Slack | The run still waits: approve or reject it on the run page. The warning on the notify step says why, usually a missing secret in the environment `notify`. A run that waits cannot be re-run, so the next run posts again once the secret is fixed. |
| A transient failure (registry or runner) | Use "Re-run failed jobs". The staged version stays for three days, so the rerun tests and promotes the same digests. A rerun of Promote asks for approval again. |
| "Re-run all jobs" on a release whose image is already public | Promotion fails, because the new build has a new digest. This protects published versions. |
| A version is public on another digest | Nothing is copied. For a release, treat the version as burned (below). A snapshot is replaced by the next one. |
| The merge queue check fails | Rerun the failed queue jobs, or wait for a run still going. Then rerun the failed jobs of the publish run. A commit that did not land through the queue is never published; the next queued change publishes both. There is no switch to skip the check. |
| The scan finds a vulnerability | Nothing is promoted. Merge the fix with a `fix` title. |
| The release `Plan` fails with "did not change the manifest" or "is not the release pull request title" | The release merge is not the last commit of its push, usually because the queue built a group of more than one pull request. Nothing is public and no tag exists. Set the maximum group size of the queue to 1. Rerunning the run does not help, because it checks out the same commit. Treat the version as burned (next row). |
| A release is stopped or its version is burned | Remove the label `autorelease: pending` from the merged release pull request, then merge the fix with a `fix` title. The next release pull request proposes the next patch version. |
| Promotion passed but the tag job failed | The artifacts are public. Rerun the failed job to create the tag and the GitHub release. |
