# Files written from the declarations of the service's configuration and from the charts' values, so the service, its
# chart and the documentation cannot drift apart.
.PHONY: generate/config generate/config-check generate/chart-values generate/chart-values-check

GENERATE_CONFIG := cd services/envoy-gateway-ext-authz && CGO_ENABLED=0 GOWORK=off go run ./cmd/config-schema -root $(CURDIR)
GENERATE_CHART_VALUES := cd dev/tools && CGO_ENABLED=0 GOWORK=off go run ./chart-values -root $(CURDIR)

generate/config: ## Write the service chart's values schema and the configuration reference's key tables from the configuration's declarations
	$(GENERATE_CONFIG)

generate/config-check: ## Fail when the service chart's values schema or the configuration reference's key tables are out of date
	$(GENERATE_CONFIG) -check

# The service chart's page reads its generated schema, so that is written first.
generate/chart-values: generate/config ## Write the values reference page of each chart from its values.yaml and values.schema.json
	$(GENERATE_CHART_VALUES)

generate/chart-values-check: ## Fail when the values reference page of a chart is out of date
	$(GENERATE_CHART_VALUES) -check
