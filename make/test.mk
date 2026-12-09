# The test levels: unit tests of every Go module (test/unit, or test/unit/<module> for one) and the e2e tests against
# a running sandbox (test/e2e). The module settings come from go.mk; sandbox/e2e runs the e2e tests through Tilt.
.PHONY: test/unit test/cover test/fuzz test/e2e

UNIT_FLAGS := -race -shuffle=on -count=1 -timeout=5m
FUZZTIME ?= 30s

test/unit: $(addprefix test/unit/,$(GO_MODULES)) ## Unit tests of every module, one rerun on failure (test/unit/<module> for one)
test/cover: $(addprefix test/cover/,$(GO_MODULES)) ## Coverage of every module against its floor
test/fuzz: $(addprefix test/fuzz/,$(foreach m,$(GO_MODULES),$(if $(FUZZ_TARGETS_$(m)),$(m)))) ## Run the fuzz targets for FUZZTIME each

# The kind config tests of test/e2e render with the pinned Helm of .tools/bin and fail without it.
test/unit/test/e2e test/cover/test/e2e: tools/install

# A module outside go.work runs its plain go commands without the workspace.
$(foreach t,test/cover test/fuzz,$(addprefix $(t)/,$(filter-out $(GO_WORK_MODULES),$(GO_MODULES_ALL)))): export GOWORK := off

# JUnit report and one rerun of failed unit tests; the rerun list lands in .tools/reports/<module>-reruns.txt, with
# the slashes of the module path as hyphens.
test/unit/%:
	@mkdir -p $(REPORTS)
	cd $* && $(GO_TOOL) gotestsum --format pkgname-and-test-fails --junitfile $(module_report)-junit.xml --rerun-fails=1 --rerun-fails-report $(module_report)-reruns.txt --packages "$(UNIT_PKGS_$*)" -- $(UNIT_FLAGS)

test/cover/%:
	@mkdir -p $(REPORTS)
	cd $* && go test $(UNIT_FLAGS) -covermode=atomic -coverprofile=$(module_report)-cover.out $(UNIT_PKGS_$*) >/dev/null
	cd $* && go tool cover -html=$(module_report)-cover.out -o $(module_report)-cover.html
	cd $* && go tool cover -func=$(module_report)-cover.out >$(module_report)-cover.txt
	@awk -v floor=$(COVER_FLOOR_$*) '/^total:/ { sub("%", "", $$3); printf "$*: coverage %s%%, floor %s%%\n", $$3, floor; if ($$3 + 0 < floor) { print "$*: coverage below the floor"; exit 1 } }' $(module_report)-cover.txt

# Runs each of the module's FUZZ_TARGETS for FUZZTIME; make test/fuzz skips the modules without any.
test/fuzz/%:
	cd $* && $(foreach t,$(FUZZ_TARGETS_$*),go test -run '^$$' -fuzz '^$(lastword $(subst :, ,$(t)))$$' -fuzztime $(FUZZTIME) ./$(firstword $(subst :, ,$(t)))/ &&) true

# Environment of the e2e tests; the Tiltfile's e2e resource runs make test/e2e, so this is the only definition.
# Module e2e.env files add to it; comma lists are joined, other keys: the gateway module wins.
export GATEWAY_DOMAIN := $(NIP_DOMAIN)
export GATEWAY_PORT := $(if $(L2_DIRECT),443,$(if $(L2_FORWARDER),$(FORWARDER_HTTPS_PORT),$(SANDBOX_HOST_PORT)))
export GATEWAY_FALLBACK_ADDR := $(if $(L2_DIRECT),$(LB_IP),127.0.0.1):$(GATEWAY_PORT)
ifneq ($(L2_DIRECT),)
export GATEWAY_ADDR := $(LB_IP):$(GATEWAY_PORT)
endif
export E2E_INGRESS_MODE := $(INGRESS_MODE)
export E2E_KUBE_CONTEXT := $(CONTEXT)
export GATEWAY_CA_SECRET := cert-manager/sandbox-ca
define e2e_set
$(eval _k := $(word 1,$(subst =, ,$(1))))$(eval _v := $(patsubst $(_k)=%,%,$(1)))$(eval e2e_keys += $(_k))$(eval $(_k) := $(if $(filter $(_k),E2E_CAPABILITIES E2E_KNOWN_FINDINGS),$(if $(_e2e_$(_k)),$(_e2e_$(_k))$(comma))$(_v),$(_v)))$(eval _e2e_$(_k) := $($(_k)))
endef
$(foreach f,$(wildcard dev/sandbox/cni/$(CNI)/e2e.env dev/sandbox/gateways/$(GATEWAY)/e2e.env),$(foreach kv,$(shell grep -E '^[A-Z][A-Z0-9_]*=' $(f)),$(call e2e_set,$(kv))))
export $(e2e_keys)
ifneq ($(GATEWAY_METRICS_PATH),)
export GATEWAY_METRICS_URL := http://127.0.0.1:$(SANDBOX_METRICS_HOST_PORT)$(GATEWAY_METRICS_PATH)
endif

# The full run against the running sandbox (make test/e2e GO_TEST_FLAGS=-short for the short run).
# The node-level package restarts, kills and drains pods, so it runs on its own and last; the other packages come from
# go list, so a test added to nodelevel never runs twice.
# The forwarder of cilium-l2 mode is started here; one that Tilt runs with the same ports is reused.
test/e2e: tools/install sandbox/modules $(if $(L2_FORWARDER),sandbox/forwarder/up) ## Run the e2e tests against a running sandbox, node-level tests last
	cd test/e2e && go test -count=1 -timeout 60m $(GO_TEST_FLAGS) $$(go list ./... | grep -v '/nodelevel$$')
	cd test/e2e && go test -count=1 -timeout 60m $(GO_TEST_FLAGS) ./nodelevel/
