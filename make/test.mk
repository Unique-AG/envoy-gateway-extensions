# Unit tests of the Go modules and the e2e tests against a running sandbox.
.PHONY: test/unit test/cover test/fuzz test/bench test/bench-compare test/envoy test/e2e test/e2e-env test/redis-cluster

UNIT_FLAGS := -race -shuffle=on -count=1 -timeout=5m
# The Envoy of the ext-authz service's Envoy-in-the-loop tests: the proxy image the Envoy Gateway module runs, moved
# together with it.
# renovate: datasource=docker depName=docker.io/envoyproxy/envoy
ENVOY_TEST_IMAGE := docker.io/envoyproxy/envoy:distroless-v1.40.2@sha256:09ca6f2140a61ad8df11779a4a30d52b48433d444466328494f9188c9c35eded
ENVOY_TEST_COUNT ?= 1
FUZZTIME ?= 30s
BENCH_COUNT ?= 1
BENCH_TIME ?= 1s

test/unit: $(addprefix test/unit/,$(GO_MODULES)) ## Unit tests of every module, one rerun on failure (test/unit/<module> for one)
test/cover: $(addprefix test/cover/,$(GO_MODULES)) ## Coverage of every module against its floor
test/fuzz: $(addprefix test/fuzz/,$(foreach m,$(GO_MODULES),$(if $(FUZZ_TARGETS_$(m)),$(m)))) ## Run the fuzz targets for FUZZTIME each
test/bench: $(addprefix test/bench/,$(GO_MODULES)) ## Run the benchmarks BENCH_COUNT times for BENCH_TIME each into .tools/reports/<module>-bench.txt
test/bench-compare: ## Compare two outputs of test/bench with benchstat: OLD=<file> NEW=<file>
	$(if $(and $(OLD),$(NEW)),,$(error set OLD and NEW to two outputs of make test/bench))
	$(GO_TOOL) benchstat $(OLD) $(NEW)

# The kind config tests of test/e2e render with the pinned Helm of .tools/bin and fail without it.
test/unit/test/e2e test/cover/test/e2e: tools/install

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

# Without -race, which would measure the detector. No result fails the run: shared runners are too noisy for a
# threshold, so CI runs BENCH_TIME=1x only to prove that every benchmark still runs.
test/bench/%:
	@mkdir -p $(REPORTS)
	cd $* && go test -run '^$$' -bench . -benchmem -count $(BENCH_COUNT) -benchtime $(BENCH_TIME) ./... >$(module_report)-bench.txt; \
		status=$$?; cat $(module_report)-bench.txt; exit $$status

# One Envoy container in front of the service, which runs in the test process; ENVOY_TEST_COUNT repeats the run, to catch a
# flaky case. The unit tests leave the package out (the module's module.mk) because it needs Docker.
test/envoy: export GOWORK := off
test/envoy: ## Run the ext-authz service's Envoy-in-the-loop tests against the pinned Envoy image (needs Docker)
	docker pull --quiet $(ENVOY_TEST_IMAGE)
	cd services/envoy-gateway-ext-authz && ENVOY_IMAGE=$(ENVOY_TEST_IMAGE) go test -race -count=$(ENVOY_TEST_COUNT) -timeout=10m ./test/envoy/

# Environment of the e2e tests; the Tiltfile's e2e resource runs make test/e2e, so this is the only definition.
# Module e2e.env files add to it; comma lists are joined, other keys: the gateway module wins.
export GATEWAY_DOMAIN := $(SANDBOX_DOMAIN)
export GATEWAY_HOST_SERVICES := $(SANDBOX_HOST_SERVICES).$(SANDBOX_DOMAIN)
export GATEWAY_HOST_WEB := $(SANDBOX_HOST_WEB).$(SANDBOX_DOMAIN)
export GATEWAY_HOST_IDP := $(SANDBOX_HOST_IDP).$(SANDBOX_DOMAIN)
export GATEWAY_HOST_DOCS := $(SANDBOX_HOST_DOCS).$(SANDBOX_DOMAIN)
export GATEWAY_PORT := $(BROWSER_PORT)
export GATEWAY_FALLBACK_ADDR := $(if $(L2_DIRECT),$(LB_IP),127.0.0.1):$(GATEWAY_PORT)
ifneq ($(L2_DIRECT),)
export GATEWAY_ADDR := $(LB_IP):$(GATEWAY_PORT)
endif
export E2E_KUBE_CONTEXT := $(CONTEXT)
export GATEWAY_CA_SECRET := $(SANDBOX_CA_SECRET)
export GATEWAY_TICKET_REDIS_TOPOLOGY := $(TICKET_REDIS)
# Only the Envoy Gateway module's service can remove the key from the query, and only it reads the setting, alone or as
# the secondary of a combined module.
ifneq ($(filter envoy-gateway,$(GATEWAY) $(GATEWAY_PRIMARY) $(GATEWAY_SECONDARY)),)
export GATEWAY_API_KEY_QUERY_STRIPPED := $(API_KEY_STRIP_QUERY)
endif
export GATEWAY_TICKET_REDIS_PODS := app.kubernetes.io/part-of=ticket-redis
# The Gateway the routes of the route mode tests attach to; they run only where e2e.env names the mode annotation.
export GATEWAY_ROUTE_PARENT := $(GATEWAY_REF)
# A combined gateway module: each gateway on an address of its own, and with the forwarder the command that moves new
# connections between them (the suite appends <primary>/<secondary>).
ifneq ($(GATEWAY_SECONDARY),)
export GATEWAY_PRIMARY_ADDR := $(if $(L2_DIRECT),$(LB_IP):443,127.0.0.1:$(FORWARDER_PRIMARY_HTTPS_PORT))
export GATEWAY_SECONDARY_ADDR := $(if $(L2_DIRECT),$(LB_IP_ALT):443,127.0.0.1:$(FORWARDER_SECONDARY_HTTPS_PORT))
ifneq ($(L2_FORWARDER),)
export GATEWAY_SHIFT_COMMAND := $(FWD_SHIFT) -container $(FWD_NAME) -container-dir $(FWD_UPSTREAM_IN)
endif
endif
define e2e_set
$(eval _k := $(word 1,$(subst =, ,$(1))))$(eval _v := $(patsubst $(_k)=%,%,$(1)))$(eval e2e_keys += $(_k))$(eval $(_k) := $(if $(filter $(_k),E2E_CAPABILITIES E2E_KNOWN_FINDINGS),$(if $(_e2e_$(_k)),$(_e2e_$(_k))$(comma))$(_v),$(_v)))$(eval _e2e_$(_k) := $($(_k)))
endef
$(foreach f,$(wildcard dev/sandbox/cni/$(CNI)/e2e.env dev/sandbox/idps/$(IDP)/e2e.env dev/sandbox/gateways/$(GATEWAY)/e2e.env),$(foreach kv,$(shell grep -E '^[A-Z][A-Z0-9_]*=' $(f)),$(call e2e_set,$(kv))))
export $(e2e_keys)
ifneq ($(GATEWAY_METRICS_PATH),)
export GATEWAY_METRICS_URL := http://127.0.0.1:$(SANDBOX_METRICS_HOST_PORT)$(GATEWAY_METRICS_PATH)
endif

# The issuer the identity provider module's tokens carry, as the sandbox object derives it; each e2e recipe line sets it
# (from the shell, which sees what make exports).
IDP_ISSUER_ENV = GATEWAY_IDP_ISSUER="$$($(SANDBOX_VALUES) -issuer)" || exit 1; export GATEWAY_IDP_ISSUER;

# One export line with the environment above, for go test run by hand in test/e2e: eval "$(make -s test/e2e-env)".
e2e_env_keys := GATEWAY_DOMAIN GATEWAY_HOST_SERVICES GATEWAY_HOST_WEB GATEWAY_HOST_IDP GATEWAY_HOST_DOCS GATEWAY_PORT GATEWAY_FALLBACK_ADDR GATEWAY_ADDR GATEWAY_CA_SECRET GATEWAY_METRICS_URL E2E_KUBE_CONTEXT KUBECONFIG \
	GATEWAY_PRIMARY_ADDR GATEWAY_SECONDARY_ADDR GATEWAY_SHIFT_COMMAND GATEWAY_TICKET_REDIS_TOPOLOGY GATEWAY_TICKET_REDIS_PODS GATEWAY_ROUTE_PARENT GATEWAY_API_KEY_QUERY_STRIPPED
# Each value in double quotes inside the single-quoted echo, so a value with spaces (the shift command) stays one word.
dq := "
test/e2e-env: ## Print the export line of the e2e environment for a standalone go test run
	@$(IDP_ISSUER_ENV) echo 'export $(foreach k,$(sort $(e2e_env_keys) $(e2e_keys)),$(if $($(k)),$(k)=$(dq)$($(k))$(dq)))' "GATEWAY_IDP_ISSUER='$$GATEWAY_IDP_ISSUER'"

# The full run against the running sandbox (make test/e2e GO_TEST_FLAGS=-short for the short run).
# The node-level package restarts, kills and drains pods, and the coexistence package moves the traffic between the two
# gateways of a combined module, and the limits package pushes uploads of 500 MiB through the gateway, which stalls a
# stream of the streaming package for seconds (the proxy has a CPU limit), so each runs on its own after the others
# (limits, then coexistence); the other packages come from go list, so a test added to any never runs twice.
# The forwarder is started here; one that Tilt runs with the same ports is reused.
test/e2e: tools/install sandbox/modules $(if $(L2_FORWARDER),sandbox/forwarder/up) $(if $(GATEWAY_SECONDARY),$(FWD_SHIFT_BIN)) ## Run the e2e tests against a running sandbox, node-level tests last
	$(IDP_ISSUER_ENV) cd test/e2e && go test -count=1 -timeout 60m $(GO_TEST_FLAGS) $$(go list ./... | grep -v -e '/nodelevel$$' -e '/coexistence$$' -e '/limits$$')
	$(IDP_ISSUER_ENV) cd test/e2e && go test -count=1 -timeout 60m $(GO_TEST_FLAGS) ./limits/
	$(IDP_ISSUER_ENV) cd test/e2e && go test -count=1 -timeout 60m $(GO_TEST_FLAGS) ./coexistence/
	$(IDP_ISSUER_ENV) cd test/e2e && go test -count=1 -timeout 60m $(GO_TEST_FLAGS) ./nodelevel/

# The cluster announces its nodes by in-cluster names, so the test binary runs inside a node's pod and starts from that
# node; it reads the password redis-cli reads there. REDIS_CLUSTER_COUNT repeats the test, to catch a flaky run.
REDIS_CLUSTER_COUNT ?= 1
REDIS_CLUSTER_TEST := .tools/redis-cluster/ticket.test
REDIS_CLUSTER_PODS := -l $(GATEWAY_TICKET_REDIS_PODS),app.kubernetes.io/component=cluster-node
test/redis-cluster: tools/install ## Run the ticket store's Redis Cluster test against the sandbox started with TICKET_REDIS=cluster
	@mkdir -p $(dir $(REDIS_CLUSTER_TEST))
	cd services/envoy-gateway-ext-authz && CGO_ENABLED=0 GOOS=linux GOWORK=off go test -c -o $(CURDIR)/$(REDIS_CLUSTER_TEST) ./internal/authz/jwt/wsticket
	set -- $$($(KUBECTL) --context $(CONTEXT) get pods -A $(REDIS_CLUSTER_PODS) -o jsonpath='{.items[0].metadata.namespace} {.items[0].metadata.name}') && \
		test $$# -eq 2 || { echo "no Redis Cluster pod: start the sandbox with TICKET_REDIS=cluster"; exit 1; } && \
		$(KUBECTL) --context $(CONTEXT) cp $(REDIS_CLUSTER_TEST) "$$1/$$2:/tmp/ticket.test" && \
		$(KUBECTL) --context $(CONTEXT) exec -n "$$1" "$$2" -- env TEST_REDIS_CLUSTER_ADDRS=127.0.0.1:6379 \
			/tmp/ticket.test -test.run '^TestRedisStoreRealCluster$$' -test.v -test.count=$(REDIS_CLUSTER_COUNT)
