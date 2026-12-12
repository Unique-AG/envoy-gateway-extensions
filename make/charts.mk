# Checks of the charts under charts/: strict lint, helm-unittest suites, render, schema check against the Kubernetes and
# Envoy Gateway schemas, and kube-linter. The tools are those of static.mk (the pinned CLIs and the schema catalog).
.PHONY: charts/check charts/deps charts/schema charts/schema-check charts/lint charts/unittest charts/render
.PHONY: charts/kubeconform charts/kube-linter
.PHONY: charts/publish

CHARTS_DIR := charts
CHARTS_OUT := .tools/charts
CHARTS_PACKAGES := .tools/chart-packages
# A chart is a folder with a Chart.yaml; a new chart is picked up without an edit.
CHARTS := $(patsubst %/Chart.yaml,%,$(sort $(wildcard $(CHARTS_DIR)/*/Chart.yaml)))
# Every chart lints and renders with its ci/values-lint.yaml, the values it cannot render without; the chart that carries
# the dependency on the others also with the switches its lint values leave at their defaults.
CHARTS_LINT_VALUES = $(1)/ci/values-lint.yaml
UMBRELLA_CHART := $(CHARTS_DIR)/envoy-gateway-extensions
UMBRELLA_VALUES := $(call CHARTS_LINT_VALUES,$(UMBRELLA_CHART))
UMBRELLA_ALTERNATIVES := $(UMBRELLA_CHART)/ci/values-alternatives.yaml
CHARTS_NAMESPACE := gateway-system
# The Kubernetes version of the schemas is that of the kind node image.
CHARTS_KUBE_VERSION := $(patsubst v%,%,$(word 2,$(subst :, ,$(word 1,$(subst @, ,$(KIND_NODE_IMAGE))))))

charts/check: charts/schema-check charts/lint charts/unittest charts/kubeconform charts/kube-linter ## Lint, unit-test, render, schema-check and kube-linter the charts

# The service chart's values schema takes its config from the declarations of the service's configuration, which also
# write the key tables of the service README.
CHARTS_SCHEMA_GEN := cd services/envoy-gateway-ext-authz && CGO_ENABLED=0 GOWORK=off go run ./cmd/config-schema -root $(CURDIR)
charts/schema: ## Write the files generated from the service's configuration declarations
	$(CHARTS_SCHEMA_GEN)

charts/schema-check: ## Fail when a file generated from the service's configuration declarations is out of date
	$(CHARTS_SCHEMA_GEN) -check

# The file dependency is packed into the umbrella chart's charts/ folder; neither it nor Chart.lock is committed, because
# a release raises the dependency's version and a committed lock would then no longer match.
charts/deps: tools/install ## Pack the local chart dependencies of the umbrella chart
	$(HELM) dependency update --skip-refresh $(UMBRELLA_CHART)

charts/lint: tools/install charts/deps ## Strict helm lint of every chart with its lint values, the umbrella chart also with the alternatives
	$(foreach c,$(CHARTS),$(HELM) lint --strict $(c) -f $(call CHARTS_LINT_VALUES,$(c)) &&) true
	$(HELM) lint --strict $(UMBRELLA_CHART) -f $(UMBRELLA_VALUES) -f $(UMBRELLA_ALTERNATIVES)

# The suites of every chart (tests/*_test.yaml); a chart's tests/schema-skipped suites run without the values schemas,
# for the template checks the schemas would otherwise answer first.
charts/unittest: tools/install charts/deps ## helm-unittest suites of every chart
	$(foreach c,$(CHARTS),$(HELM_UNITTEST) --strict --with-subchart=false $(c) &&) true
	$(foreach c,$(CHARTS),$(if $(wildcard $(c)/tests/schema-skipped/*_test.yaml),\
		$(HELM_UNITTEST) --strict --with-subchart=false --skip-schema-validation -f 'tests/schema-skipped/*_test.yaml' $(c) &&)) true

# One file per chart and values file in .tools/charts; the summary counts the objects of each.
charts/render: tools/install charts/deps ## Render every chart with its lint values, the umbrella chart also with the alternatives, into .tools/charts
	@rm -rf $(CHARTS_OUT) && mkdir -p $(CHARTS_OUT)
	$(foreach c,$(CHARTS),$(HELM) template $(notdir $(c)) $(c) --namespace $(CHARTS_NAMESPACE) -f $(call CHARTS_LINT_VALUES,$(c)) > $(CHARTS_OUT)/$(notdir $(c))-lint.yaml &&) true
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
