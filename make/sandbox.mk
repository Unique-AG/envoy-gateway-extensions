# The kind sandbox: plain kind creates the cluster, Tilt installs everything inside it (see dev/sandbox/README.md).
.PHONY: sandbox/modules sandbox/values sandbox/values-files sandbox/network sandbox/cluster sandbox/up sandbox/start sandbox/e2e sandbox/e2e-changed sandbox/restore
.PHONY: sandbox/forwarder/config sandbox/forwarder/up sandbox/forwarder/run sandbox/forwarder/serve sandbox/forwarder/down
.PHONY: sandbox/lb-ip sandbox/down sandbox/doctor sandbox/diagnostics sandbox/idp-token sandbox/ca sandbox/route-parents sandbox/shift
.PHONY: sandbox/monitoring-check

# kind reuses an existing Docker network of this name instead of using the shared network kind.
export KIND_EXPERIMENTAL_DOCKER_NETWORK := $(DOCKER_NETWORK)
# Helm plugins (the route post-renderer of a combined gateway module) stay in .tools like the repositories.
export HELM_PLUGINS := $(CURDIR)/.tools/helm/plugins

# A combined gateway module names the two modules it runs in its gateways.env (GATEWAY_PRIMARY, GATEWAY_SECONDARY);
# for every other module both stay empty.
-include dev/sandbox/gateways/$(GATEWAY)/gateways.env

CONTEXT := kind-$(SANDBOX_CLUSTER)
KIND_NETWORKING := $(wildcard dev/sandbox/cni/$(CNI)/kind-networking.yaml)
# The kind config chart takes every value from the settings (the static checks render it with the same ones).
KIND_VALUES := --set clusterName=$(SANDBOX_CLUSTER) --set cni=$(CNI) --set idp=$(IDP) --set metricsHostPort=$(SANDBOX_METRICS_HOST_PORT) --set metricsNodePort=$(SANDBOX_METRICS_NODE_PORT) \
	--set-string registryAuthFile=$(SANDBOX_REGISTRY_AUTH)
# Tilt resolves every path of the Tiltfiles against the directory of this file.
TILTFILE := dev/sandbox/Tiltfile
TILT_BASE := --file $(TILTFILE) --port $(SANDBOX_TILT_PORT) --context $(CONTEXT)
TILT_MODULES := --cni=$(CNI) --idp=$(IDP) --gateway=$(GATEWAY) --monitoring=$(MONITORING)
TILT_FLAGS := -- $(TILT_MODULES) --depth=$(E2E_DEPTH)
TILT_ARGS := $(TILT_BASE) $(TILT_FLAGS)
# sandbox/up never registers the e2e stage, whatever E2E_DEPTH says.
TILT_UP_ARGS := $(TILT_BASE) -- $(TILT_MODULES) --depth=off

# FORWARDER=off (Linux): the e2e tests dial LB_IP:443 on the sandbox network, no forwarder runs.
L2_DIRECT := $(filter off,$(FORWARDER))
L2_FORWARDER := $(if $(L2_DIRECT),,yes)
# The port a client dials on the host: derived once here for the e2e tests and for the issuer and the origins of the
# sandbox object (make sandbox/values).
BROWSER_PORT := $(if $(L2_DIRECT),443,$(FORWARDER_HTTPS_PORT))

# A module is the folder of its name: dev/sandbox/cni/$(CNI), dev/sandbox/idps/$(IDP) and dev/sandbox/gateways/$(GATEWAY).
require_module = $(if $(wildcard dev/sandbox/$(2)/$(3)/Tiltfile),,$(error unknown $(1) module '$(3)' (no dev/sandbox/$(2)/$(3)/Tiltfile); available: $(notdir $(patsubst %/,%,$(dir $(wildcard dev/sandbox/$(2)/*/Tiltfile))))))

# Fails before anything is created when a module name is wrong, the domain is empty or LB_IP lies outside the network.
sandbox/modules: sandbox/lb-ip ## Check the module names, the domain and LB_IP before anything is created
	$(call require_module,cni,cni,$(CNI))
	$(call require_module,idp,idps,$(IDP))
	$(call require_module,gateway,gateways,$(GATEWAY))
	$(if $(SANDBOX_DOMAIN),,$(error SANDBOX_DOMAIN must not be empty: every sandbox host is a name under it))

# A wrong LB_IP fails late, at the forwarder or the readiness check.
sandbox/lb-ip: ## Check that LB_IP and LB_IP_ALT lie inside DOCKER_SUBNET
	cd dev/tools && CGO_ENABLED=0 GOWORK=off go run ./lbip-check -ip $(LB_IP) -subnet $(DOCKER_SUBNET)
	cd dev/tools && CGO_ENABLED=0 GOWORK=off go run ./lbip-check -setting LB_IP_ALT -ip $(LB_IP_ALT) -subnet $(DOCKER_SUBNET)

# The sandbox object every local chart gets (the Gateway, the CA Secret, the mock endpoints, the IdP's issuer and the
# browser origins, the listeners, the announced addresses), derived once from the settings and three values files: Tilt
# reads it from here and make static/render passes the same. A combined module's listeners are those of its primary.
SANDBOX_ROLES := dev/sandbox/workloads/mock-services/values.yaml
SANDBOX_IDP := dev/sandbox/idps/$(IDP)/values.yaml
SANDBOX_LISTENERS := dev/sandbox/gateways/$(or $(GATEWAY_PRIMARY),$(GATEWAY))/chart/values.yaml
# A recipe line, which sees the host labels and the domain make exports; test.mk asks it for the issuer alone (-issuer).
SANDBOX_VALUES = cd dev/tools && CGO_ENABLED=0 GOWORK=off go run ./sandbox-values -gateway-ref $(GATEWAY_REF) -ca-secret $(SANDBOX_CA_SECRET) -roles $(CURDIR)/$(SANDBOX_ROLES) -idp $(CURDIR)/$(SANDBOX_IDP) -listeners $(CURDIR)/$(SANDBOX_LISTENERS) -browser-port $(BROWSER_PORT)
sandbox/values: ## Print the sandbox object of the local charts as JSON
	@$(SANDBOX_VALUES)

sandbox/values-files: ## Print the files the sandbox object is derived from
	@echo $(SANDBOX_ROLES) $(SANDBOX_IDP) $(SANDBOX_LISTENERS)

sandbox/network: ## Create the Docker network of the sandbox
	docker network inspect $(DOCKER_NETWORK) >/dev/null 2>&1 || docker network create --subnet $(DOCKER_SUBNET) $(DOCKER_NETWORK)
	test "$$(docker network inspect $(DOCKER_NETWORK) -f '{{(index .IPAM.Config 0).Subnet}}')" = "$(DOCKER_SUBNET)" || { echo "Docker network $(DOCKER_NETWORK) does not have subnet $(DOCKER_SUBNET); run make sandbox/down or change DOCKER_SUBNET"; exit 1; }

# The kind config is rendered when the cluster is created; Tilt checks the shape against the node labels.
# No --wait: the nodes stay NotReady until the CNI is installed by Tilt.
sandbox/cluster: tools/install sandbox/modules sandbox/network ## Create the Docker network and the kind cluster
	@mkdir -p .tools/helm
	$(KIND) get clusters | grep -qx $(SANDBOX_CLUSTER) || { $(HELM) template sandbox-kind dev/sandbox/platform/kind $(KIND_VALUES) $(addprefix -f ,$(KIND_NETWORKING)) > .tools/kind-config.yaml && $(KIND) create cluster --name $(SANDBOX_CLUSTER) --image $(KIND_NODE_IMAGE) --config .tools/kind-config.yaml --kubeconfig $(KUBECONFIG); }
	$(KIND) export kubeconfig --name $(SANDBOX_CLUSTER) --kubeconfig $(KUBECONFIG)

sandbox/up: sandbox/cluster ## Create the cluster and run Tilt with its UI, without the e2e tests (make test/e2e runs them)
	$(TILT) up $(TILT_UP_ARGS)

# Everything is printed (about 1000 lines): --log-source build is shorter (about 300) but drops the error
# text of a failing local resource, and --log-level warn drops the output of a failing release.
TILT_CI_FLAGS ?=
# The chain alone takes about 10 minutes; the e2e tests add a few (short) or up to 20 (full).
START_TIMEOUT ?= 20m
CI_TIMEOUT ?= $(if $(filter full,$(E2E_DEPTH)),50m,$(START_TIMEOUT))

sandbox/start: sandbox/cluster ## Create the cluster and bring it up without UI and without the e2e tests (CI)
	$(TILT) ci --timeout $(START_TIMEOUT) $(TILT_CI_FLAGS) $(TILT_UP_ARGS)

sandbox/e2e: sandbox/cluster ## Create the cluster, bring it up without UI and run the e2e tests (E2E_DEPTH)
	$(TILT) ci --timeout $(CI_TIMEOUT) $(TILT_CI_FLAGS) $(TILT_ARGS)

# Paths whose change needs a sandbox end-to-end run. The plan job of sandbox-e2e.yaml asks with BASE=<commit>;
# a developer: make sandbox/e2e-changed BASE=origin/main. Prints true or false. An unusable BASE prints true, so the
# run is never skipped by mistake. The list names what the sandbox builds and runs (the server image, the e2e tests,
# the tool installer), not every Go module, so it stays explicit.
E2E_PATHS := dev/sandbox test/mock-services test/e2e services charts dev/tools/sandbox-tools dev/tools/sandbox-values dev/tools/lbip-check \
	dev/tools/route-parents dev/tools/forwarder-shift dev/tools/monitoring-check \
	dev/tools/go.mod dev/tools/go.sum Makefile make go.work \
	.github/actions/sandbox-tools .github/actions/sandbox-diagnostics .github/workflows/sandbox-e2e.yaml
sandbox/e2e-changed: ## Print whether the change since BASE needs a sandbox end-to-end run
	@git diff --quiet $(BASE) HEAD -- $(E2E_PATHS) && echo false || echo true

# Paths that decide whether a pull request also runs the real Zitadel: its module, the code that provisions it and the
# suite's token source. Same contract as sandbox/e2e-changed.
ZITADEL_PATHS := dev/sandbox/idps/zitadel test/mock-services/internal/idpsetup test/e2e/internal/sandbox .github/workflows/sandbox-e2e.yaml
sandbox/zitadel-changed: ## Print whether the change since BASE needs a sandbox end-to-end run on Zitadel
	@git diff --quiet $(BASE) HEAD -- $(ZITADEL_PATHS) && echo false || echo true

# Host access to the running sandbox (dev/tools/sandbox-access): it dials the address a client dials, as test/e2e does,
# and verifies the gateway against the CA of the cluster.
SANDBOX_ACCESS = cd dev/tools && CGO_ENABLED=0 GOWORK=off go run ./sandbox-access
SANDBOX_ACCESS_FLAGS = -kubectl $(KUBECTL) -context $(CONTEXT) -ca-secret $(SANDBOX_CA_SECRET)
IDP_USER ?= sandbox-user-1
CA_FILE ?= $(CURDIR)/.tools/sandbox-ca.crt

# stdout is the token alone, so make -s sandbox/idp-token can sit in a command substitution.
sandbox/idp-token: ## Print an access token of a machine user (IDP_USER) of the identity provider on stdout (IDP defaults to UP_IDP)
	@$(MAKE) --no-print-directory -s tools/install >&2
	@$(SANDBOX_ACCESS) token $(SANDBOX_ACCESS_FLAGS) -addr $(if $(L2_DIRECT),$(LB_IP),127.0.0.1):$(BROWSER_PORT) -user $(IDP_USER)

sandbox/ca: ## Write the public certificate of the sandbox CA to CA_FILE (.tools/sandbox-ca.crt), to import by choice
	@$(MAKE) --no-print-directory -s tools/install >&2
	@$(SANDBOX_ACCESS) ca $(SANDBOX_ACCESS_FLAGS) -out $(CA_FILE)

# The readiness check of the optional monitoring stage (dev/tools/monitoring-check): the stack's Prometheus reports every
# scrape job of MONITORING_JOBS up and its Grafana lists every dashboard UID of MONITORING_DASHBOARDS. The gateway module
# that delivers the scrapes and dashboards runs it from Tilt with its lists.
MONITORING_JOBS ?=
MONITORING_DASHBOARDS ?=
GRAFANA_PATH ?= /
sandbox/monitoring-check: tools/install ## Wait until Prometheus reports MONITORING_JOBS up and Grafana lists MONITORING_DASHBOARDS
	cd dev/tools && CGO_ENABLED=0 GOWORK=off go run ./monitoring-check -kubectl $(KUBECTL) -context $(CONTEXT) -release $(MONITORING_REF) \
		-grafana-path $(GRAFANA_PATH) $(addprefix -job ,$(MONITORING_JOBS)) $(addprefix -dashboard ,$(MONITORING_DASHBOARDS))

# The node-level tests restore the cluster themselves; this repairs it after a killed run.
sandbox/restore: tools/install ## Uncordon the workers after a killed node-level run
	$(KUBECTL) --context $(CONTEXT) uncordon -l sandbox.unique.test/pool
	$(KUBECTL) --context $(CONTEXT) wait --for=condition=Available deployment --all --all-namespaces --timeout=5m

# The state of a failed run for the CI artifact: every command may fail (no cluster, a pod already gone) without
# ending the collection, so the target always succeeds. The pods that are not Ready also get their description and
# last log lines.
CI_DIR ?= .tools/ci
sandbox/diagnostics: ## Write the cluster state of a failed run to CI_DIR (.tools/ci)
	@mkdir -p $(CI_DIR)
	-docker ps -a > $(CI_DIR)/docker-ps.txt 2>&1
	-$(KUBECTL) get nodes -o wide > $(CI_DIR)/nodes.txt 2>&1
	-$(KUBECTL) get pods -A -o wide > $(CI_DIR)/pods.txt 2>&1
	-$(KUBECTL) get events -A --sort-by=.lastTimestamp > $(CI_DIR)/events.txt 2>&1
	-$(KUBECTL) get pods -A -o json 2>/dev/null | jq -r '.items[] | select(.status.phase != "Succeeded") | select(any(.status.conditions[]?; .type == "Ready" and .status != "True")) | .metadata.namespace + " " + .metadata.name' | while read -r ns name; do echo "=== $$ns/$$name"; $(KUBECTL) describe pod -n "$$ns" "$$name"; $(KUBECTL) logs -n "$$ns" "$$name" --all-containers --prefix --tail=200; done > $(CI_DIR)/not-ready-pods.txt 2>&1

# The forwarder container and the ports it listens on inside; the host ports are FORWARDER_HTTP_PORT and
# FORWARDER_HTTPS_PORT. The chart renders the Envoy config with the same values. A combined gateway module adds a
# listener per gateway (FORWARDER_PRIMARY_HTTPS_PORT, FORWARDER_SECONDARY_HTTPS_PORT) and spreads the other two over both
# gateways by the endpoint files in FWD_UPSTREAM, which make sandbox/shift replaces.
FWD_NAME := $(SANDBOX_CLUSTER)-fwd
FWD_HTTP := 8080
FWD_HTTPS := 8443
FWD_PRIMARY := 8444
FWD_SECONDARY := 8445
FWD_CHART := dev/sandbox/platform/forwarder
FWD_UPSTREAM := .tools/forwarder-upstream
FWD_UPSTREAM_IN := /etc/envoy/upstream
FWD_VALUES := --set lbIP=$(LB_IP) --set httpPort=$(FWD_HTTP) --set httpsPort=$(FWD_HTTPS) \
	$(if $(GATEWAY_SECONDARY),--set lbIPAlt=$(LB_IP_ALT) --set primaryPort=$(FWD_PRIMARY) --set secondaryPort=$(FWD_SECONDARY) --set upstreamDir=$(FWD_UPSTREAM_IN))
FWD_CONFIG := .tools/forwarder-envoy.yaml
# The program that writes the endpoint files; test.mk hands its command line to the coexistence tests.
FWD_SHIFT_BIN := .tools/forwarder-shift
FWD_SHIFT = $(CURDIR)/$(FWD_SHIFT_BIN) -dir $(CURDIR)/$(FWD_UPSTREAM) -primary $(LB_IP) -secondary $(LB_IP_ALT)

$(FWD_SHIFT_BIN): $(wildcard dev/tools/forwarder-shift/*.go)
	cd dev/tools && CGO_ENABLED=0 GOWORK=off go build -o $(CURDIR)/$(FWD_SHIFT_BIN) ./forwarder-shift

# Rendered on every start, so the LB_IP and ports in use are always those of the settings or of a make variable; a
# combined module starts with every new connection on the primary.
sandbox/forwarder/config: tools/install $(if $(GATEWAY_SECONDARY),$(FWD_SHIFT_BIN)) ## Render the forwarder's Envoy config from the settings into .tools/
	$(HELM) template sandbox-forwarder $(FWD_CHART) $(FWD_VALUES) > $(FWD_CONFIG)
	$(if $(GATEWAY_SECONDARY),$(FWD_SHIFT) 100/0)

# Reuses a running forwarder, also the one a running Tilt owns, when it publishes the requested ports; bound to
# 127.0.0.1 like the kind port mappings.
FWD_PORTS := 127.0.0.1:$(FORWARDER_HTTP_PORT) 127.0.0.1:$(FORWARDER_HTTPS_PORT) \
	$(if $(GATEWAY_SECONDARY),127.0.0.1:$(FORWARDER_PRIMARY_HTTPS_PORT) 127.0.0.1:$(FORWARDER_SECONDARY_HTTPS_PORT))
FWD_INNER_PORTS := $(FWD_HTTP) $(FWD_HTTPS) $(if $(GATEWAY_SECONDARY),$(FWD_PRIMARY) $(FWD_SECONDARY))
sandbox/forwarder/up: ## Start the cilium-l2 forwarder unless one with the same ports runs
	@if [ "$$(docker inspect -f '{{.State.Running}}' $(FWD_NAME) 2>/dev/null)" = true ]; then got="$$(docker port $(FWD_NAME) | sed 's/.* -> //' | sort | tr '\n' ' ')"; want="$$(echo $(strip $(FWD_PORTS)) | tr ' ' '\n' | sort | tr '\n' ' ')"; test "$$got" = "$$want" || { echo "$(FWD_NAME) publishes $$got, not $(strip $(FWD_PORTS)): run make sandbox/forwarder/down (or stop the Tilt that runs it) or use its ports"; exit 1; }; else $(MAKE) --no-print-directory sandbox/forwarder/down sandbox/forwarder/run; fi

# The container is defined once: run keeps it in the background across reboots, serve (Tilt's serve_cmd) keeps it in
# the foreground and removes it on exit, so Tilt owns it while it runs. The endpoint folder is writable: make
# sandbox/shift renames inside the container, where Envoy's file watch sees it.
FWD_CONTAINER := docker run --name $(FWD_NAME) --network $(DOCKER_NETWORK) $(foreach p,$(join $(addsuffix :,$(FWD_PORTS)),$(FWD_INNER_PORTS)),-p $(p)) -v $(CURDIR)/$(FWD_CONFIG):/etc/envoy/envoy.yaml:ro \
	$(if $(GATEWAY_SECONDARY),-v $(CURDIR)/$(FWD_UPSTREAM):$(FWD_UPSTREAM_IN))
FWD_ENVOY := $(FORWARDER_IMAGE) -c /etc/envoy/envoy.yaml --concurrency 1

sandbox/forwarder/run: sandbox/forwarder/config ## Run a new forwarder container in the background
	$(FWD_CONTAINER) -d --restart unless-stopped $(FWD_ENVOY)

sandbox/forwarder/serve: sandbox/forwarder/config ## Run the forwarder in the foreground, replacing a running one (Tilt's serve_cmd)
	-@docker rm --force $(FWD_NAME) >/dev/null 2>&1
	exec $(FWD_CONTAINER) --rm $(FWD_ENVOY)

sandbox/forwarder/down: ## Remove the forwarder container
	-docker rm --force $(FWD_NAME)

# The traffic shift of a combined gateway module, the kind stand-in for the switch of an edge pool: new connections
# through the forwarder's ports follow WEIGHTS, open connections stay on their gateway. WEIGHTS=100/0 rolls back.
WEIGHTS ?= 100/0
sandbox/shift: $(FWD_SHIFT_BIN) ## Spread new connections over the two gateways of a combined module (WEIGHTS=<primary>/<secondary>, 100/0 rolls back)
	$(if $(GATEWAY_SECONDARY),,$(error GATEWAY=$(GATEWAY) runs one gateway: make sandbox/shift needs a combined gateway module))
	$(if $(L2_FORWARDER),,$(error FORWARDER=off: the shift happens at the forwarder, run with FORWARDER=on))
	$(FWD_SHIFT) -container $(FWD_NAME) -container-dir $(FWD_UPSTREAM_IN) $(WEIGHTS)

# The Helm post-renderer of a combined gateway module, as a plugin under HELM_PLUGINS; the module's Tiltfile runs this
# before any release, the render of make static/render included.
ROUTE_PARENTS_PLUGIN := $(HELM_PLUGINS)/sandbox-route-parents
sandbox/route-parents: ## Build the Helm post-renderer that puts the routes on both gateways of a combined module
	@mkdir -p $(ROUTE_PARENTS_PLUGIN)
	cd dev/tools && CGO_ENABLED=0 GOWORK=off go build -o $(ROUTE_PARENTS_PLUGIN)/route-parents ./route-parents
	cp dev/tools/route-parents/plugin.yaml $(ROUTE_PARENTS_PLUGIN)/plugin.yaml

sandbox/down: tools/install ## Delete the cluster, the Docker network and the forwarder
	-$(TILT) down --file $(TILTFILE) --context $(CONTEXT) $(TILT_FLAGS)
	$(MAKE) sandbox/forwarder/down
	$(KIND) delete cluster --name $(SANDBOX_CLUSTER) --kubeconfig $(KUBECONFIG)
	-docker network rm $(DOCKER_NETWORK)
	@rm -rf .tools/kind-config.yaml $(FWD_CONFIG) $(FWD_UPSTREAM)

# The tools without a pin are checked first (make tools/install needs go); then the pinned ones are installed and
# reported.
sandbox/doctor: ## Check the required tools and show the pinned versions
	@missing=; for t in docker python3 go curl git shasum; do command -v $$t >/dev/null 2>&1 || missing="$$missing $$t"; done; test -z "$$missing" || { echo "missing tools:$$missing"; exit 1; }
	@$(MAKE) --no-print-directory tools/install
	@for t in kind tilt helm kubectl; do test "$$(command -v $$t)" = "$(CURDIR)/.tools/bin/$$t" || { echo "$$t does not resolve to .tools/bin"; exit 1; }; done
	@echo "pinned tools in .tools/bin:"; kind version; tilt version; helm version --short; kubectl version --client
	@test -z "$(L2_FORWARDER)" || { busy=; for p in $(FORWARDER_HTTP_PORT) $(FORWARDER_HTTPS_PORT) $(if $(GATEWAY_SECONDARY),$(FORWARDER_PRIMARY_HTTPS_PORT) $(FORWARDER_SECONDARY_HTTPS_PORT)); do if [ -z "$$(docker ps -q --filter name=^$(FWD_NAME)$$ --filter publish=$$p)" ]; then curl -s -o /dev/null --max-time 2 http://127.0.0.1:$$p; [ $$? -eq 7 ] || busy="$$busy $$p"; fi; done; test -z "$$busy" || { echo "cilium-l2 mode: host port(s)$$busy in use; export FORWARDER_HTTP_PORT=$(FORWARDER_FALLBACK_HTTP_PORT) FORWARDER_HTTPS_PORT=$(FORWARDER_FALLBACK_HTTPS_PORT)"; exit 1; }; }
	@$(MAKE) --no-print-directory sandbox/lb-ip
	@echo "doctor: all tools found"

# Paths that decide whether a pull request also runs the Envoy Gateway and combined scenarios: everything those
# scenarios build and run, which is every path of sandbox/e2e-changed except the Zitadel module (both scenarios use the
# mock identity provider).
# Same contract as sandbox/e2e-changed.
ENVOY_PATHS := $(E2E_PATHS) ':!dev/sandbox/idps/zitadel'
sandbox/envoy-changed: ## Print whether the change since BASE needs a sandbox end-to-end run on Envoy Gateway
	@git diff --quiet $(BASE) HEAD -- $(ENVOY_PATHS) && echo false || echo true
