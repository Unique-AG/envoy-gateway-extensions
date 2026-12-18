# Repository settings

For maintainers with admin access. The merge queue, the required checks and the review rules are repository settings, not files:

- Secret scanning with push protection is on. `make policy/secrets` runs gitleaks over the working tree, so a secret is caught before a push as well.
- Label `e2e/tests-full` (colour `d93f0b`, description "Sandbox e2e: run the full suite, including the node-level disruption tests").
- Label `e2e/full` (colour `d93f0b`, description "Sandbox e2e: run what the merge queue runs, the full suite on every scenario"). No workflow reads the label `e2e/setups-all`: delete it from the repository.
- In the first ruleset of `main`: require a pull request with one approval, which CodeRabbit gives when it finds nothing blocking, and no code-owner review. In a second ruleset of `main`, require a review from a code owner (`.github/CODEOWNERS`) and let the Platform team bypass it in pull requests.
- In the same ruleset: the merge queue is on, with merge method squash, grouping strategy "All green", at most 1 entry to build, at most 1 entry to merge, a minimum of 1 entry and no wait. The repository definition in the infrastructure repository (`providers/github/unique-ag/repos/envoy-gateway-extensions.yaml`) sets exactly these. It does not set the status check timeout: the live value is 60 minutes, a setting made by hand. Keep the maximum group size at 1: the release plan accepts only a release merge that is the last commit of its push, and a larger group can end the push on another commit, so the release is never published ([When a publication fails](PUBLISHING.md#when-a-publication-fails)).
- In the same ruleset, require the checks `gatekeeper`, `Sandbox e2e`, `Repository policy` and `Pull request title`, each from GitHub Actions. The infrastructure repository sets only `gatekeeper`; add the other three by hand. The job `Repository policy` is the one of the `Repository · Policy` workflow, which runs on every pull request. `gatekeeper` waits for every other check that reports, so the path-filtered checks need not be required one by one. Do not require the scenario checks (`Sandbox e2e · <scenario>`, such as `Sandbox e2e · mock`): which scenarios run changes with the paths a pull request touches.
- Without the queue the label still works on pull requests, but nothing runs the full suite on every merge; a manual run (`workflow_dispatch`) is then the only full run without the label.
- Merging: allow squash merging only (no merge commits, no rebase merging), with the pull request title as the commit subject and the pull request description as its body. The title becomes the one commit on `main` that release-please reads, and a `BREAKING CHANGE:` paragraph in the description becomes its footer.
- Publishing: the environment `publish` (required reviewers, the gate before anything public), the tag ruleset for `v*` and the package settings are set up in the order of [Maintainer setup](#maintainer-setup), before the publishing workflows reach `main`.
- Reminders: the environment `notify` has no required reviewers and limits deployment branches to `main`, so a branch run cannot read its secret `SLACK_LEGACY_WEBHOOK_URL` (the organization's shared legacy Slack webhook). The secret is declared under that environment in the repository definition in the infrastructure repository. A secret set by hand is deleted there.
- Documentation site: GitHub Pages with the source "GitHub Actions", and the environment `github-pages` limited to deployments from `main` ([The documentation site](PUBLISHING.md#the-documentation-site)).

## Maintainer setup

For maintainers with admin access. Everything below is a setting, not a file. Do it in this order, before this
repository's publishing workflows first reach `main`: from then on every merge that changes what is published starts a
publication.

1. Create the environment `publish`. Add the maintainers as required reviewers and limit its deployment branches to
   `main`. Promotion and the tag job wait for their approval; removing the reviewers later lets publishing run
   unattended.
2. Keep `main` on squash merges only, with the pull request title as the commit subject and the description as its
   body, the merge queue on squash, and `Pull request title` among the required checks (see
   the settings above): the title is what release-please reads, and the
   release plan checks it.
3. Add a tag ruleset for `v*` that blocks updating and deleting tags, so a published tag never moves. Leave creating
   tags allowed: the tag job creates them with `GITHUB_TOKEN`.
4. In the organisation's package settings, let GitHub Actions create packages, and make sure no package named
   `envoy-gateway-ext-authz`, `helm-charts/envoy-gateway-ext-authz`, `helm-charts/envoy-gateway-extensions` or
   `envoy-gateway-extensions-staging/…` belongs to another repository.
5. After the first publication, link the chart packages `helm-charts/envoy-gateway-ext-authz` and
   `helm-charts/envoy-gateway-extensions` to this repository in their package settings (the image links itself through
   its `org.opencontainers.image.source` label), so they inherit the repository's access.
6. GHCR creates a package private. Make the packages `envoy-gateway-ext-authz`, `helm-charts/envoy-gateway-ext-authz`
   and `helm-charts/envoy-gateway-extensions` public in their package settings, once. The staging packages under
   `envoy-gateway-extensions-staging/` stay private: the gate and the scan pull them with the workflow's token.

A dry run of the pipeline is possible from the first merge on; see
[Try a publication without publishing](PUBLISHING.md#try-a-publication-without-publishing).
