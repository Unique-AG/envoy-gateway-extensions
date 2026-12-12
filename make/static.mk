# Static checks of the charts, manifests, YAML and workflows (static/*) and the module images (image/*). Linters
# without a Go module run from images pinned by digest or from a Python venv in .tools/py-*, so the workflows and a
# developer run the same versions (Renovate updates the annotated lines).
.PHONY: static static/helm static/render static/kubeconform static/kube-linter static/yaml static/workflows
.PHONY: image/build image/lint image/scan image/scan-platforms image/multiarch image/meta image/tag-app-version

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
# Every Go module with a Dockerfile builds an image; IMAGE_MODULE picks the one image/build, image/scan-platforms and
# image/meta work on. Its name is the module's last path segment unless a setting names it.
IMAGE_MODULES := $(sort $(patsubst %/Dockerfile,%,$(wildcard */*/Dockerfile)))
IMAGE_MODULE ?= test/mock-services
IMAGE_NAME_test/mock-services = $(MOCK_SERVICES_IMAGE)
IMAGE_NAME = $(or $(IMAGE_NAME_$(IMAGE_MODULE)),$(notdir $(IMAGE_MODULE)))
IMAGE ?= $(IMAGE_NAME):local
# Platforms of the published images; every image pinned by digest must provide them too.
IMAGE_PLATFORMS := linux/amd64 linux/arm64
empty :=
space := $(empty) $(empty)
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
# The sandbox object, as Tilt passes it to every local chart; derived once per run (static/helm lints with it).
SANDBOX_JSON = $(or $(_sandbox_json),$(eval _sandbox_json := $(shell $(MAKE) --no-print-directory -s sandbox/values))$(or $(_sandbox_json),$(error make sandbox/values printed nothing)))
SANDBOX_SET = --set-json 'sandbox=$(SANDBOX_JSON)'
# What static/render evaluates the Tiltfile for: every module folder.
RENDER_CNIS := $(subst $(space),$(comma),$(notdir $(patsubst %/,%,$(dir $(wildcard dev/sandbox/cni/*/Tiltfile)))))
RENDER_GATEWAYS := $(subst $(space),$(comma),$(notdir $(patsubst %/,%,$(dir $(wildcard dev/sandbox/gateways/*/Tiltfile)))))
RENDER_IDPS := $(subst $(space),$(comma),$(notdir $(patsubst %/,%,$(dir $(wildcard dev/sandbox/idps/*/Tiltfile)))))
# The application charts render routes and Cilium network policies only when the cluster serves those APIs, which the
# sandbox installs before them (the Gateway API CRDs, Cilium).
APP_API_VERSIONS := gateway.networking.k8s.io/v1,gateway.networking.k8s.io/v1/HTTPRoute,cilium.io/v2,cilium.io/v2/CiliumNetworkPolicy
# Plain manifests applied by the Tiltfiles: the YAML of the modules and the platform without Helm templates, values
# files, charts, the kind networking files and the forwarder (the values files and the Envoy config are not Kubernetes
# objects).
MANIFESTS := $(shell find dev/sandbox/cni dev/sandbox/idps dev/sandbox/gateways dev/sandbox/platform -name '*.yaml' -not -name 'values*.yaml' \
	-not -name Chart.yaml -not -name kind-networking.yaml -not -path '*/templates/*' -not -path '*/forwarder/*' | sort)
# Skipped by group, version and kind: the kind config is read by kind, not the API server, and the Kubernetes
# schema catalog publishes no CustomResourceDefinition schema for 1.37 (the cert-manager chart ships its CRDs).
KUBECONFORM_SKIP := kind.x-k8s.io/v1alpha4/Cluster,apiextensions.k8s.io/v1/CustomResourceDefinition

static: image/multiarch static/helm static/kubeconform static/kube-linter static/yaml static/workflows ## Every static check and the image pin check

# What the image workflow needs, as key=value lines for $GITHUB_OUTPUT: the published name, the platforms (comma
# separated, as build-push-action takes them) and the registry to log in to.
image/meta: ## Print the published image name, platforms and registry as key=value lines
	@echo image=$(IMAGE_REGISTRY)/$(IMAGE_NAME)
	@echo platforms=$(subst $(space),$(comma),$(strip $(IMAGE_PLATFORMS)))
	@echo registry=$(firstword $(subst /, ,$(IMAGE_REGISTRY)))

# Outward-facing: the chart of an image deploys the tag of its appVersion by default, so the publishing job adds that tag
# to the image it pushed for IMAGE_COMMIT. The tag is added once and never moved; a new appVersion releases a new image.
IMAGE_CHART = charts/$(IMAGE_NAME)
IMAGE_COMMIT ?= $(GITHUB_SHA)
image/tag-app-version: ## Tag the pushed image of IMAGE_COMMIT with its chart's appVersion, unless that tag exists (needs a registry login)
	$(if $(IMAGE_COMMIT),,$(error IMAGE_COMMIT is empty: name the commit whose pushed image gets the tag))
	@ref=$(IMAGE_REGISTRY)/$(IMAGE_NAME):$$(sed -n 's/^appVersion: *//p' $(IMAGE_CHART)/Chart.yaml); \
	if docker buildx imagetools inspect "$$ref" > /dev/null 2>&1; then echo "$$ref exists and stays as it is"; \
	else docker buildx imagetools create --tag "$$ref" $(IMAGE_REGISTRY)/$(IMAGE_NAME):sha-$(IMAGE_COMMIT); fi

image/build: ## Build the image of IMAGE_MODULE as IMAGE
	docker build -t $(IMAGE) $(IMAGE_MODULE)

image/lint: ## hadolint the Dockerfile of every module with an image
	$(foreach m,$(IMAGE_MODULES),docker run --rm -i -v $(CURDIR)/.hadolint.yaml:/hadolint.yaml:ro $(HADOLINT_IMAGE) hadolint --config /hadolint.yaml - < $(m)/Dockerfile &&) true

# HIGH and CRITICAL findings with a fix available fail; the Trivy database is cached in .tools/trivy.
image/scan: ## Trivy scan of the built image IMAGE
	docker run --rm -v /var/run/docker.sock:/var/run/docker.sock -v $(CURDIR)/.tools/trivy:/root/.cache/trivy $(TRIVY_IMAGE) image --exit-code 1 --severity HIGH,CRITICAL --ignore-unfixed --no-progress $(IMAGE)

# The classic Docker image store (as on the runners) holds one platform per tag: each platform is built (cross-compiled,
# from the build cache when present), loaded as $(IMAGE)-<arch> and scanned on its own.
image/scan-platforms: ## Build and scan the image of IMAGE_MODULE for every platform of IMAGE_PLATFORMS
	$(foreach p,$(IMAGE_PLATFORMS),docker buildx build --platform $(p) --load -t $(IMAGE)-$(notdir $(p)) $(IMAGE_MODULE) && \
		$(MAKE) --no-print-directory image/scan IMAGE=$(IMAGE)-$(notdir $(p)) &&) true

# Fails when an image pinned by digest in a tracked file is not a multi-platform index with every IMAGE_PLATFORMS entry,
# so everything runs natively on Intel and Apple silicon; asks the registries through docker buildx imagetools.
image/multiarch: ## Check that every image pinned by digest is a multi-platform index
	cd dev/tools && CGO_ENABLED=0 GOWORK=off go run ./images-multiarch -platforms '$(IMAGE_PLATFORMS)' $(CURDIR)

# The kind config chart is linted without --strict, once per CNI networking file: the kind config is not a Kubernetes
# object and has no metadata.name. The forwarder chart is linted the same way. Every other chart gets the sandbox values
# it needs (lbIP, domain); the chart of an identity provider module also its module's values.yaml, which its releases pass.
static/helm: tools/install ## helm lint of the local charts
	$(foreach f,$(KIND_NETWORKING_FILES),$(HELM) lint $(KIND_CHART) $(KIND_VALUES) -f $(f) &&) true
	$(HELM) lint $(FORWARDER_CHART) $(FWD_VALUES)
	$(foreach c,$(filter-out $(KIND_CHART) $(FORWARDER_CHART),$(HELM_CHARTS)),$(HELM) lint --strict $(c) --set lbIP=$(LB_IP) --set domain=$(SANDBOX_DOMAIN) --set kongRelease=lint $(SANDBOX_SET) $(addprefix -f ,$(filter dev/sandbox/idps/%,$(wildcard $(c)/../values.yaml))) &&) true

# Renders what the sandbox installs: the kind config here, every Helm release of the Tiltfile through dev/tools/render-plan,
# which has Tilt write the releases with the values it passes (and fails when Tilt installs a release the plan lacks).
# helm template fetches the remote charts but needs no cluster. Left out is what Tilt computes while it runs: the image
# tag and the pod-template checksums of the Tilt-built images.
static/render: tools/install ## Render the charts and manifests the Tiltfiles apply into .tools/static
	@rm -rf $(STATIC) && mkdir -p $(STATIC)
	$(foreach f,$(KIND_NETWORKING_FILES),$(HELM) template sandbox-kind $(KIND_CHART) $(KIND_VALUES) --set cni=$(notdir $(patsubst %/,%,$(dir $(f)))) -f $(f) > $(STATIC)/kind-config-$(notdir $(patsubst %/,%,$(dir $(f)))).yaml &&) true
	cd dev/tools && CGO_ENABLED=0 GOWORK=off go run ./render-plan -tilt $(TILT) -helm $(HELM) -tiltfile $(CURDIR)/$(TILTFILE) \
		-out $(CURDIR)/$(STATIC) -cni '$(RENDER_CNIS)' -gateway '$(RENDER_GATEWAYS)' -idp '$(RENDER_IDPS)' -api-versions '$(APP_API_VERSIONS)'

# The Kubernetes schemas are those of the kind node image's version. The web-app render for Kong is not schema-checked: the chart
# emits the annotation konghq.com/plugins twice on one route (its own and the extraAnnotations of values-web.yaml), which
# Helm accepts (the last one wins) and kubeconform's strict YAML parser rejects.
static/kubeconform: static/render ## Schema check of the rendered and plain manifests
	$(TOOLS_RUN) kubeconform -strict -summary -kubernetes-version $(patsubst v%,%,$(word 2,$(subst :, ,$(word 1,$(subst @, ,$(KIND_NODE_IMAGE)))))) \
		-schema-location default -schema-location 'https://raw.githubusercontent.com/datreeio/CRDs-catalog/$(CRDS_CATALOG_REF)/{{.Group}}/{{.ResourceKind}}_{{.ResourceAPIVersion}}.json' \
		-skip $(KUBECONFORM_SKIP) $(abspath $(filter-out $(STATIC)/upstream-sandbox-web-kong.yaml,$(wildcard $(STATIC)/*.yaml)) $(MANIFESTS))

# The sandbox's own manifests (local-*.yaml); the upstream charts (upstream-*.yaml) are schema-checked by kubeconform only.
static/kube-linter: static/render ## kube-linter of the sandbox's own manifests
	$(TOOLS_RUN) kube-linter lint --config $(CURDIR)/.kube-linter.yaml $(abspath $(wildcard $(STATIC)/local-*.yaml) $(MANIFESTS))

$(PY_TOOLS):
	python3 -m venv $(PY) && $(PY)/bin/pip install --quiet --disable-pip-version-check yamllint==$(YAMLLINT_VERSION) && touch $@

static/yaml: $(PY_TOOLS) ## yamllint of every YAML file
	$(PY)/bin/yamllint --strict -c .yamllint.yaml .

static/workflows: ## actionlint of the workflows
	docker run --rm -v $(CURDIR):/repo:ro -w /repo $(ACTIONLINT_IMAGE) -color
