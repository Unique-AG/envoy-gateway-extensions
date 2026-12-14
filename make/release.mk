# Publication of the service's image and the charts: check that the merge queue tested the commit, stamp the charts
# with the version and the image digest, push them to the staging path, promote what passed the end-to-end gate by
# digest, and delete staging and old snapshot versions. The steps beyond a make line are in dev/tools/release. The registry login is that of the docker
# CLI; a local registry without TLS needs REGISTRY_PLAIN_HTTP=true.
.PHONY: release/verify-tested release/plan release/gate-env release/stamp release/stage-charts release/promote release/prune-staging release/prune-snapshots

# An absolute path, so a chain of calls in one recipe line works.
RELEASE_TOOL = cd $(CURDIR)/dev/tools && CGO_ENABLED=0 GOWORK=off go run ./release
RELEASE_DIR := .tools/release
RELEASE_CHARTS := $(RELEASE_DIR)/charts
RELEASE_PACKAGES := $(RELEASE_DIR)/packages
# The released image; the chart of the same name carries its digest.
RELEASE_IMAGE := $(ENVOY_GATEWAY_EXT_AUTHZ_IMAGE)
# The version of the publication, the digest of the image index it pushed and, after release/stage-charts, the staged
# charts as <chart>@<digest>; the workflow hands them from job to job.
VERSION ?=
IMAGE_DIGEST ?=
CHART_DIGESTS ?=
# true: promotion and pruning only report what they would do.
DRY_RUN ?= false
# The docker CLI's login file, which helm reads too; the release tool finds it on its own.
REGISTRY_AUTH ?= $(or $(DOCKER_CONFIG),$(HOME)/.docker)/config.json
HELM_REGISTRY_FLAGS = --registry-config $(REGISTRY_AUTH) $(if $(filter true,$(REGISTRY_PLAIN_HTTP)),--plain-http)
RELEASE_DRY_RUN = $(if $(filter true,$(DRY_RUN)),-dry-run)
# Retention: staging versions older than STAGING_MAX_AGE go on every pruning run (a run that died before its own
# cleanup); a snapshot goes once it is older than SNAPSHOT_MAX_AGE and not among the newest SNAPSHOT_KEEP.
STAGING_MAX_AGE ?= 72h
SNAPSHOT_MAX_AGE ?= 720h
SNAPSHOT_KEEP ?= 10
STAGING_REPOSITORIES = $(STAGING_IMAGE_REGISTRY)/$(RELEASE_IMAGE) $(addprefix $(STAGING_CHART_REGISTRY)/,$(notdir $(CHARTS)))
PUBLIC_REPOSITORIES = $(IMAGE_REGISTRY)/$(RELEASE_IMAGE) $(addprefix $(CHART_REGISTRY)/,$(notdir $(CHARTS)))
oci_ref = $(patsubst oci://%,%,$(1))
require_var = $(if $($(1)),,$(error $(1) is empty: $(2)))

# The commit to publish, which must be checked out, and its repository; a workflow run sets both.
RELEASE_SHA ?= $(GITHUB_SHA)
RELEASE_REPOSITORY ?= $(GITHUB_REPOSITORY)
# Every workflow with a merge_group trigger must have passed; these must also be among them, so dropping their trigger
# fails the check instead of narrowing it.
QUEUE_REQUIRED_WORKFLOWS ?= sandbox-e2e.yaml gatekeeper.yaml
# The queue's end-to-end run is no required check, so it can still be going when the commit lands.
QUEUE_WAIT ?= 60m

# The last part of a snapshot version; a local run without a workflow run number gets 0.
RELEASE_RUN ?= $(or $(GITHUB_RUN_NUMBER),0)

# The workflows are read from the checkout, so the set is the one the queue ran on this commit.
release/verify-tested: ## Fail unless every merge queue workflow passed on RELEASE_SHA, the checked-out commit
	$(call require_var,RELEASE_SHA,the commit to publish)
	$(call require_var,RELEASE_REPOSITORY,the repository as owner/name)
	$(RELEASE_TOOL) verify-tested -repository $(RELEASE_REPOSITORY) -sha $(RELEASE_SHA) \
		-workflows $(CURDIR)/.github/workflows $(addprefix -require ,$(QUEUE_REQUIRED_WORKFLOWS)) -timeout $(QUEUE_WAIT) \
		$(if $(GITHUB_STEP_SUMMARY),-summary $(GITHUB_STEP_SUMMARY))

# A release when this commit changed the release-please manifest and its tag does not exist yet, a snapshot otherwise;
# a dry run always plans a snapshot. The image names follow for the jobs that push and attest it.
release/plan: ## Print kind, version, tag and the staging and public image names of this commit's publication as key=value lines
	@$(RELEASE_TOOL) plan -manifest $(CURDIR)/.release-please-manifest.json -config $(CURDIR)/release-please-config.json \
		-run $(RELEASE_RUN) $(if $(filter true,$(DRY_RUN)),-snapshot)
	@echo staging-image=$(STAGING_IMAGE_REGISTRY)/$(RELEASE_IMAGE)
	@echo image=$(IMAGE_REGISTRY)/$(RELEASE_IMAGE)

# The settings that make the sandbox's Envoy Gateway module install the staged umbrella chart of VERSION with the
# staged image, pulled with the docker CLI's logins, as KEY=value lines for $GITHUB_ENV.
release/gate-env: ## Print the sandbox settings of the end-to-end gate on the staged charts of VERSION
	$(call require_var,VERSION,the staged version to test)
	@echo EXTENSIONS_SOURCE=registry
	@echo EXTENSIONS_CHART_REGISTRY=$(STAGING_CHART_REGISTRY)
	@echo EXTENSIONS_CHART_VERSION=$(VERSION)
	@echo EXTENSIONS_IMAGE_REPOSITORY=$(STAGING_IMAGE_REGISTRY)/$(RELEASE_IMAGE)
	@echo SANDBOX_REGISTRY_AUTH=$(REGISTRY_AUTH)

# The stamped copies resolve their dependency on the stamped sibling anew (helm dependency update), so the packaged
# umbrella chart holds the service chart of the same version.
release/stamp: tools/install ## Stamp VERSION and IMAGE_DIGEST into copies of the charts and package them into .tools/release/packages
	$(call require_var,VERSION,the version to stamp)
	$(call require_var,IMAGE_DIGEST,the digest of the pushed image index)
	@rm -rf $(RELEASE_PACKAGES) && mkdir -p $(RELEASE_PACKAGES)
	$(RELEASE_TOOL) stamp -charts $(CURDIR)/$(CHARTS_DIR) -out $(CURDIR)/$(RELEASE_CHARTS) -version $(VERSION) \
		-image-chart $(RELEASE_IMAGE) -image-repository $(IMAGE_REGISTRY)/$(RELEASE_IMAGE) -image-digest $(IMAGE_DIGEST)
	$(foreach c,$(notdir $(CHARTS)),$(HELM) dependency update --skip-refresh $(RELEASE_CHARTS)/$(c) && \
		$(HELM) package $(RELEASE_CHARTS)/$(c) --destination $(RELEASE_PACKAGES) &&) true

# stdout is one line for $GITHUB_OUTPUT, charts=<chart>@<digest> ...; helm's own output goes to stderr.
release/stage-charts: ## Push the packaged charts to STAGING_CHART_REGISTRY and print their digests
	$(call require_var,VERSION,the version release/stamp packaged)
	@$(MAKE) --no-print-directory -s tools/install >&2
	@line=charts=; for c in $(notdir $(CHARTS)); do \
		$(HELM) push $(RELEASE_PACKAGES)/$$c-$(VERSION).tgz $(STAGING_CHART_REGISTRY) $(HELM_REGISTRY_FLAGS) >&2 || exit 1; \
		d=$$($(RELEASE_TOOL) digest -ref $(call oci_ref,$(STAGING_CHART_REGISTRY))/$$c:$(VERSION)) || exit 1; \
		line="$$line$$c@$$d "; done; echo "$$line"

# A version is published once: an existing public tag on the same digest is skipped, on another digest the run fails.
release/promote: ## Copy the staged image and charts of VERSION by digest to IMAGE_REGISTRY and CHART_REGISTRY
	$(call require_var,VERSION,the version to publish)
	$(call require_var,IMAGE_DIGEST,the digest the gate tested)
	$(call require_var,CHART_DIGESTS,the staged charts as <chart>@<digest>)
	$(RELEASE_TOOL) promote $(RELEASE_DRY_RUN) -from $(STAGING_IMAGE_REGISTRY)/$(RELEASE_IMAGE)@$(IMAGE_DIGEST) \
		-to $(IMAGE_REGISTRY)/$(RELEASE_IMAGE):$(VERSION)
	$(foreach c,$(CHART_DIGESTS),$(RELEASE_TOOL) promote $(RELEASE_DRY_RUN) -from $(call oci_ref,$(STAGING_CHART_REGISTRY))/$(c) \
		-to $(call oci_ref,$(CHART_REGISTRY))/$(firstword $(subst @, ,$(c))):$(VERSION) &&) true

# Through the GitHub Packages API with GITHUB_TOKEN, and the registry login to read which platform manifests an index
# references: an untagged version goes only once no remaining version references it, so publications may overlap.
release/prune-staging: ## Delete the staging version of VERSION, every staging version older than STAGING_MAX_AGE and their platform manifests
	$(RELEASE_TOOL) prune-staging $(RELEASE_DRY_RUN) $(addprefix -repository ,$(STAGING_REPOSITORIES)) \
		$(if $(VERSION),-tag $(VERSION)) -older-than $(STAGING_MAX_AGE)

release/prune-snapshots: ## Delete snapshot versions older than SNAPSHOT_MAX_AGE beyond the newest SNAPSHOT_KEEP, and their platform manifests
	$(RELEASE_TOOL) prune-snapshots $(RELEASE_DRY_RUN) $(addprefix -repository ,$(PUBLIC_REPOSITORIES)) \
		-keep $(SNAPSHOT_KEEP) -max-age $(SNAPSHOT_MAX_AGE)
