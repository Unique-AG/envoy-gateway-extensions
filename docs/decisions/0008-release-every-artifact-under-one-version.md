# 0008 Release every artifact under one version, staged and tested before it is public

## Status

Accepted

## Context

The repository ships an image and two charts that depend on each other: the umbrella chart pins the service chart, and
the service chart deploys the image. Publishing so far pushed an image with a date tag on every merge to `main` and a
chart only when someone raised its version by hand, so the three drifted apart and nothing marked a release. A
consumer could not tell which image a chart version was tested with, and a tag on an image could be added by a
different run than the chart that refers to it.

The options were:

- one release-please package for the whole repository
- three release-please packages kept on one version by its linked-versions plugin
- a tag-driven run that computes the version without a release pull request
- the multi-service pattern other repositories of the same organisation use, which tags each service on its own

Three
tags and changelogs for what is one release, placeholder versions in the committed charts, and a matrix built for many
services each cost more than they give here.

A version also has to be safe to pin: once public it must never point at other bytes, and it must have been tested as
a consumer installs it, from the registry and not from a local build.

## Decision

One release-please package at the repository root decides one version `X.Y.Z` from the Conventional Commit titles of
the merged pull requests. Merging its release pull request publishes the git tag `vX.Y.Z`, a GitHub release with the
changelog section, the image and both charts at `X.Y.Z`; the charts pin the image by digest and the umbrella chart pins
the service chart at `X.Y.Z`. The rules for the number are in the [versioning guide](../reference/versioning.md); the
version starts at `0.1.0` and stays below `1.0.0` until general availability is declared.

Every publication runs **stage, test, promote**: the image is built once and pushed with both charts to a staging path
of the registry, the end-to-end suite runs against those staged artifacts installed from the registry, and only after
it passes are the same digests copied to the public names, never rebuilt. The git tag and the GitHub release come
last. A failed run leaves nothing public under the version. The staged artifacts are deleted once they are promoted;
after a failure they stay a few days, so a rerun can promote the same digests. A version that exists is never moved:
promotion looks up every public tag first, skips one on the same digest and fails, with nothing copied, on another.

Only a commit the merge queue tested is published. The queue lands on `main` exactly the commit it ran its checks on,
so before staging the publishing pipeline checks that every workflow with a `merge_group` trigger passed on the pushed
commit, waits for the queue's end-to-end run if it is still going, and stops otherwise. The queue tests the change on
the combined commit; the staged run tests the artifacts a consumer installs. A dry run, which publishes nothing public,
skips the check, and nothing bypasses it: a commit that reached `main` another way ships with the next one that comes
through the queue.

Every merge to `main` that is not a release publishes the same way as a snapshot, a pre-release
`X.Y.Z-dev.YYYYMMDD.N.gSHA` of the next patch with the commit it was built from, for test environments; snapshots are
deleted after a retention period.

### Events and the gate before anything is public

Two workflows start a publication, one per event, and share one reusable pipeline: one runs only on the merge of the
release pull request and fails unless the commit is that merge, the other on every other change to `main` that touches
what is published. Each workflow's trigger then says what it publishes, while the decision whether a commit is a
release stays in a tested program and not in workflow expressions. Publishing is on from the start; the jobs that write
public state (promotion, the tag and the GitHub release) run in a GitHub environment whose required reviewers approve
each publication. A switch in a repository variable was the alternative: it gates nothing once it is on, is invisible
in the run, and its first use would have been the first real release. The environment gates each run where it is
visible, can be relaxed by removing the reviewers, and a disabled workflow stops publishing without a commit.

## Consequences

- Image, charts, tag and release notes always agree, and a chart version names the exact image bytes it was tested
  with.
- Nothing reaches the public names without having passed the suite from the registry; the cost is a kind cluster per
  publication and a release that appears some twenty minutes after the merge.
- Every published version comes from a commit that passed the merge queue, recorded with its tree in the run's summary.
  As long as the queue's end-to-end run is no required check, a commit can land on `main` before or despite it; such a
  commit then waits for or fails publishing instead of being blocked from merging.
- A release needs a person to merge the release pull request. That pull request runs the checks only when release-please
  opens it with a GitHub App token, so the release pull request workflow fails until the App is configured. The tag and
  the GitHub release need no App: nothing runs on tags or releases.
- While the environment has reviewers, every publication waits for an approval, and a release asks twice (promotion
  and tag). A staged image is scanned again before promotion, so a vulnerability found after the merge stops it too.
- The committed charts show the last released version, while snapshots and releases stamp version, digest and
  dependency into a packaged copy. The umbrella chart's lock file is therefore generated, not committed.
- The publishing consequences of [decision 0006](0006-ship-a-service-module-a-service-chart-and-an-umbrella-chart.md)
  (raising a chart version by hand to release, the image tagged with its chart's `appVersion` by the publishing job)
  no longer hold; its decision on the three deliverables stands.
- Signing the artifacts with cosign is left for later; the provenance and SBOM attestations of the image and the charts
  are verifiable with the GitHub CLI.
