# 0008 Release every artifact under one version, staged and tested before it is public

## Status

Accepted

## Context

The repository ships an image and two charts that depend on each other. The umbrella chart pins the service chart, and
the service chart deploys the image. Publishing so far pushed an image with a date tag on every merge to `main`. A chart
was published only when someone raised its version by hand. So the three drifted apart, and nothing marked a release.
A consumer could not tell which image a chart version was tested with.

The options were:

- one release-please package for the whole repository
- three release-please packages kept on one version by its linked-versions plugin
- a tag-driven run that computes the version without a release pull request
- the multi-service pattern other repositories of the same organisation use, which tags each service on its own

Three tags and changelogs for one release, placeholder versions in the committed charts, and a matrix built for many
services each cost more than they give here.

A version also has to be safe to pin. Once public, it must never point at other bytes. It must have been tested as a
consumer installs it: from the registry, not from a local build.

## Decision

One release-please package at the repository root decides one version `X.Y.Z` from the pull request titles. Merging its
release pull request publishes:

- the git tag `vX.Y.Z` and a GitHub release with the changelog section
- the image and both charts at `X.Y.Z`

The charts pin the image by digest, and the umbrella chart pins the service chart at `X.Y.Z`. The rules for the number
are in the [versioning guide](../reference/versioning.md). The version starts at `0.1.0` and stays below `1.0.0` until
general availability.

Every publication runs **stage, test, promote**:

1. The image is built once and pushed with both charts to a staging path of the registry.
2. The end-to-end suite runs against those staged artifacts, installed from the registry.
3. Only after it passes are the same digests copied to the public names, never rebuilt.
4. The git tag and the GitHub release come last.

A failed run leaves nothing public under the version. The staged artifacts are deleted once promoted. After a failure
they stay a few days, so a rerun can promote the same digests. A version that exists is never moved: promotion skips a
public tag on the same digest, and fails without copying anything on another.

Only a commit the merge queue tested is published. The queue lands on `main` exactly the commit it tested. Before
staging, the pipeline checks that every workflow with a `merge_group` trigger passed on that commit. It waits for the
queue's end-to-end run if it is still going, and stops otherwise. The queue tests the change; the staged run tests the
artifacts a consumer installs. A dry run publishes nothing and skips the check. Nothing else bypasses it: a commit that
reached `main` another way ships with the next one that comes through the queue.

Every other merge to `main` publishes the same way, as a snapshot: a pre-release `X.Y.Z-dev.YYYYMMDD.N.gSHA` of the next
patch, for test environments. Snapshots are deleted after a retention period.

### Events and the gate before anything is public

Two workflows start a publication, one per event, and share one reusable pipeline. One runs only on the merge of the
release pull request, and fails unless the commit is that merge. The other runs on every other change to `main` that
touches what is published. Each trigger says what it publishes. The decision whether a commit is a release stays in a
tested program, not in workflow expressions.

Publishing is on from the start. The jobs that write public state run in a GitHub environment whose required reviewers
approve each publication. A switch in a repository variable was the alternative. It gates nothing once it is on, is
invisible in the run, and its first use would have been the first real release. The environment gates each run where
it is visible, and can be relaxed by removing the reviewers. A disabled workflow stops publishing without a commit.

## Consequences

- Image, charts, tag and release notes always agree. A chart version names the exact image bytes it was tested with.
- Nothing reaches the public names without passing the suite from the registry. The cost is a kind cluster per
  publication, and a release that appears some twenty minutes after the merge.
- Every published version comes from a commit that passed the merge queue, recorded in the run's summary. While the
  queue's end-to-end run is not a required check, a commit can land before or despite it. Such a commit then waits for
  or fails publishing, instead of being blocked from merging.
- A release needs a person to merge the release pull request. release-please opens it with `GITHUB_TOKEN`, so its
  checks do not start by themselves: a maintainer approves or re-runs the workflow runs on it after each update. The
  tag and the GitHub release need no extra credential, because nothing runs on tags or releases.
- While the environment has reviewers, every publication waits for an approval. A release asks twice: promotion and
  tag. A staged image is scanned again before promotion, so a vulnerability found after the merge stops it too.
- The committed charts show the last released version. Snapshots and releases stamp version, digest and dependency into
  a packaged copy. The umbrella chart's lock file is therefore generated, not committed.
- The publishing consequences of [decision 0006](0006-ship-a-service-module-a-service-chart-and-an-umbrella-chart.md)
  no longer hold: raising a chart version by hand to release, and tagging the image with its chart's `appVersion`. Its
  decision on the three deliverables stands.
- Signing the artifacts with cosign is left for later. The provenance and SBOM attestations of the image and the charts
  can be verified with the GitHub CLI.
