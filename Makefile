# Every target is named <domain>/<action> and lives in make/<domain>.mk; this file holds the settings, help and check.
# Every key of dev/sandbox/config/settings.env can be overridden: make sandbox/up LB_IP=172.30.255.201.
.DEFAULT_GOAL := help
.PHONY: help check

SETTINGS := dev/sandbox/config/settings.env
comma := ,

# Whether IDP was given on the command line or in the environment, before the defaults below set it.
IDP_ORIGIN := $(origin IDP)

# A Make variable or an environment variable wins over the default in settings.env.
define set_default
$(eval _k := $(word 1,$(subst =, ,$(1))))$(eval $(_k) ?= $(patsubst $(_k)=%,%,$(1)))
endef
$(foreach kv,$(shell grep -E '^[A-Z][A-Z0-9_]*=' $(SETTINGS)),$(call set_default,$(kv)))
export $(shell sed -n 's/^\([A-Z][A-Z0-9_]*\)=.*/\1/p' $(SETTINGS))

# make sandbox/up, the interactive target, and the host access to what it started (sandbox/idp-token, sandbox/ca) use
# UP_IDP unless IDP is given; the headless targets and the tests keep IDP.
ifneq ($(filter sandbox/up sandbox/idp-token sandbox/ca,$(MAKECMDGOALS)),)
ifeq ($(IDP_ORIGIN),undefined)
IDP := $(UP_IDP)
endif
endif

# The sandbox CLIs come from .tools/bin (make tools/install), never from a global install. Recipes name
# them by path because make runs a plain command line through the PATH it started with; PATH serves Tilt and shell lines.
TOOLS_BIN := $(CURDIR)/.tools/bin
export PATH := $(TOOLS_BIN):$(PATH)
KIND := $(TOOLS_BIN)/kind
TILT := $(TOOLS_BIN)/tilt
HELM := $(TOOLS_BIN)/helm
KUBECTL := $(TOOLS_BIN)/kubectl
HELM_UNITTEST := $(TOOLS_BIN)/helm-unittest

# Isolation: the developer's kube config and Helm repositories are never read or written.
export KUBECONFIG := $(CURDIR)/.tools/kubeconfig
export HELM_REPOSITORY_CONFIG := $(CURDIR)/.tools/helm/repositories.yaml
export HELM_REPOSITORY_CACHE := $(CURDIR)/.tools/helm/cache
export HELM_REGISTRY_CONFIG := $(CURDIR)/.tools/helm/registry.json

# The order matters: test.mk reads the module settings of go.mk and the ingress values of sandbox.mk.
include make/tools.mk make/sandbox.mk make/go.mk make/test.mk make/static.mk make/generate.mk make/charts.mk make/policy.mk make/publish.mk make/docs.mk

# One group per file, from the "## " comment of each target line; a target without one stays out of the list.
HELP_FILES := $(filter Makefile make/%.mk,$(MAKEFILE_LIST))
help: ## List the targets by domain
	@awk 'FNR == 1 { d = FILENAME; sub(/^make\//, "", d); sub(/\.mk$$/, "", d); if (d == "Makefile") d = "repository" } \
		/^[a-zA-Z0-9_.\/-]+:.*## / { t = $$0; sub(/:.*/, "", t); h = $$0; sub(/^[^#]*## /, "", h); \
		if (d != last) { printf "%s%s\n", (last == "" ? "" : "\n"), d; last = d } printf "  %-26s %s\n", t, h }' $(HELP_FILES)

# Every check that needs no cluster, as CI runs them; "done" means this passes.
check: ## Every check that needs no cluster, image build or long run
check: policy/repo policy/secrets policy/editorconfig policy/markdown go/build go/vet go/lint test/unit test/cover \
	go/vuln go/tidy-check static charts/check image/lint policy/renovate docs/check
