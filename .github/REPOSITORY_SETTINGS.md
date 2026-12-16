# Repository settings

For maintainers with admin access. The merge queue, the required checks and the review rules are repository settings, not files:

- Secret scanning with push protection is on. `make policy/secrets` runs gitleaks over the working tree, so a secret is caught before a push as well.
- Label `e2e/tests-full` (colour `d93f0b`, description "Sandbox e2e: run the full suite, including the node-level disruption tests"). No workflow reads the label `e2e/setups-all`: delete it from the repository.
- In the ruleset of `main`: require a pull request with a review from a code owner (`.github/CODEOWNERS`).
- In the same ruleset: turn on "Require merge queue" with merge method squash, build concurrency 2, a maximum group size of 1, "Only merge non-failing pull requests", a minimum of 1 pull request and a status check timeout of 90 minutes. Keep the maximum group size at 1: the release plan accepts only a release merge that is the last commit of its push, and a larger group can end the push on another commit, so the release is never published ([When a publication fails](PUBLISHING.md#when-a-publication-fails)).
- In the same ruleset, require the checks `Sandbox e2e`, `gatekeeper`, `Repository policy` and `Pull request title`, each from GitHub Actions. The job `Repository policy` is the one of the `Repository · Policy` workflow, which runs on every pull request. `gatekeeper` waits for every other check that reports, so the path-filtered checks need not be required one by one. Do not require the scenario checks (`Sandbox e2e · <scenario>`, such as `Sandbox e2e · mock`): which scenarios run changes with the paths a pull request touches.
- Without the queue the label still works on pull requests, but nothing runs the full suite on every merge; a manual run (`workflow_dispatch`) is then the only full run without the label.
- Merging: allow squash merging only (no merge commits, no rebase merging), with the pull request title as the commit subject and the pull request description as its body. The title becomes the one commit on `main` that release-please reads, and a `BREAKING CHANGE:` paragraph in the description becomes its footer.
- Publishing: the GitHub App, the environments `publish` (required reviewers, the gate before anything public) and `release` (the App's `RELEASE_APP_CLIENT_ID` and `RELEASE_APP_PRIVATE_KEY`), the tag ruleset for `v*` and the package settings are set up in the order of [Maintainer setup](#maintainer-setup), before the publishing workflows reach `main`.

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
   the settings above): the title is what release-please reads, and the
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
[Try a publication without publishing](PUBLISHING.md#try-a-publication-without-publishing).
