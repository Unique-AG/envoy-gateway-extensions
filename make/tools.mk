# The CLIs of the sandbox (kind, Tilt, Helm, kubectl), pinned in dev/sandbox/config/tools.env and installed into .tools/bin.
.PHONY: tools/install tools/env

TOOLS_PINS := dev/sandbox/config/tools.env

# Each version is checked against the checksum its project publishes; a no-op while the pins are unchanged.
tools/install: ## Install the CLIs pinned in dev/sandbox/config/tools.env into .tools/bin
	cd dev/tools && CGO_ENABLED=0 GOWORK=off go run ./sandbox-tools -pins $(CURDIR)/$(TOOLS_PINS) -dir $(CURDIR)/.tools/bin

# A make target cannot change the shell it was started from; this prints the line that puts the pinned tools first on
# PATH: eval "$$(make -s tools/env)". Only that line goes to stdout, the output of make tools/install goes to stderr.
tools/env: ## Print the line that puts .tools/bin first on PATH, for eval
	@$(MAKE) --no-print-directory -s tools/install >&2
	@echo 'export PATH="$(CURDIR)/.tools/bin:$$PATH"'
