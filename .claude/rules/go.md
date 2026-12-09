---
paths:
  - "sandboxserver/**/*.go"
  - "testsuite/**/*.go"
  - "tools/**/*.go"
---

# Go

Three modules: `sandboxserver/` and `testsuite/` share `go.work`; `tools/` stays outside it, so its dependencies never
change the versions the other two build with. A new developer tool goes into `tools/go.mod` as a `tool` line and runs
through `go tool`; a new repository program goes beside `tools/images-multiarch/` and `tools/repo-check/`.

Judgment rules (no linter decides these):

- Wrap every returned error with what was being done: `fmt.Errorf("read %s: %w", name, err)`.
- Pass `context.Context` down from the caller; do not start a fresh one in library code.
- No mutable package state. Compiled regular expressions and constant tables are fine.
- Table tests with named cases; unit tests call `t.Parallel()`. The black-box suite stays serial.
- A package that starts goroutines has a `leak_test.go` with goleak, as in `sandboxserver/internal/idp/`.
- A parser of untrusted input gets a fuzz target with seeds in `testdata/fuzz/`, listed in `FUZZ_TARGETS` of the
  Makefile (`make fuzz`).
- Standard library first; a new dependency also needs an entry in the depguard allow list of `.golangci.yml`.

Left to the tools (`.golangci.yml` is authoritative):

- Formatting, lint, vet: `make lint`, `make vet` (`make lint-fix` applies the formatters).
- Coverage floors per module (`COVER_FLOOR_*` in the Makefile): `make cover`.
- Known vulnerabilities: `make vuln`. Module hygiene: `make tidy-check`.
