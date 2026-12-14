---
paths:
  - "**/*.go"
  - "**/go.mod"
  - "**/module.mk"
  - "make/go.mk"
  - "make/test.mk"
---

# Go

A Go module is a directory up to three levels deep with a `go.mod`, named by its path; `make/go.mk` finds it, so
nothing lists module names, and a `go.mod` header or package comment states the purpose, never the tools, programs or
packages it holds. A module either joins `go.work` (for editors only: every per-module make target runs with `GOWORK=off`) or stays
outside it like `dev/tools/`, whose pinned tools must never change the versions the workspace builds with. A new developer tool goes
into `dev/tools/go.mod` as a `tool` line and runs through `go tool`; a new repository program goes into its own
directory under `dev/tools/`.

A module's `module.mk` sets `UNIT_PKGS` (default `./...`), `COVER_FLOOR` (default `COVER_FLOOR_DEFAULT` of
`make/go.mk`) and `FUZZ_TARGETS` (default none), as in `test/mock-services/module.mk`. Exactly one workflow runs the
action `.github/actions/go-module` with `module: <module path>`: the service's workflow, or a `go-<name>.yaml` of its own,
named after the last path segment (`go-e2e.yaml` for `test/e2e`).

Judgment rules (no linter decides these):

- Wrap every returned error with what was being done: `fmt.Errorf("read %s: %w", name, err)`.
- Pass `context.Context` down from the caller; do not start a fresh one in library code.
- No mutable package state. Compiled regular expressions, constant tables, suite singletons behind `sync.Once` and
  `go:embed` data are fine.
- Table tests with named cases; unit tests call `t.Parallel()`. The black-box suite stays serial.
- A package that starts goroutines has a `leak_test.go` with goleak, as in `test/mock-services/internal/idp/`.
- A parser of untrusted input gets a fuzz target with seeds in `testdata/fuzz/`, listed in `FUZZ_TARGETS` of its
  module's `module.mk` (`make test/fuzz`).
- Standard library first; a new dependency also needs an entry in the depguard allow list of `.golangci.yml`.

Left to the tools (`.golangci.yml` is authoritative):

- Formatting, lint, vet: `make go/lint`, `make go/vet` (`make go/lint-fix` applies the formatters).
- Coverage floors: `make test/cover`. Known vulnerabilities: `make go/vuln`. Module hygiene: `make go/tidy-check`.
- Each module checked by exactly one workflow: `make policy/repo`. Any target takes `GO_MODULES=<module>`.
