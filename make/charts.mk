# Checks of the charts under charts/: strict lint, render, schema check against the Kubernetes and Envoy Gateway
# schemas, and kube-linter. The tools are those of static.mk (the pinned CLIs and the schema catalog).
.PHONY: charts/check charts/deps charts/lint charts/render charts/kubeconform charts/kube-linter charts/publish

CHARTS_DIR := charts
CHARTS_OUT := .tools/charts
CHARTS_PACKAGES := .tools/chart-packages
# A chart is a folder with a Chart.yaml; a new chart is picked up without an edit.
CHARTS := $(patsubst %/Chart.yaml,%,$(sort $(wildcard $(CHARTS_DIR)/*/Chart.yaml)))
# The chart that carries the dependency on the others, and the values files of its lint and render runs: the defaults
# alone, the lint values, and the lint values with the switches they leave at their defaults.
UMBRELLA_CHART := $(CHARTS_DIR)/envoy-gateway-extensions
UMBRELLA_VALUES := $(UMBRELLA_CHART)/ci/values-lint.yaml
UMBRELLA_ALTERNATIVES := $(UMBRELLA_CHART)/ci/values-alternatives.yaml
CHARTS_NAMESPACE := gateway-system
# Render cases of the check that extAuth.timeout exceeds the service's dependency timeout, in each unit the service reads.
CHARTS_DEPENDENCY := ext-authz.config.timeouts.dependency
CHARTS_TIMEOUTS_RENDER := extAuth.timeout=3s $(CHARTS_DEPENDENCY)=1500000us,extAuth.timeout=2s \
	$(CHARTS_DEPENDENCY)=1500000µs,extAuth.timeout=1501ms $(CHARTS_DEPENDENCY)=1m30s,extAuth.timeout=91s
CHARTS_TIMEOUTS_REFUSE := extAuth.timeout=2s $(CHARTS_DEPENDENCY)=2000000000ns,extAuth.timeout=1s \
	$(CHARTS_DEPENDENCY)=1m30s,extAuth.timeout=1m ext-authz.config.api-key.timeout=500000000ns,extAuth.timeout=500ms \
	$(CHARTS_DEPENDENCY)=0s,extAuth.timeout=1s $(CHARTS_DEPENDENCY)=,ext-authz.config.api-key.timeout=0s,extAuth.timeout=2s
CHARTS_TIMEOUTS_INVALID := $(CHARTS_DEPENDENCY)=2d $(CHARTS_DEPENDENCY)=-1s ext-authz.config.api-key.timeout=2sec
# The Kubernetes version of the schemas is that of the kind node image.
CHARTS_KUBE_VERSION := $(patsubst v%,%,$(word 2,$(subst :, ,$(word 1,$(subst @, ,$(KIND_NODE_IMAGE))))))

charts/check: charts/lint charts/kubeconform charts/kube-linter ## Lint, render, schema-check and kube-linter the charts

# The file dependency is packed into the umbrella chart's charts/ folder (not committed); Chart.lock stays committed.
charts/deps: tools/install ## Pack the local chart dependencies of the umbrella chart
	$(HELM) dependency build --skip-refresh $(UMBRELLA_CHART)

charts/lint: tools/install charts/deps ## Strict helm lint of every chart, the umbrella chart with each values file
	$(foreach c,$(CHARTS),$(HELM) lint --strict $(c) &&) true
	$(HELM) lint --strict $(UMBRELLA_CHART) -f $(UMBRELLA_VALUES)
	$(HELM) lint --strict $(UMBRELLA_CHART) -f $(UMBRELLA_VALUES) -f $(UMBRELLA_ALTERNATIVES)
	$(foreach s,$(CHARTS_TIMEOUTS_RENDER),$(HELM) template egx $(UMBRELLA_CHART) --set $(s) > /dev/null &&) true
	@$(foreach s,$(CHARTS_TIMEOUTS_REFUSE),$(HELM) template egx $(UMBRELLA_CHART) --set $(s) 2>&1 | grep -q 'must be above' || \
		{ echo "$(s) was not refused as a timeout below the service's" >&2; exit 1; };) true
	@$(foreach s,$(CHARTS_TIMEOUTS_INVALID),$(HELM) template egx $(UMBRELLA_CHART) --set $(s) 2>&1 | grep -q 'is not a duration' || \
		{ echo "$(s) was not refused as a duration the service cannot read" >&2; exit 1; };) true

# One file per chart and values file in .tools/charts; the summary counts the objects of each.
charts/render: tools/install charts/deps ## Render every chart with each values file into .tools/charts
	@rm -rf $(CHARTS_OUT) && mkdir -p $(CHARTS_OUT)
	$(foreach c,$(CHARTS),$(HELM) template $(notdir $(c)) $(c) --namespace $(CHARTS_NAMESPACE) > $(CHARTS_OUT)/$(notdir $(c))-defaults.yaml &&) true
	$(HELM) template egx $(UMBRELLA_CHART) --namespace $(CHARTS_NAMESPACE) -f $(UMBRELLA_VALUES) > $(CHARTS_OUT)/$(notdir $(UMBRELLA_CHART))-lint.yaml
	$(HELM) template egx $(UMBRELLA_CHART) --namespace $(CHARTS_NAMESPACE) -f $(UMBRELLA_VALUES) -f $(UMBRELLA_ALTERNATIVES) > $(CHARTS_OUT)/$(notdir $(UMBRELLA_CHART))-alternatives.yaml
	@for f in $(CHARTS_OUT)/*.yaml; do echo "$$f: $$(grep -c '^kind:' $$f) objects"; done

charts/kubeconform: charts/render ## Schema check of the rendered charts (Kubernetes and Envoy Gateway CRDs)
	$(TOOLS_RUN) kubeconform -strict -summary -kubernetes-version $(CHARTS_KUBE_VERSION) \
		-schema-location default -schema-location 'https://raw.githubusercontent.com/datreeio/CRDs-catalog/$(CRDS_CATALOG_REF)/{{.Group}}/{{.ResourceKind}}_{{.ResourceAPIVersion}}.json' \
		$(abspath $(wildcard $(CHARTS_OUT)/*.yaml))

charts/kube-linter: charts/render ## kube-linter of the rendered charts
	$(TOOLS_RUN) kube-linter lint --config $(CURDIR)/.kube-linter.yaml $(abspath $(wildcard $(CHARTS_OUT)/*.yaml))

# Outward-facing: the publishing job of the service workflow runs it, after it logged in to the registry. A version is
# published once, so release by raising `version` in Chart.yaml: a version the registry has is skipped, and a lookup that
# fails for another reason than a missing version stops the run rather than overwrite what consumers pinned.
chart_field = $(shell sed -n 's/^$(2): *//p' $(1)/Chart.yaml)
define publish_chart
	@ref=$(CHART_REGISTRY)/$(call chart_field,$(1),name); version=$(call chart_field,$(1),version); \
	if out=$$($(HELM) show chart "$$ref" --version "$$version" 2>&1); then echo "$$ref $$version is published, skipped"; \
	elif echo "$$out" | grep -q 'not found'; then $(HELM) package $(1) --destination $(CHARTS_PACKAGES) && \
		$(HELM) push $(CHARTS_PACKAGES)/$(call chart_field,$(1),name)-$$version.tgz $(CHART_REGISTRY); \
	else echo "$$out"; exit 1; fi

endef
charts/publish: tools/install charts/deps ## Package and push every chart version CHART_REGISTRY lacks (needs a registry login)
	@rm -rf $(CHARTS_PACKAGES) && mkdir -p $(CHARTS_PACKAGES)
	$(foreach c,$(CHARTS),$(call publish_chart,$(c)))
