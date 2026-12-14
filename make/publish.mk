# Publication of the service's image and the charts: check that the merge queue tested the commit, stamp the charts
# with the version and the image digest, push them to the staging path, promote what passed the end-to-end gate by
# digest, and delete staging and old snapshot versions. The steps beyond a make line are in dev/tools/publish. The registry login is that of the docker
# CLI; a local registry without TLS needs REGISTRY_PLAIN_HTTP=true.
.PHONY: publish/verify-tested publish/plan publish/gate-env publish/stamp publish/stage publish/scan publish/promote
.PHONY: publish/prune-staging publish/prune-snapshots

# Where a publication pushes the image and the charts before the end-to-end gate; what passes is copied by digest to
# IMAGE_REGISTRY and CHART_REGISTRY. Publishing settings: the sandbox never reads them.
STAGING_IMAGE_REGISTRY ?= ghcr.io/unique-ag/envoy-gateway-extensions-staging
STAGING_CHART_REGISTRY ?= oci://ghcr.io/unique-ag/envoy-gateway-extensions-staging/charts
# An absolute path, so a chain of calls in one recipe line works.
PUBLISH_TOOL = cd $(CURDIR)/dev/tools && CGO_ENABLED=0 GOWORK=off go run ./publish
PUBLISH_DIR := .tools/publish
PUBLISH_CHARTS := $(PUBLISH_DIR)/charts
PUBLISH_PACKAGES := $(PUBLISH_DIR)/packages
# The released image; the chart of the same name carries its digest.
PUBLISH_IMAGE := $(ENVOY_GATEWAY_EXT_AUTHZ_IMAGE)
# The version of the publication, the digest of the image index it pushed and, after publish/stage, the staged
# charts as <chart>@<digest>; the workflow hands them from job to job.
VERSION ?=
IMAGE_DIGEST ?=
CHART_DIGESTS ?=
# true: promotion and pruning only report what they would do.
DRY_RUN ?= false
# The docker CLI's login file, which helm reads too; the release tool finds it on its own.
REGISTRY_AUTH ?= $(or $(DOCKER_CONFIG),$(HOME)/.docker)/config.json
# Host network, so a local registry on localhost is the same address inside the Trivy container.
TRIVY_REMOTE_FLAGS = --network host -v $(REGISTRY_AUTH):/root/.docker/config.json:ro -v $(CURDIR)/.tools/trivy:/root/.cache/trivy
HELM_REGISTRY_FLAGS = --registry-config $(REGISTRY_AUTH) $(if $(filter true,$(REGISTRY_PLAIN_HTTP)),--plain-http)
PUBLISH_DRY_RUN = $(if $(filter true,$(DRY_RUN)),-dry-run)
# Retention: staging versions older than STAGING_MAX_AGE go on every pruning run (a run that died before its own
# cleanup); a snapshot goes once it is older than SNAPSHOT_MAX_AGE and not among the newest SNAPSHOT_KEEP.
STAGING_MAX_AGE ?= 72h
SNAPSHOT_MAX_AGE ?= 720h
SNAPSHOT_KEEP ?= 10
STAGING_REPOSITORIES = $(STAGING_IMAGE_REGISTRY)/$(PUBLISH_IMAGE) $(addprefix $(STAGING_CHART_REGISTRY)/,$(notdir $(CHARTS)))
PUBLIC_REPOSITORIES = $(IMAGE_REGISTRY)/$(PUBLISH_IMAGE) $(addprefix $(CHART_REGISTRY)/,$(notdir $(CHARTS)))
oci_ref = $(patsubst oci://%,%,$(1))
require_var = $(if $($(1)),,$(error $(1) is empty: $(2)))

# The commit to publish, which must be checked out, and its repository; a workflow run sets both.
PUBLISH_SHA ?= $(GITHUB_SHA)
PUBLISH_REPOSITORY ?= $(GITHUB_REPOSITORY)
# Every workflow with a merge_group trigger must have passed; these must also be among them, so dropping their trigger
# fails the check instead of narrowing it.
QUEUE_REQUIRED_WORKFLOWS ?= sandbox-e2e.yaml gatekeeper.yaml
# The queue's end-to-end run is no required check, so it can still be going when the commit lands.
QUEUE_WAIT ?= 60m

# The run number in a snapshot version; a local run without a workflow run number gets 0.
PUBLISH_RUN ?= $(or $(GITHUB_RUN_NUMBER),0)
# release or snapshot: what the workflow publishes.
PUBLISH_KIND ?= snapshot

# The workflows are read from the checkout, so the set is the one the queue ran on this commit.
publish/verify-tested: ## Fail unless every merge queue workflow passed on PUBLISH_SHA, the checked-out commit
	$(call require_var,PUBLISH_SHA,the commit to publish)
	$(call require_var,PUBLISH_REPOSITORY,the repository as owner/name)
	$(PUBLISH_TOOL) verify-tested -repository $(PUBLISH_REPOSITORY) -sha $(PUBLISH_SHA) \
		-workflows $(CURDIR)/.github/workflows $(addprefix -require ,$(QUEUE_REQUIRED_WORKFLOWS)) -timeout $(QUEUE_WAIT) \
		$(if $(GITHUB_STEP_SUMMARY),-summary $(GITHUB_STEP_SUMMARY))

# A release fails unless this commit is the merge of the release pull request with an untagged version; a dry run
# always plans a snapshot. The image names follow for the jobs that push and attest it.
publish/plan: ## Print kind, version, tag and the staging and public image names of a PUBLISH_KIND publication of this commit as key=value lines
	@$(PUBLISH_TOOL) plan -manifest $(CURDIR)/.release-please-manifest.json -config $(CURDIR)/release-please-config.json \
		-run $(PUBLISH_RUN) -kind $(if $(filter true,$(DRY_RUN)),snapshot,$(PUBLISH_KIND))
	@echo staging-image=$(STAGING_IMAGE_REGISTRY)/$(PUBLISH_IMAGE)
	@echo image=$(IMAGE_REGISTRY)/$(PUBLISH_IMAGE)

# The settings that make the sandbox's Envoy Gateway module install the staged umbrella chart of VERSION with the
# staged image, pulled with the docker CLI's logins, as KEY=value lines for $GITHUB_ENV.
publish/gate-env: ## Print the sandbox settings of the end-to-end gate on the staged charts of VERSION
	$(call require_var,VERSION,the staged version to test)
	@echo EXTENSIONS_SOURCE=registry
	@echo EXTENSIONS_CHART_REGISTRY=$(STAGING_CHART_REGISTRY)
	@echo EXTENSIONS_CHART_VERSION=$(VERSION)
	@echo EXTENSIONS_IMAGE_REPOSITORY=$(STAGING_IMAGE_REGISTRY)/$(PUBLISH_IMAGE)
	@echo SANDBOX_REGISTRY_AUTH=$(REGISTRY_AUTH)

# The stamped copies resolve their dependency on the stamped sibling anew (helm dependency update), so the packaged
# umbrella chart holds the service chart of the same version.
publish/stamp: tools/install ## Stamp VERSION and IMAGE_DIGEST into copies of the charts and package them into .tools/publish/packages
	$(call require_var,VERSION,the version to stamp)
	$(call require_var,IMAGE_DIGEST,the digest of the pushed image index)
	@rm -rf $(PUBLISH_PACKAGES) && mkdir -p $(PUBLISH_PACKAGES)
	$(PUBLISH_TOOL) stamp -charts $(CURDIR)/$(CHARTS_DIR) -out $(CURDIR)/$(PUBLISH_CHARTS) -version $(VERSION) \
		-image-chart $(PUBLISH_IMAGE) -image-repository $(IMAGE_REGISTRY)/$(PUBLISH_IMAGE) -image-digest $(IMAGE_DIGEST)
	$(foreach c,$(notdir $(CHARTS)),$(HELM) dependency update --skip-refresh $(PUBLISH_CHARTS)/$(c) && \
		$(HELM) package $(PUBLISH_CHARTS)/$(c) --destination $(PUBLISH_PACKAGES) &&) true

# stdout is one line for $GITHUB_OUTPUT, charts=<chart>@<digest> ...; helm's own output goes to stderr.
publish/stage: ## Push the packaged charts to STAGING_CHART_REGISTRY and print their digests
	$(call require_var,VERSION,the version publish/stamp packaged)
	@$(MAKE) --no-print-directory -s tools/install >&2
	@line=charts=; for c in $(notdir $(CHARTS)); do \
		$(HELM) push $(PUBLISH_PACKAGES)/$$c-$(VERSION).tgz $(STAGING_CHART_REGISTRY) $(HELM_REGISTRY_FLAGS) >&2 || exit 1; \
		d=$$($(PUBLISH_TOOL) digest -ref $(call oci_ref,$(STAGING_CHART_REGISTRY))/$$c:$(VERSION)) || exit 1; \
		line="$$line$$c@$$d "; done; echo "$$line"

# The pushed index itself, not a local build, platform by platform, with the threshold of the pull request scan
# (image/scan); the docker CLI's login reaches the private staging package.
publish/scan: ## Trivy scan of every platform of the staged image IMAGE_DIGEST
	$(call require_var,IMAGE_DIGEST,the digest of the staged image index)
	$(foreach p,$(IMAGE_PLATFORMS),docker run --rm $(TRIVY_REMOTE_FLAGS) $(TRIVY_IMAGE) image --image-src remote \
		--platform $(p) --exit-code 1 --severity HIGH,CRITICAL --ignore-unfixed --no-progress \
		$(if $(filter true,$(REGISTRY_PLAIN_HTTP)),--insecure) $(STAGING_IMAGE_REGISTRY)/$(PUBLISH_IMAGE)@$(IMAGE_DIGEST) &&) true

# A version is published once: every public tag is looked up first, and one on another digest fails the run before
# anything is copied; one on the same digest is skipped, so a rerun completes a promotion that stopped halfway. The
# image goes first, so a published chart never points at a missing image.
publish/promote: ## Copy the staged image and charts of VERSION by digest to IMAGE_REGISTRY and CHART_REGISTRY
	$(call require_var,VERSION,the version to publish)
	$(call require_var,IMAGE_DIGEST,the digest the gate tested)
	$(call require_var,CHART_DIGESTS,the staged charts as <chart>@<digest>)
	$(PUBLISH_TOOL) promote $(PUBLISH_DRY_RUN) \
		-artifact $(STAGING_IMAGE_REGISTRY)/$(PUBLISH_IMAGE)@$(IMAGE_DIGEST)=$(IMAGE_REGISTRY)/$(PUBLISH_IMAGE):$(VERSION) \
		$(foreach c,$(CHART_DIGESTS),-artifact $(call oci_ref,$(STAGING_CHART_REGISTRY))/$(c)=$(call oci_ref,$(CHART_REGISTRY))/$(firstword $(subst @, ,$(c))):$(VERSION))

# Through the GitHub Packages API with GITHUB_TOKEN, and the registry login to read which platform manifests an index
# references: an untagged version goes only once no remaining version references it, so publications may overlap.
publish/prune-staging: ## Delete the staging version of VERSION, every staging version older than STAGING_MAX_AGE and their platform manifests
	$(PUBLISH_TOOL) prune-staging $(PUBLISH_DRY_RUN) $(addprefix -repository ,$(STAGING_REPOSITORIES)) \
		$(if $(VERSION),-tag $(VERSION)) -older-than $(STAGING_MAX_AGE)

publish/prune-snapshots: ## Delete snapshot versions older than SNAPSHOT_MAX_AGE beyond the newest SNAPSHOT_KEEP, and their platform manifests
	$(PUBLISH_TOOL) prune-snapshots $(PUBLISH_DRY_RUN) $(addprefix -repository ,$(PUBLIC_REPOSITORIES)) \
		-keep $(SNAPSHOT_KEEP) -max-age $(SNAPSHOT_MAX_AGE)
