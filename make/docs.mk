# The documentation site: the Markdown pages listed in docs/site.yaml, built with Hugo and the Docsy theme. Hugo and
# Dart Sass come from .tools/bin (make tools/install); the theme and the front-end packages are fetched into
# .tools/docs-cache and .tools/docs-site, so nothing is installed globally and no Node is needed.
.PHONY: docs/build docs/serve docs/check docs/stage docs/tool

DOCS_SITE := $(CURDIR)/.tools/docs-site
DOCS_CACHE := $(CURDIR)/.tools/docs-cache
DOCS_TOOL := $(DOCS_CACHE)/docs-site
# Path the site is served under: "/" locally and for the preview; set it for a deployment below a path.
DOCS_BASE ?= /
HUGO := $(TOOLS_BIN)/hugo
# Hugo resolves its theme as a Go module: outside go.work, with its own module cache and no cgo.
DOCS_ENV := GOWORK=off CGO_ENABLED=0 GOMODCACHE=$(DOCS_CACHE)/gomod GOFLAGS=-modcacherw GOTOOLCHAIN=local \
	HUGO_CACHEDIR=$(DOCS_CACHE)/hugo

# The theme is a Hugo module; it declares the Bootstrap and Font Awesome versions below in its package.json, so a
# theme update moves them too. Mermaid and lunr are served from the site itself, not from a CDN.
# renovate: datasource=go depName=github.com/docsy/docsy/theme
DOCSY_VERSION := v0.18.1
# renovate: datasource=npm depName=bootstrap
BOOTSTRAP_VERSION := 5.3.8
# renovate: datasource=npm depName=@fortawesome/fontawesome-free
FONTAWESOME_VERSION := 7.3.1
# renovate: datasource=npm depName=mermaid
MERMAID_VERSION := 11.17.2
# renovate: datasource=npm depName=lunr
LUNR_VERSION := 2.3.9

DOCS_STAGE_FLAGS := -root $(CURDIR) -site $(DOCS_SITE) -base $(DOCS_BASE) -theme github.com/docsy/docsy/theme@$(DOCSY_VERSION)

docs/tool: tools/install
	cd dev/tools && CGO_ENABLED=0 GOWORK=off go build -o $(DOCS_TOOL) ./docs-site

# Fails on a link that leads nowhere and on a Markdown file under docs/ that docs/site.yaml does not list.
docs/stage: docs/tool ## Stage the pages of docs/site.yaml into the Hugo project under .tools/docs-site
	$(DOCS_TOOL) vendor -site $(DOCS_SITE) -pkg bootstrap@$(BOOTSTRAP_VERSION) \
		-pkg @fortawesome/fontawesome-free@$(FONTAWESOME_VERSION) -pkg mermaid@$(MERMAID_VERSION) -pkg lunr@$(LUNR_VERSION)
	$(DOCS_TOOL) stage $(DOCS_STAGE_FLAGS)

docs/build: docs/stage ## Build the site into .tools/docs-site/public
	cd $(DOCS_SITE) && $(DOCS_ENV) $(HUGO) --minify --panicOnWarning --baseURL $(DOCS_BASE) --destination public

docs/serve: docs/stage ## Serve the site with live reload on http://localhost:1313, restaging on every edit
	cd $(DOCS_SITE) && $(DOCS_ENV) $(DOCS_TOOL) serve $(DOCS_STAGE_FLAGS) -hugo $(HUGO) -- --bind 127.0.0.1 --port 1313

docs/check: docs/build ## Staging and link checks, then the built site: broken links and requests to other hosts
	$(DOCS_TOOL) check -public $(DOCS_SITE)/public -base $(DOCS_BASE)
