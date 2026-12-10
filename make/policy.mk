# Rules that hold for every file of the repository: references, secrets, editorconfig, Markdown, the Renovate config
# and the generated pins page.
.PHONY: policy/repo policy/pins policy/secrets policy/editorconfig policy/markdown policy/renovate

# renovate: datasource=docker depName=davidanson/markdownlint-cli2
MARKDOWNLINT_IMAGE := davidanson/markdownlint-cli2:v0.24.2@sha256:c768e94d8bb161c449bde28f60656929ca1f02c3010a405f65c9cac71563a889
# renovate: datasource=docker depName=renovate/renovate
RENOVATE_IMAGE := renovate/renovate:45.15.1@sha256:0d37a781904ab1b7823111381afae912a12b669ea88ef7f63cd52fceb032158e

# Repository rules no other linter covers: make targets, paths, links and anchors in the Markdown, the Claude Code files,
# shell scripts, docs/reference/pins.md, decision records, workflow shape, workflow file names and module workflows
# (dev/tools/repo-check).
policy/repo: ## Repository rules: Markdown references, Claude Code files, shell scripts, pins page, decision records, workflow shape and names, module workflows
	cd dev/tools && CGO_ENABLED=0 GOWORK=off go run ./repo-check $(CURDIR)

# Regenerates docs/reference/pins.md from the renovate comments; policy/repo fails while it is stale.
policy/pins: ## Regenerate docs/reference/pins.md
	cd dev/tools && CGO_ENABLED=0 GOWORK=off go run ./repo-check -write $(CURDIR)

# gitleaks over the working tree, untracked files included; exemptions and their reasons are in .gitleaks.toml.
policy/secrets: ## gitleaks over the working tree
	$(TOOLS_RUN) gitleaks dir --no-banner --redact --config $(CURDIR)/.gitleaks.toml $(CURDIR)

# The files git would commit, new ones too (editorconfig-checker alone reads only the tracked ones).
REPO_FILES = $(wildcard $(shell git ls-files --cached --others --exclude-standard))

policy/editorconfig: ## editorconfig-checker of the files git would commit
	@echo "editorconfig-checker: $(words $(REPO_FILES)) files"
	@$(TOOLS_RUN) editorconfig-checker -no-color $(abspath $(REPO_FILES))

policy/markdown: ## markdownlint of every Markdown file
	docker run --rm -v $(CURDIR):/workdir:ro $(MARKDOWNLINT_IMAGE)

policy/renovate: ## Validate the Renovate config
	docker run --rm -v $(CURDIR)/.github/renovate.json5:/config/renovate.json5:ro --entrypoint renovate-config-validator \
		$(RENOVATE_IMAGE) --strict --no-global /config/renovate.json5
