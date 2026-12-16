# Checks of the charts under charts/, with the pinned tools and schema catalog of the static checks.
.PHONY: charts/check charts/deps charts/lint charts/unittest charts/render
.PHONY: charts/kubeconform charts/kube-linter charts/alerts

CHARTS_DIR := charts
CHARTS_OUT := .tools/charts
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
# renovate: datasource=docker depName=prom/prometheus
PROMETHEUS_IMAGE := prom/prometheus:v3.17.0@sha256:a6f2ddb4d32d78318cb4b13444db5bc15121785be19b74599ae1067a9a20761c
ALERTS_CHART := $(CHARTS_DIR)/envoy-gateway-ext-authz
ALERTS_OUT := .tools/alerts

charts/check: generate/config-check generate/chart-values-check charts/lint charts/unittest charts/kubeconform charts/kube-linter charts/alerts ## Lint, unit-test, render, schema-check and kube-linter the charts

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

# promtool reads the test cases next to the rule file they name, so both go into one folder.
charts/alerts: tools/install ## promtool tests of the alert rules the service chart renders with its lint values
	@rm -rf $(ALERTS_OUT) && mkdir -p $(ALERTS_OUT)
	$(HELM) template $(notdir $(ALERTS_CHART)) $(ALERTS_CHART) --namespace $(CHARTS_NAMESPACE) -f $(call CHARTS_LINT_VALUES,$(ALERTS_CHART)) \
		| (cd dev/tools && CGO_ENABLED=0 GOWORK=off go run ./rule-groups) > $(ALERTS_OUT)/rules.yaml
	cp $(ALERTS_CHART)/tests/promtool/*.yaml $(ALERTS_OUT)/
	docker run --rm -v $(CURDIR)/$(ALERTS_OUT):/work:ro -w /work --entrypoint promtool $(PROMETHEUS_IMAGE) \
		test rules $(filter-out rules.yaml,$(notdir $(wildcard $(ALERTS_CHART)/tests/promtool/*.yaml)))
