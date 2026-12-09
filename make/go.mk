# Go checks of every module (go/lint) or of one, named by its path (go/lint/test/e2e). A Go module is a directory up to
# three levels deep with a go.mod; its optional module.mk sets UNIT_PKGS, COVER_FLOOR and FUZZ_TARGETS. The workflow
# that checks a module runs these targets with GO_MODULES=<module>. golangci-lint, gotestsum and govulncheck are pinned
# in dev/tools/go.mod and run with go tool, so nothing is installed globally; GOWORK=off because go tool -modfile
# refuses workspace mode. The unit tests are in test.mk.
.PHONY: go/build go/vet go/lint go/lint-fix go/fmt go/vuln go/tidy-check go/summary

GO_MODULES_ALL := $(sort $(patsubst %/go.mod,%,$(foreach f,$(wildcard */go.mod */*/go.mod */*/*/go.mod),$(if $(filter .tools vendor node_modules,$(subst /, ,$(f))),,$(f)))))
GO_MODULES ?= $(GO_MODULES_ALL)
# The modules listed in go.work; the others (dev/tools/, see dev/tools/go.mod) build without the workspace.
GO_WORK_MODULES := $(shell sed -n 's|^[[:space:]]*\(use[[:space:]]*\)\{0,1\}\./\([^[:space:]]*[^[:space:]/]\).*|\2|p' go.work)
GO_TOOL := GOWORK=off go tool -modfile=$(CURDIR)/dev/tools/go.mod
# The same tools for checks that run outside a Go module (file arguments absolute, no cgo as above).
TOOLS_RUN := cd dev/tools && CGO_ENABLED=0 GOWORK=off go tool
# golangci-lint needs no cgo; without it a mismatched local C toolchain cannot break its link.
GOLANGCI_LINT := CGO_ENABLED=0 $(GO_TOOL) golangci-lint
REPORTS := $(CURDIR)/.tools/reports
# Report files of the module of a pattern rule, its path flattened (test/e2e: .tools/reports/test-e2e-*).
module_report = $(REPORTS)/$(subst /,-,$*)
# Coverage floor in percent of a module whose module.mk sets none; a lower floor in module.mk carries its reason.
COVER_FLOOR_DEFAULT := 70

# Reads <module>/module.mk into UNIT_PKGS_<module> (default ./...), COVER_FLOOR_<module> and FUZZ_TARGETS_<module>
# (package:function pairs; default none), so a module's file uses the plain names and can be copied as it is.
define module_settings
UNIT_PKGS :=
COVER_FLOOR :=
FUZZ_TARGETS :=
-include $(1)/module.mk
UNIT_PKGS_$(1) := $$(or $$(UNIT_PKGS),./...)
COVER_FLOOR_$(1) := $$(or $$(COVER_FLOOR),$(COVER_FLOOR_DEFAULT))
FUZZ_TARGETS_$(1) := $$(FUZZ_TARGETS)
endef
$(foreach m,$(GO_MODULES_ALL),$(eval $(call module_settings,$(m))))

go/build: $(addprefix go/build/,$(GO_MODULES)) ## Build every module and its test binaries (go/build/<module> for one)
go/vet: $(addprefix go/vet/,$(GO_MODULES)) ## go vet every module
go/lint: $(addprefix go/lint/,$(GO_MODULES)) ## gofmt and golangci-lint every module
go/lint-fix: $(addprefix go/lint-fix/,$(GO_MODULES)) ## Apply the fixes golangci-lint knows
go/fmt: $(addprefix go/fmt/,$(GO_MODULES)) ## Format every module with gofmt and golangci-lint fmt
go/vuln: $(addprefix go/vuln/,$(GO_MODULES)) ## govulncheck every module
go/summary: $(addprefix go/summary/,$(GO_MODULES)) ## Markdown summary of the unit and coverage reports
# dev/tools/go.mod pins the linters of every module, so its hygiene is checked whatever GO_MODULES says.
go/tidy-check: $(addprefix go/tidy-check/,$(sort $(GO_MODULES) dev/tools)) ## Check that go.mod and go.sum are tidy and verified

# A module outside go.work runs its plain go commands without the workspace.
$(foreach t,go/build go/vet,$(addprefix $(t)/,$(filter-out $(GO_WORK_MODULES),$(GO_MODULES_ALL)))): export GOWORK := off

# Compiles the test binaries too, so the black-box packages are checked without a cluster.
go/build/%:
	cd $* && go build ./... && go test -count=1 -run '^$$' ./... >/dev/null

go/lint/%:
	@cd $* && test -z "$$(gofmt -s -l .)" || { gofmt -s -l .; echo "$*: not gofmt -s clean, run make go/fmt"; exit 1; }
	cd $* && $(GOLANGCI_LINT) run ./...

go/lint-fix/%:
	cd $* && $(GOLANGCI_LINT) run --fix ./...

go/fmt/%:
	cd $* && gofmt -s -w . && $(GOLANGCI_LINT) fmt ./...

go/vet/%:
	cd $* && go vet ./...

# Markdown job summary from the reports of test/unit/% and test/cover/% (CI appends it to $GITHUB_STEP_SUMMARY). It
# runs no go command, so it needs no workspace setting: in dev/tools/, go tool cover fails while go.work is active.
go/summary/%:
	@reruns=0; test -s $(module_report)-reruns.txt && reruns=$$(awk 'END { print NR }' $(module_report)-reruns.txt); \
	coverage=$$(awk '/^total:/ { print $$3 }' $(module_report)-cover.txt 2>/dev/null); \
	printf '### %s\n\n| Check | Result |\n| --- | --- |\n| Coverage | %s |\n| Unit tests rerun after a failure | %s |\n' '$*' "$${coverage:-n/a}" "$$reruns"; \
	test "$$reruns" = 0 || { printf '\n```\n'; awk 1 $(module_report)-reruns.txt; printf '```\n'; }

go/vuln/%:
	cd $* && $(GO_TOOL) govulncheck ./...

go/tidy-check/%:
	cd $* && GOWORK=off go mod tidy -diff && GOWORK=off go mod verify
