---
paths:
  - "test/e2e/**"
  - "dev/sandbox/{cni,gateways}/*/e2e.env"
---

# E2E tests

The e2e suite tests gateway behaviour from outside as a black box and knows nothing gateway-specific: everything comes
from environment variables (`test/e2e/README.md`). `test/e2e/internal/sandbox/contract.go` is the one place that names
routes, identities and the backend's JSON; change it together with `test/mock-services/`.

Judgment rules:

- Every black-box test carries a test ID (`TestT27...`) and a row in the README's catalogue; IDs are never reused.
- `Findingf` is only for a documented insecure outcome of that test. Everything else (transport errors, wrong
  status, panics) is a plain failure, which a known finding never hides.
- A gateway module lists its known gaps in its `e2e.env` (`E2E_KNOWN_FINDINGS`) with a one-line reason in its
  README. Only the IDs the README allows may be listed.
- Never sleep to wait for a state: poll with a deadline (the readiness wait, `poll` in `internal/cluster`). A sleep is
  only for a test that measures idle time itself.
- Tests that restart, kill or drain pods live in `nodelevel/`, restore the cluster in `t.Cleanup` and run last.
- A long test skips under `-short`, so `E2E_DEPTH=short` (the default in Tilt and CI) stays a few minutes.
- A test skips on its own only when an optional input is missing, and the skip message names that input.

Flaky tests: a rerun shown in the unit report or a scenario that passes only on retry is a bug to fix. Do not add
retries, longer timeouts or skips to make it green.

Left to the tools:

- A known finding that starts passing fails the suite (`remove T-xx from the known findings`), so the list cannot rot.
- Unit tests of the helpers: `make test/unit GO_MODULES=test/e2e` (reruns are reported), `make test/cover`.
- The suite itself: `make test/e2e` against a running sandbox, `make sandbox/start` for the whole chain.
