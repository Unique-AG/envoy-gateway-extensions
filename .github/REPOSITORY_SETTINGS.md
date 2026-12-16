# Repository settings

For maintainers with admin access. The merge queue, the required checks and the review rules are repository settings, not files:

- Secret scanning with push protection is on. `make policy/secrets` runs gitleaks over the working tree, so a secret is caught before a push as well.
- Label `e2e/tests-full` (colour `d93f0b`, description "Sandbox e2e: run the full suite, including the node-level disruption tests"). The label `e2e/setups-all` no longer has an effect: delete it from the repository.
- In the ruleset of `main`: require a pull request with a review from a code owner (`.github/CODEOWNERS`).
- In the same ruleset: turn on "Require merge queue" with merge method squash, build concurrency 2, group size 1 to 5, "Only merge non-failing pull requests", a minimum of 1 pull request and a status check timeout of 90 minutes.
- In the same ruleset, require the checks `Sandbox e2e`, `gatekeeper`, `Repository policy` and `Pull request title`, each from GitHub Actions. The job `Repository policy` is the one of the `Repository · Policy` workflow, which runs on every pull request. `gatekeeper` waits for every other check that reports, so the path-filtered checks need not be required one by one. Do not require the scenario checks (`Sandbox e2e · <scenario>`, such as `Sandbox e2e · mock`): which scenarios run changes with the paths a pull request touches.
- Without the queue the two labels still work on pull requests, but nothing runs the full suite on every merge; a manual run (`workflow_dispatch`) is then the only full run without labels.
- Merging: allow squash merging only (no merge commits, no rebase merging), with the pull request title as the commit subject and the pull request description as its body. The title becomes the one commit on `main` that release-please reads, and a `BREAKING CHANGE:` paragraph in the description becomes its footer.
- Publishing: the GitHub App, the environments `publish` (required reviewers, the gate before anything public) and `release` (the App's `RELEASE_APP_CLIENT_ID` and `RELEASE_APP_PRIVATE_KEY`), the tag ruleset for `v*` and the package settings are set up in the order of [Maintainer setup](../docs/how-to/publish.md#maintainer-setup), before the publishing workflows reach `main`.
