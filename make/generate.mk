# Files written from the declarations of the service's configuration, so the service, its chart and its README cannot
# drift apart.
.PHONY: generate/config generate/config-check

GENERATE_CONFIG := cd services/envoy-gateway-ext-authz && CGO_ENABLED=0 GOWORK=off go run ./cmd/config-schema -root $(CURDIR)

generate/config: ## Write the service chart's values schema and the service README's key tables from the configuration's declarations
	$(GENERATE_CONFIG)

generate/config-check: ## Fail when the service chart's values schema or the service README's key tables are out of date
	$(GENERATE_CONFIG) -check
