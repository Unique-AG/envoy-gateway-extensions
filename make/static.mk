# Static checks of the charts, manifests, YAML and workflows (static/*) and the mock-services image (image/*). Linters
# without a Go module run from images pinned by digest or from a Python venv in .tools/py-*, so the workflows and a
# developer run the same versions (Renovate updates the annotated lines).
.PHONY: static static/helm static/render static/kubeconform static/kube-linter static/yaml static/workflows
.PHONY: image/build image/lint image/scan image/scan-platforms image/multiarch

# renovate: datasource=docker depName=hadolint/hadolint
HADOLINT_IMAGE := hadolint/hadolint:v2.15.1@sha256:32dac94127fd60b7b7e3fbfc65e1383b9b5e25c9bfd7b8536de7a539fe68a12d
# renovate: datasource=docker depName=aquasec/trivy
TRIVY_IMAGE := aquasec/trivy:0.77.0@sha256:6c905f47039ccead7e05e9c452b9a880e02d5a410d7eb6b70fa71fd9f7f54a36
# renovate: datasource=docker depName=rhysd/actionlint
ACTIONLINT_IMAGE := rhysd/actionlint:1.7.12@sha256:b1934ee5f1c509618f2508e6eb47ee0d3520686341fec936f3b79331f9315667
# renovate: datasource=pypi depName=yamllint
YAMLLINT_VERSION := 1.38.0
# JSON schemas of the CRDs the sandbox installs, pinned by commit.
# renovate: datasource=git-refs depName=https://github.com/datreeio/CRDs-catalog currentValue=main
CRDS_CATALOG_REF := b47880ea17febcd167ee477066b2dee882a5c37a
IMAGE ?= $(MOCK_SERVICES_IMAGE):local
# Platforms of the published mock-services image; every image pinned by digest must provide them too.
IMAGE_PLATFORMS := linux/amd64 linux/arm64
STATIC := .tools/static
# One environment per version, so an environment never holds another version than its name says.
PY := .tools/py-yamllint-$(YAMLLINT_VERSION)
PY_TOOLS := $(PY)/installed
# The local charts under dev/sandbox; a new module's charts and files are picked up without an edit.
HELM_CHARTS := $(patsubst %/Chart.yaml,%,$(shell find dev/sandbox -name Chart.yaml | sort))
KIND_CHART := dev/sandbox/platform/kind
# The forwarder chart renders an Envoy bootstrap, which is not a Kubernetes object either.
FORWARDER_CHART := dev/sandbox/platform/forwarder
KIND_NETWORKING_FILES := $(sort $(wildcard dev/sandbox/cni/*/kind-networking.yaml))
MODULE_CHARTS := $(filter dev/sandbox/cni/% dev/sandbox/gateways/%,$(HELM_CHARTS))
# The upstream charts the Tiltfiles install, rendered with the sandbox values. The repository URLs repeat those of the
# Tiltfiles and CHART_REGISTRY that of lib/sandbox.star.
CILIUM_REPO := https://helm.cilium.io
KONG_REPO := https://charts.konghq.com
CHART_REGISTRY := oci://ghcr.io/unique-ag/helm-charts
KONG_DIR := dev/sandbox/gateways/kong
# The sandbox object, as Tilt passes it to every local chart; derived once per run. The Gateway of the application
# releases is the same setting.
SANDBOX_JSON = $(or $(_sandbox_json),$(eval _sandbox_json := $(shell $(MAKE) --no-print-directory -s sandbox/values))$(or $(_sandbox_json),$(error make sandbox/values printed nothing)))
SANDBOX_SET = --set-json 'sandbox=$(SANDBOX_JSON)'
GATEWAY_NS := $(firstword $(subst /, ,$(GATEWAY_REF)))
GATEWAY_NAME := $(word 2,$(subst /, ,$(GATEWAY_REF)))
WORKLOADS_DIR := dev/sandbox/workloads
# The application charts render routes and Cilium network policies only when the cluster serves those APIs, which the
# sandbox installs before them (the Gateway API CRDs, Cilium).
APP_API_VERSIONS := --api-versions gateway.networking.k8s.io/v1 --api-versions gateway.networking.k8s.io/v1/HTTPRoute \
	--api-versions cilium.io/v2 --api-versions cilium.io/v2/CiliumNetworkPolicy
# Plain manifests applied by the Tiltfiles: the YAML of the modules and the platform without Helm templates, values
# files, charts, the kind networking files and the forwarder (the values files and the Envoy config are not Kubernetes
# objects).
MANIFESTS := $(shell find dev/sandbox/cni dev/sandbox/gateways dev/sandbox/platform -name '*.yaml' -not -name 'values*.yaml' \
	-not -name Chart.yaml -not -name kind-networking.yaml -not -path '*/templates/*' -not -path '*/forwarder/*' | sort)
# Skipped by group, version and kind: the kind config is read by kind, not the API server, and the Kubernetes
# schema catalog publishes no CustomResourceDefinition schema for 1.37 (the cert-manager chart ships its CRDs).
KUBECONFORM_SKIP := kind.x-k8s.io/v1alpha4/Cluster,apiextensions.k8s.io/v1/CustomResourceDefinition

static: image/multiarch static/helm static/kubeconform static/kube-linter static/yaml static/workflows ## Every static check and the image pin check

image/build: ## Build the mock-services image as IMAGE
	docker build -t $(IMAGE) test/mock-services

image/lint: ## hadolint the mock-services Dockerfile
	docker run --rm -i -v $(CURDIR)/.hadolint.yaml:/hadolint.yaml:ro $(HADOLINT_IMAGE) hadolint --config /hadolint.yaml - < test/mock-services/Dockerfile

# HIGH and CRITICAL findings with a fix available fail; the Trivy database is cached in .tools/trivy.
image/scan: ## Trivy scan of the built image IMAGE
	docker run --rm -v /var/run/docker.sock:/var/run/docker.sock -v $(CURDIR)/.tools/trivy:/root/.cache/trivy $(TRIVY_IMAGE) image --exit-code 1 --severity HIGH,CRITICAL --ignore-unfixed --no-progress $(IMAGE)

# The classic Docker image store (as on the runners) holds one platform per tag: each platform is built (cross-compiled,
# from the build cache when present), loaded as $(IMAGE)-<arch> and scanned on its own.
image/scan-platforms: ## Build and scan the image for every platform of IMAGE_PLATFORMS
	$(foreach p,$(IMAGE_PLATFORMS),docker buildx build --platform $(p) --load -t $(IMAGE)-$(notdir $(p)) test/mock-services && \
		$(MAKE) --no-print-directory image/scan IMAGE=$(IMAGE)-$(notdir $(p)) &&) true

# Fails when an image pinned by digest in a tracked file is not a multi-platform index with every IMAGE_PLATFORMS entry,
# so everything runs natively on Intel and Apple silicon; asks the registries through docker buildx imagetools.
image/multiarch: ## Check that every image pinned by digest is a multi-platform index
	cd dev/tools && CGO_ENABLED=0 GOWORK=off go run ./images-multiarch -platforms '$(IMAGE_PLATFORMS)' $(CURDIR)

# The kind config chart is linted without --strict, once per CNI networking file: the kind config is not a Kubernetes
# object and has no metadata.name. The forwarder chart is linted the same way. Every other chart gets the sandbox values
# it needs (lbIP, domain).
static/helm: tools/install ## helm lint of the local charts
	$(foreach f,$(KIND_NETWORKING_FILES),$(HELM) lint $(KIND_CHART) $(KIND_VALUES) -f $(f) &&) true
	$(HELM) lint $(FORWARDER_CHART) $(FWD_VALUES)
	$(foreach c,$(filter-out $(KIND_CHART) $(FORWARDER_CHART),$(HELM_CHARTS)),$(HELM) lint --strict $(c) --set lbIP=$(LB_IP) --set domain=$(SANDBOX_DOMAIN) $(SANDBOX_SET) &&) true

# Renders what the Tiltfiles install, local and upstream charts, with the values the Tiltfiles set (both parts of the
# base chart in one file, the untagged mock-services image). helm template fetches the remote charts but needs no
# cluster. Left out is what Tilt computes while it runs: pod-template checksums, affinities and the image tag.
static/render: tools/install ## Render the charts and manifests the Tiltfiles apply into .tools/static
	@mkdir -p $(STATIC)
	$(foreach f,$(KIND_NETWORKING_FILES),$(HELM) template sandbox-kind $(KIND_CHART) $(KIND_VALUES) --set cni=$(notdir $(patsubst %/,%,$(dir $(f)))) -f $(f) > $(STATIC)/kind-config-$(notdir $(patsubst %/,%,$(dir $(f)))).yaml &&) true
	$(foreach c,$(MODULE_CHARTS),$(HELM) template $(subst /,-,$(patsubst dev/sandbox/%,%,$(c))) $(c) --set lbIP=$(LB_IP) --set domain=$(SANDBOX_DOMAIN) $(SANDBOX_SET) --set kind.metricsNodePort=$(SANDBOX_METRICS_NODE_PORT) > $(STATIC)/module-$(subst /,-,$(patsubst dev/sandbox/%,%,$(c))).yaml &&) true
	$(HELM) template cert-manager oci://quay.io/jetstack/charts/cert-manager --version $(CERT_MANAGER_CHART_VERSION) --namespace cert-manager -f dev/sandbox/platform/certs/values.yaml > $(STATIC)/cert-manager.yaml
	$(HELM) template cilium cilium --repo $(CILIUM_REPO) --version $(CILIUM_CHART_VERSION) --namespace kube-system \
		-f dev/sandbox/cni/cilium/values.yaml --set k8sServiceHost=$(SANDBOX_CLUSTER)-control-plane > $(STATIC)/upstream-cilium.yaml
	$(foreach m,nodeport cilium-l2,$(HELM) template kong ingress --repo $(KONG_REPO) --version $(KONG_CHART_VERSION) --namespace $(GATEWAY_NS) \
		-f $(KONG_DIR)/values-kong.yaml -f $(KONG_DIR)/values-kong-kind.yaml -f $(KONG_DIR)/values-kong-$(m).yaml \
		--set gateway.replicaCount=$(GATEWAY_REPLICAS) $(if $(filter 1,$(GATEWAY_REPLICAS)),--set gateway.podDisruptionBudget.enabled=false) \
		$(if $(filter nodeport,$(m)),--set gateway.proxy.tls.nodePort=$(SANDBOX_NODE_PORT)) \
		$(if $(filter cilium-l2,$(m)),--set-string 'gateway.proxy.annotations.lbipam\.cilium\.io/ips=$(LB_IP)') > $(STATIC)/upstream-kong-$(m).yaml &&) true
	$(HELM) template kong-plugins $(CHART_REGISTRY)/kong-plugins --version $(KONG_PLUGINS_CHART_VERSION) --namespace $(GATEWAY_NS) \
		-f $(KONG_DIR)/values-plugins.yaml > $(STATIC)/upstream-kong-plugins.yaml
	$(foreach r,echo echo-v2 stream,$(HELM) template sandbox-$(r) $(CHART_REGISTRY)/backend-service --version $(BACKEND_SERVICE_CHART_VERSION) --namespace apps $(APP_API_VERSIONS) \
		-f $(WORKLOADS_DIR)/values-backend.yaml -f $(WORKLOADS_DIR)/values-$(r).yaml --set routes.hostname=gateway.$(SANDBOX_DOMAIN) \
		--set routes.gateway.name=$(GATEWAY_NAME) --set routes.gateway.namespace=$(GATEWAY_NS) \
		$(if $(filter echo-v2,$(r)),--set 'extraRoutes.versioned-2026-03-01.parentRefs[0].name=$(GATEWAY_NAME)' --set 'extraRoutes.versioned-2026-03-01.parentRefs[0].namespace=$(GATEWAY_NS)') \
		--set image.repository=$(MOCK_SERVICES_IMAGE) > $(STATIC)/upstream-sandbox-$(r).yaml &&) true
	$(HELM) template sandbox-web $(CHART_REGISTRY)/web-app --version $(WEB_APP_CHART_VERSION) --namespace apps $(APP_API_VERSIONS) -f $(WORKLOADS_DIR)/values-web.yaml \
		--set routes.hostname=next.$(SANDBOX_DOMAIN) --set routes.gateway.name=$(GATEWAY_NAME) --set routes.gateway.namespace=$(GATEWAY_NS) \
		--set image.repository=$(MOCK_SERVICES_IMAGE) > $(STATIC)/upstream-sandbox-web.yaml
	$(HELM) template sandbox-base dev/sandbox/platform/base --namespace default --set domain=$(SANDBOX_DOMAIN) $(SANDBOX_SET) > $(STATIC)/platform-base.yaml
	$(HELM) template mock-services dev/sandbox/workloads/mock-services --namespace apps --set domain=$(SANDBOX_DOMAIN) $(SANDBOX_SET) \
		--set image.repository=$(MOCK_SERVICES_IMAGE) > $(STATIC)/workloads-mock-services.yaml

# The Kubernetes schemas are those of the kind node image's version. The web-app render is not schema-checked: the chart
# emits the annotation konghq.com/plugins twice on one route (its own and the extraAnnotations of values-web.yaml), which
# Helm accepts (the last one wins) and kubeconform's strict YAML parser rejects.
static/kubeconform: static/render ## Schema check of the rendered and plain manifests
	$(TOOLS_RUN) kubeconform -strict -summary -kubernetes-version $(patsubst v%,%,$(word 2,$(subst :, ,$(word 1,$(subst @, ,$(KIND_NODE_IMAGE)))))) \
		-schema-location default -schema-location 'https://raw.githubusercontent.com/datreeio/CRDs-catalog/$(CRDS_CATALOG_REF)/{{.Group}}/{{.ResourceKind}}_{{.ResourceAPIVersion}}.json' \
		-skip $(KUBECONFORM_SKIP) $(abspath $(filter-out $(STATIC)/upstream-sandbox-web.yaml,$(wildcard $(STATIC)/*.yaml)) $(MANIFESTS))

# The sandbox's own manifests; the upstream charts (upstream-*.yaml) are schema-checked by kubeconform only.
static/kube-linter: static/render ## kube-linter of the sandbox's own manifests
	$(TOOLS_RUN) kube-linter lint --config $(CURDIR)/.kube-linter.yaml $(abspath $(wildcard $(STATIC)/module-*.yaml) $(STATIC)/platform-base.yaml $(STATIC)/workloads-mock-services.yaml $(MANIFESTS))

$(PY_TOOLS):
	python3 -m venv $(PY) && $(PY)/bin/pip install --quiet --disable-pip-version-check yamllint==$(YAMLLINT_VERSION) && touch $@

static/yaml: $(PY_TOOLS) ## yamllint of every YAML file
	$(PY)/bin/yamllint --strict -c .yamllint.yaml .

static/workflows: ## actionlint of the workflows
	docker run --rm -v $(CURDIR):/repo:ro -w /repo $(ACTIONLINT_IMAGE) -color
