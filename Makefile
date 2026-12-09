# Plain kind creates the cluster; Tilt installs everything inside it (see dev/sandbox/README.md).
# Every key of dev/sandbox/settings.env can be overridden: make up INGRESS_MODE=cilium-l2.
.DEFAULT_GOAL := up
.PHONY: cluster up ci test restore down doctor tools tools-env network modules fwd-up fwd-run fwd-down
.PHONY: build lint lint-fix fmt vet unit cover summary vuln tidy-check fuzz e2e-changed
.PHONY: check repo-check docs secret-scan editorconfig-check markdown-lint renovate-check

SETTINGS := dev/sandbox/settings.env
comma := ,

# A Make variable or an environment variable wins over the default in settings.env.
define set_default
$(eval _k := $(word 1,$(subst =, ,$(1))))$(eval $(_k) ?= $(patsubst $(_k)=%,%,$(1)))
endef
$(foreach kv,$(shell grep -E '^[A-Z][A-Z0-9_]*=' $(SETTINGS)),$(call set_default,$(kv)))
export $(shell sed -n 's/^\([A-Z][A-Z0-9_]*\)=.*/\1/p' $(SETTINGS))

# kind, Tilt, Helm and kubectl come from .tools/bin (make tools), never from a global install. Recipes name them by
# path because make runs a plain command line through the PATH it started with; PATH serves Tilt and shell lines.
TOOLS_BIN := $(CURDIR)/.tools/bin
export PATH := $(TOOLS_BIN):$(PATH)
KIND := $(TOOLS_BIN)/kind
TILT := $(TOOLS_BIN)/tilt
HELM := $(TOOLS_BIN)/helm
KUBECTL := $(TOOLS_BIN)/kubectl
TOOLS_PINS := dev/sandbox/tools.env

# Isolation: the developer's kube config and Helm repositories are never read or written.
export KUBECONFIG := $(CURDIR)/.tools/kubeconfig
export HELM_REPOSITORY_CONFIG := $(CURDIR)/.tools/helm/repositories.yaml
export HELM_REPOSITORY_CACHE := $(CURDIR)/.tools/helm/cache
export HELM_REGISTRY_CONFIG := $(CURDIR)/.tools/helm/registry.json
# kind reuses an existing Docker network of this name instead of using the shared network kind.
export KIND_EXPERIMENTAL_DOCKER_NETWORK := $(DOCKER_NETWORK)

CONTEXT := kind-$(SANDBOX_CLUSTER)
KIND_NETWORKING := $(wildcard dev/sandbox/modules/cni/$(CNI)/kind-networking.yaml)
# Tilt resolves every path of the Tiltfiles against the directory of this file.
TILTFILE := dev/sandbox/Tiltfile
TILT_ARGS := --file $(TILTFILE) --port $(SANDBOX_TILT_PORT) --context $(CONTEXT) -- --cni=$(CNI) --gateway=$(GATEWAY) --suite=$(SUITE)

# Environment of the suite, the same values the Tiltfile hands to the suite stage.
# Module suite.env files add to it; comma lists are joined, other keys: the gateway module wins.
export GATEWAY_DOMAIN := $(NIP_DOMAIN)
# cilium-l2 with FORWARDER=off (Linux): the suite dials LB_IP:443 on the sandbox network, no forwarder runs.
L2_DIRECT := $(and $(filter cilium-l2,$(INGRESS_MODE)),$(filter off,$(FORWARDER)))
L2_FORWARDER := $(if $(L2_DIRECT),,$(filter cilium-l2,$(INGRESS_MODE)))
export GATEWAY_PORT := $(if $(L2_DIRECT),443,$(if $(L2_FORWARDER),$(FORWARDER_HTTPS_PORT),$(SANDBOX_HOST_PORT)))
export GATEWAY_FALLBACK_ADDR := $(if $(L2_DIRECT),$(LB_IP),127.0.0.1):$(GATEWAY_PORT)
ifneq ($(L2_DIRECT),)
export GATEWAY_ADDR := $(LB_IP):$(GATEWAY_PORT)
endif
export SUITE_INGRESS_MODE := $(INGRESS_MODE)
export SUITE_KUBE_CONTEXT := $(CONTEXT)
export GATEWAY_CA_SECRET := cert-manager/sandbox-ca
define suite_set
$(eval _k := $(word 1,$(subst =, ,$(1))))$(eval _v := $(patsubst $(_k)=%,%,$(1)))$(eval suite_keys += $(_k))$(eval $(_k) := $(if $(filter $(_k),SUITE_CAPABILITIES SUITE_KNOWN_FINDINGS),$(if $(_suite_$(_k)),$(_suite_$(_k))$(comma))$(_v),$(_v)))$(eval _suite_$(_k) := $($(_k)))
endef
$(foreach f,$(wildcard dev/sandbox/modules/cni/$(CNI)/suite.env dev/sandbox/modules/gateway/$(GATEWAY)/suite.env),$(foreach kv,$(shell grep -E '^[A-Z][A-Z0-9_]*=' $(f)),$(call suite_set,$(kv))))
export $(suite_keys)
ifneq ($(GATEWAY_METRICS_PATH),)
export GATEWAY_METRICS_URL := http://127.0.0.1:$(SANDBOX_METRICS_HOST_PORT)$(GATEWAY_METRICS_PATH)
endif

require_module = $(if $(wildcard dev/sandbox/modules/$(1)/$(2)/Tiltfile),,$(error unknown $(1) module '$(2)'; available: $(notdir $(patsubst %/,%,$(dir $(wildcard dev/sandbox/modules/$(1)/*/Tiltfile))))))

# Fails before anything is created when a module name is wrong or NIP_DOMAIN differs from the domain that
# dev/sandbox/certs and the Kong configuration name.
modules:
	$(call require_module,cni,$(CNI))
	$(call require_module,gateway,$(GATEWAY))
	$(if $(filter-out 127.0.0.1.nip.io,$(NIP_DOMAIN)),$(error NIP_DOMAIN must be 127.0.0.1.nip.io: dev/sandbox/certs and the Kong configuration name it))

# Installs the versions of $(TOOLS_PINS) into .tools/bin, each checked against the checksum its project publishes;
# a no-op while the pins are unchanged.
tools:
	cd dev/tools && CGO_ENABLED=0 GOWORK=off go run ./sandbox-tools -pins $(CURDIR)/$(TOOLS_PINS) -dir $(CURDIR)/.tools/bin

# A make target cannot change the shell it was started from; this prints the line that puts the pinned tools first on
# PATH: eval "$$(make -s tools-env)". Only that line goes to stdout, the output of make tools goes to stderr.
tools-env:
	@$(MAKE) --no-print-directory -s tools >&2
	@echo 'export PATH="$(CURDIR)/.tools/bin:$$PATH"'

network:
	docker network inspect $(DOCKER_NETWORK) >/dev/null 2>&1 || docker network create --subnet $(DOCKER_SUBNET) $(DOCKER_NETWORK)
	test "$$(docker network inspect $(DOCKER_NETWORK) -f '{{(index .IPAM.Config 0).Subnet}}')" = "$(DOCKER_SUBNET)" || { echo "Docker network $(DOCKER_NETWORK) does not have subnet $(DOCKER_SUBNET); run make down or change DOCKER_SUBNET"; exit 1; }

# The kind config is rendered when the cluster is created; Tilt checks the shape against the node labels.
# No --wait: the nodes stay NotReady until the CNI is installed by Tilt.
cluster: tools modules network
	@mkdir -p .tools/helm
	$(KIND) get clusters | grep -qx $(SANDBOX_CLUSTER) || { $(HELM) template sandbox-kind dev/sandbox/kind --set clusterName=$(SANDBOX_CLUSTER) --set cni=$(CNI) --set workers=$(WORKER_NODES) --set hostPort=$(SANDBOX_HOST_PORT) --set metricsHostPort=$(SANDBOX_METRICS_HOST_PORT) $(addprefix -f ,$(KIND_NETWORKING)) > .tools/kind-config.yaml && $(KIND) create cluster --name $(SANDBOX_CLUSTER) --image $(KIND_NODE_IMAGE) --config .tools/kind-config.yaml --kubeconfig $(KUBECONFIG); }
	$(KIND) export kubeconfig --name $(SANDBOX_CLUSTER) --kubeconfig $(KUBECONFIG)

up: cluster
	$(TILT) up $(TILT_ARGS)

# Everything is printed (about 1000 lines): --log-source build is shorter (about 300) but drops the error
# text of a failing local resource, and --log-level warn drops the output of a failing release.
TILT_CI_FLAGS ?=
# The whole chain: about 10 minutes before the suite, then the short suite (a few minutes) or the full one (up to 20).
CI_TIMEOUT ?= $(if $(filter full,$(SUITE)),50m,20m)

ci: cluster
	$(TILT) ci --timeout $(CI_TIMEOUT) $(TILT_CI_FLAGS) $(TILT_ARGS)

# Standalone full run against the running sandbox (make test GO_TEST_FLAGS=-short for the short run).
# The node-level tests restart, kill and drain pods, so they run separately and last.
# The forwarder of cilium-l2 mode is started here because the one Tilt runs ends with Tilt.
test: tools modules $(if $(L2_FORWARDER),fwd-up)
	cd test/e2e && go test -count=1 -timeout 60m $(GO_TEST_FLAGS) -skip '^TestT3[4-8]' ./...
	cd test/e2e && go test -count=1 -timeout 60m $(GO_TEST_FLAGS) ./nodelevel/

# Paths whose change needs a sandbox end-to-end run. The plan job of sandbox-e2e.yaml asks with BASE=<commit>;
# a developer: make e2e-changed BASE=origin/main. Prints true or false. An unusable BASE prints true, so the run is
# never skipped by mistake. The list names what the sandbox builds and runs (the server image, the suite, the tool
# installer), not every Go module, so it stays explicit.
E2E_PATHS := dev/sandbox test/mock-services test/e2e dev/tools/sandbox-tools Makefile go.work .github/actions/sandbox-tools \
	.github/actions/sandbox-diagnostics .github/workflows/sandbox-e2e.yaml
e2e-changed:
	@git diff --quiet $(BASE) HEAD -- $(E2E_PATHS) && echo false || echo true

# The node-level tests restore the cluster themselves; this repairs it after a killed run.
restore: tools
	$(KUBECTL) --context $(CONTEXT) uncordon -l sandbox.unique.test/pool
	$(KUBECTL) --context $(CONTEXT) wait --for=condition=Available deployment --all --all-namespaces --timeout=5m

# Reuses a running forwarder, also the one a running Tilt owns, when it publishes the requested ports; bound to
# 127.0.0.1 like the kind port mappings.
FWD_PORTS := 127.0.0.1:$(FORWARDER_HTTP_PORT) 127.0.0.1:$(FORWARDER_HTTPS_PORT)
fwd-up:
	@if [ "$$(docker inspect -f '{{.State.Running}}' gateway-sandbox-fwd 2>/dev/null)" = true ]; then got="$$(docker port gateway-sandbox-fwd 8080/tcp) $$(docker port gateway-sandbox-fwd 8443/tcp)"; test "$$got" = "$(FWD_PORTS)" || { echo "gateway-sandbox-fwd publishes $$got, not $(FWD_PORTS): run make fwd-down (or stop the Tilt that runs it) or use its ports"; exit 1; }; else $(MAKE) --no-print-directory fwd-down fwd-run; fi

fwd-run:
	docker run -d --name gateway-sandbox-fwd --network $(DOCKER_NETWORK) --restart unless-stopped -p 127.0.0.1:$(FORWARDER_HTTP_PORT):8080 -p 127.0.0.1:$(FORWARDER_HTTPS_PORT):8443 -v $(CURDIR)/dev/sandbox/forwarder/envoy.yaml:/etc/envoy/envoy.yaml:ro $(FORWARDER_IMAGE) -c /etc/envoy/envoy.yaml --concurrency 1

fwd-down:
	-docker rm --force gateway-sandbox-fwd

down: tools
	-$(TILT) down --file $(TILTFILE) --context $(CONTEXT) -- --cni=$(CNI) --gateway=$(GATEWAY) --suite=$(SUITE)
	$(MAKE) fwd-down
	$(KIND) delete cluster --name $(SANDBOX_CLUSTER) --kubeconfig $(KUBECONFIG)
	-docker network rm $(DOCKER_NETWORK)
	@rm -f .tools/kind-config.yaml

# The tools without a pin are checked first (make tools needs go); then the pinned ones are installed and reported.
doctor:
	@missing=; for t in docker python3 go curl git shasum; do command -v $$t >/dev/null 2>&1 || missing="$$missing $$t"; done; test -z "$$missing" || { echo "missing tools:$$missing"; exit 1; }
	@$(MAKE) --no-print-directory tools
	@for t in kind tilt helm kubectl; do test "$$(command -v $$t)" = "$(CURDIR)/.tools/bin/$$t" || { echo "$$t does not resolve to .tools/bin"; exit 1; }; done
	@echo "pinned tools in .tools/bin:"; kind version; tilt version; helm version --short; kubectl version --client
	@test -z "$(L2_FORWARDER)" || { busy=; for p in $(FORWARDER_HTTP_PORT) $(FORWARDER_HTTPS_PORT); do if [ -z "$$(docker ps -q --filter name=^gateway-sandbox-fwd$$ --filter publish=$$p)" ]; then curl -s -o /dev/null --max-time 2 http://127.0.0.1:$$p; [ $$? -eq 7 ] || busy="$$busy $$p"; fi; done; test -z "$$busy" || { echo "cilium-l2 mode: host port(s)$$busy in use; export FORWARDER_HTTP_PORT=19480 FORWARDER_HTTPS_PORT=19443"; exit 1; }; }
	@echo "doctor: all tools found"

# Go checks, one target per module (lint/<module>, such as lint/test/e2e) and one for all (lint). A Go module is a
# directory up to three levels deep with a go.mod, named by its path; its optional module.mk sets UNIT_PKGS,
# COVER_FLOOR and FUZZ_TARGETS. The workflow that checks a module runs these targets with GO_MODULES=<module>.
# golangci-lint, gotestsum and govulncheck are pinned in dev/tools/go.mod and run with go tool, so nothing is installed
# globally; GOWORK=off because go tool -modfile refuses workspace mode.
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
UNIT_FLAGS := -race -shuffle=on -count=1 -timeout=5m
# Coverage floor in percent of a module whose module.mk sets none; a lower floor in module.mk carries its reason.
COVER_FLOOR_DEFAULT := 70
FUZZTIME ?= 30s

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

build: $(addprefix build/,$(GO_MODULES))
lint: $(addprefix lint/,$(GO_MODULES))
lint-fix: $(addprefix lint-fix/,$(GO_MODULES))
fmt: $(addprefix fmt/,$(GO_MODULES))
vet: $(addprefix vet/,$(GO_MODULES))
unit: $(addprefix unit/,$(GO_MODULES))
cover: $(addprefix cover/,$(GO_MODULES))
summary: $(addprefix summary/,$(GO_MODULES))
vuln: $(addprefix vuln/,$(GO_MODULES))
fuzz: $(addprefix fuzz/,$(foreach m,$(GO_MODULES),$(if $(FUZZ_TARGETS_$(m)),$(m))))
# dev/tools/go.mod pins the linters of every module, so its hygiene is checked whatever GO_MODULES says.
tidy-check: $(addprefix tidy-check/,$(sort $(GO_MODULES) dev/tools))

# A module outside go.work runs its plain go commands without the workspace.
$(foreach t,build vet cover fuzz,$(addprefix $(t)/,$(filter-out $(GO_WORK_MODULES),$(GO_MODULES_ALL)))): export GOWORK := off

# Compiles the test binaries too, so the black-box packages are checked without a cluster.
build/%:
	cd $* && go build ./... && go test -count=1 -run '^$$' ./... >/dev/null

lint/%:
	@cd $* && test -z "$$(gofmt -s -l .)" || { gofmt -s -l .; echo "$*: not gofmt -s clean, run make fmt"; exit 1; }
	cd $* && $(GOLANGCI_LINT) run ./...

lint-fix/%:
	cd $* && $(GOLANGCI_LINT) run --fix ./...

fmt/%:
	cd $* && gofmt -s -w . && $(GOLANGCI_LINT) fmt ./...

vet/%:
	cd $* && go vet ./...

# JUnit report and one rerun of failed unit tests; the rerun list lands in .tools/reports/<module>-reruns.txt, with
# the slashes of the module path as hyphens.
unit/%:
	@mkdir -p $(REPORTS)
	cd $* && $(GO_TOOL) gotestsum --format pkgname-and-test-fails --junitfile $(module_report)-junit.xml --rerun-fails=1 --rerun-fails-report $(module_report)-reruns.txt --packages "$(UNIT_PKGS_$*)" -- $(UNIT_FLAGS)

cover/%:
	@mkdir -p $(REPORTS)
	cd $* && go test $(UNIT_FLAGS) -covermode=atomic -coverprofile=$(module_report)-cover.out $(UNIT_PKGS_$*) >/dev/null
	cd $* && go tool cover -html=$(module_report)-cover.out -o $(module_report)-cover.html
	cd $* && go tool cover -func=$(module_report)-cover.out >$(module_report)-cover.txt
	@awk -v floor=$(COVER_FLOOR_$*) '/^total:/ { sub("%", "", $$3); printf "$*: coverage %s%%, floor %s%%\n", $$3, floor; if ($$3 + 0 < floor) { print "$*: coverage below the floor"; exit 1 } }' $(module_report)-cover.txt

# Markdown job summary from the reports of unit/% and cover/% (CI appends it to $GITHUB_STEP_SUMMARY). It runs no go
# command, so it needs no workspace setting: in dev/tools/, go tool cover fails while go.work is active.
summary/%:
	@reruns=0; test -s $(module_report)-reruns.txt && reruns=$$(awk 'END { print NR }' $(module_report)-reruns.txt); \
	coverage=$$(awk '/^total:/ { print $$3 }' $(module_report)-cover.txt 2>/dev/null); \
	printf '### %s\n\n| Check | Result |\n| --- | --- |\n| Coverage | %s |\n| Unit tests rerun after a failure | %s |\n' '$*' "$${coverage:-n/a}" "$$reruns"; \
	test "$$reruns" = 0 || { printf '\n```\n'; awk 1 $(module_report)-reruns.txt; printf '```\n'; }

vuln/%:
	cd $* && $(GO_TOOL) govulncheck ./...

tidy-check/%:
	cd $* && GOWORK=off go mod tidy -diff && GOWORK=off go mod verify

# Runs each of the module's FUZZ_TARGETS for FUZZTIME; make fuzz skips the modules without any.
fuzz/%:
	cd $* && $(foreach t,$(FUZZ_TARGETS_$*),go test -run '^$$' -fuzz '^$(lastword $(subst :, ,$(t)))$$' -fuzztime $(FUZZTIME) ./$(firstword $(subst :, ,$(t)))/ &&) true

# Image and static checks. Linters without a Go module run from images pinned by digest or from a Python venv in
# .tools/py-*, so the workflows and a developer run the same versions (Renovate updates the annotated lines).
# renovate: datasource=docker depName=hadolint/hadolint
HADOLINT_IMAGE := hadolint/hadolint:v2.15.1@sha256:32dac94127fd60b7b7e3fbfc65e1383b9b5e25c9bfd7b8536de7a539fe68a12d
# renovate: datasource=docker depName=aquasec/trivy
TRIVY_IMAGE := aquasec/trivy:0.77.0@sha256:6c905f47039ccead7e05e9c452b9a880e02d5a410d7eb6b70fa71fd9f7f54a36
# renovate: datasource=docker depName=rhysd/actionlint
ACTIONLINT_IMAGE := rhysd/actionlint:1.7.12@sha256:b1934ee5f1c509618f2508e6eb47ee0d3520686341fec936f3b79331f9315667
# renovate: datasource=docker depName=davidanson/markdownlint-cli2
MARKDOWNLINT_IMAGE := davidanson/markdownlint-cli2:v0.24.2@sha256:c768e94d8bb161c449bde28f60656929ca1f02c3010a405f65c9cac71563a889
# renovate: datasource=docker depName=renovate/renovate
RENOVATE_IMAGE := renovate/renovate:45.15.1@sha256:0d37a781904ab1b7823111381afae912a12b669ea88ef7f63cd52fceb032158e
# renovate: datasource=pypi depName=yamllint
YAMLLINT_VERSION := 1.38.0
# JSON schemas of the CRDs (cert-manager, Cilium, Gateway API, Kong), pinned by commit.
# renovate: datasource=git-refs depName=https://github.com/datreeio/CRDs-catalog currentValue=main
CRDS_CATALOG_REF := b47880ea17febcd167ee477066b2dee882a5c37a
IMAGE ?= $(MOCK_SERVICES_IMAGE):local
# Platforms of the published mock-services image; every image pinned by digest must provide them too.
IMAGE_PLATFORMS := linux/amd64 linux/arm64
STATIC := .tools/static
# One environment per version, so an environment never holds another version than its name says.
PY := .tools/py-yamllint-$(YAMLLINT_VERSION)
PY_TOOLS := $(PY)/installed
# Plain manifests applied by the Tiltfiles; the values files and the Envoy config are not Kubernetes objects.
MANIFESTS := dev/sandbox/namespaces.yaml dev/sandbox/fixtures/dummy-secrets.yaml dev/sandbox/certs/issuers.yaml dev/sandbox/certs/certificates.yaml \
	dev/sandbox/modules/gateway/kong/kind/metrics-nodeport.yaml \
	$(wildcard dev/sandbox/modules/gateway/kong/kind/networkpolicy-*.yaml) \
	$(filter-out %/values.yaml,$(wildcard dev/sandbox/modules/gateway/kong/base/1-kong/*.yaml dev/sandbox/modules/gateway/kong/base/2-config/*.yaml))
# Skipped by group, version and kind: the kind config is read by kind, not the API server, and the Kubernetes
# schema catalog publishes no CustomResourceDefinition schema for 1.37 (the cert-manager chart ships its CRDs).
KUBECONFORM_SKIP := kind.x-k8s.io/v1alpha4/Cluster,apiextensions.k8s.io/v1/CustomResourceDefinition
.PHONY: image image-lint image-scan image-scan-platforms images-multiarch static helm-lint render kubeconform kube-linter
.PHONY: yamllint workflow-lint

image:
	docker build -t $(IMAGE) test/mock-services

image-lint:
	docker run --rm -i -v $(CURDIR)/.hadolint.yaml:/hadolint.yaml:ro $(HADOLINT_IMAGE) hadolint --config /hadolint.yaml - < test/mock-services/Dockerfile

# HIGH and CRITICAL findings with a fix available fail; the Trivy database is cached in .tools/trivy.
image-scan:
	docker run --rm -v /var/run/docker.sock:/var/run/docker.sock -v $(CURDIR)/.tools/trivy:/root/.cache/trivy $(TRIVY_IMAGE) image --exit-code 1 --severity HIGH,CRITICAL --ignore-unfixed --no-progress $(IMAGE)

# The classic Docker image store (as on the runners) holds one platform per tag: each platform is built (cross-compiled, from the build cache when
# present), loaded as $(IMAGE)-<arch> and scanned on its own.
image-scan-platforms:
	$(foreach p,$(IMAGE_PLATFORMS),docker buildx build --platform $(p) --load -t $(IMAGE)-$(notdir $(p)) test/mock-services && \
		$(MAKE) --no-print-directory image-scan IMAGE=$(IMAGE)-$(notdir $(p)) &&) true

# Fails when an image pinned by digest in a tracked file is not a multi-platform index with every IMAGE_PLATFORMS entry,
# so everything runs natively on Intel and Apple silicon; asks the registries through docker buildx imagetools.
images-multiarch:
	cd dev/tools && CGO_ENABLED=0 GOWORK=off go run ./images-multiarch -platforms '$(IMAGE_PLATFORMS)' $(CURDIR)

static: images-multiarch helm-lint kubeconform kube-linter yamllint workflow-lint

# Lints the local charts and renders them, plus cert-manager with the sandbox values, for the manifest checks.
# dev/sandbox/kind is linted without --strict: the kind config is not a Kubernetes object and has no metadata.name.
helm-lint: tools
	$(HELM) lint dev/sandbox/kind -f dev/sandbox/modules/cni/cilium/kind-networking.yaml
	$(HELM) lint --strict dev/sandbox/modules/cni/cilium/l2 --set lbIP=$(LB_IP)

# Renders what the Tiltfiles apply: the local charts, cert-manager with the sandbox values, and the apps manifests
# with SANDBOX_DOMAIN replaced as dev/sandbox/apps/Tiltfile does.
render: tools
	@mkdir -p $(STATIC)
	$(HELM) template sandbox-kind dev/sandbox/kind --set workers=$(WORKER_NODES) -f dev/sandbox/modules/cni/cilium/kind-networking.yaml > $(STATIC)/kind-config.yaml
	$(HELM) template cilium-l2 dev/sandbox/modules/cni/cilium/l2 --namespace kube-system --set lbIP=$(LB_IP) > $(STATIC)/cilium-l2.yaml
	$(HELM) template cert-manager oci://quay.io/jetstack/charts/cert-manager --version $(CERT_MANAGER_CHART_VERSION) --namespace cert-manager -f dev/sandbox/certs/values.yaml > $(STATIC)/cert-manager.yaml
	sed 's/SANDBOX_DOMAIN/$(NIP_DOMAIN)/g' dev/sandbox/apps/doubles.yaml > $(STATIC)/apps-doubles.yaml
	sed 's/SANDBOX_DOMAIN/$(NIP_DOMAIN)/g' dev/sandbox/apps/idp-route.yaml > $(STATIC)/apps-idp-route.yaml

# The Kubernetes schemas are those of the kind node image's version.
kubeconform: render
	$(TOOLS_RUN) kubeconform -strict -summary -kubernetes-version $(patsubst v%,%,$(word 2,$(subst :, ,$(word 1,$(subst @, ,$(KIND_NODE_IMAGE)))))) \
		-schema-location default -schema-location 'https://raw.githubusercontent.com/datreeio/CRDs-catalog/$(CRDS_CATALOG_REF)/{{.Group}}/{{.ResourceKind}}_{{.ResourceAPIVersion}}.json' \
		-skip $(KUBECONFORM_SKIP) $(abspath $(wildcard $(STATIC)/*.yaml) $(MANIFESTS))

# The sandbox's own manifests; the upstream cert-manager chart is schema-checked by kubeconform only.
kube-linter: render
	$(TOOLS_RUN) kube-linter lint --config $(CURDIR)/.kube-linter.yaml $(abspath $(STATIC)/cilium-l2.yaml $(STATIC)/apps-doubles.yaml $(STATIC)/apps-idp-route.yaml $(MANIFESTS))

$(PY_TOOLS):
	python3 -m venv $(PY) && $(PY)/bin/pip install --quiet --disable-pip-version-check yamllint==$(YAMLLINT_VERSION) && touch $@

yamllint: $(PY_TOOLS)
	$(PY)/bin/yamllint --strict -c .yamllint.yaml .

workflow-lint:
	docker run --rm -v $(CURDIR):/repo:ro -w /repo $(ACTIONLINT_IMAGE) -color

# Every check that needs no cluster, as CI runs them; "done" means this passes. The sandbox itself: make ci and make test.
check: repo-check secret-scan editorconfig-check markdown-lint build vet lint unit cover vuln tidy-check static image-lint \
	renovate-check

# Repository rules no other linter covers: make targets, paths, links and anchors in the Markdown, the Claude Code files,
# shell scripts, docs/reference/pins.md, decision records and workflow file names (dev/tools/repo-check).
repo-check:
	cd dev/tools && CGO_ENABLED=0 GOWORK=off go run ./repo-check $(CURDIR)

# Regenerates docs/reference/pins.md from the renovate comments; repo-check fails while it is stale.
docs:
	cd dev/tools && CGO_ENABLED=0 GOWORK=off go run ./repo-check -write $(CURDIR)

# gitleaks over the working tree, untracked files included; exemptions and their reasons are in .gitleaks.toml.
secret-scan:
	$(TOOLS_RUN) gitleaks dir --no-banner --redact --config $(CURDIR)/.gitleaks.toml $(CURDIR)

# The files git would commit, new ones too (editorconfig-checker alone reads only the tracked ones).
REPO_FILES = $(wildcard $(shell git ls-files --cached --others --exclude-standard))

editorconfig-check:
	@echo "editorconfig-checker: $(words $(REPO_FILES)) files"
	@$(TOOLS_RUN) editorconfig-checker -no-color $(abspath $(REPO_FILES))

markdown-lint:
	docker run --rm -v $(CURDIR):/workdir:ro $(MARKDOWNLINT_IMAGE)

renovate-check:
	docker run --rm -v $(CURDIR)/.github/renovate.json5:/config/renovate.json5:ro --entrypoint renovate-config-validator \
		$(RENOVATE_IMAGE) --strict --no-global /config/renovate.json5
