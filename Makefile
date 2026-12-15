SHELL = bash
WORKSPACE = $(shell pwd)
MAINTAINER = "Aerospike <info@aerospike.com>"
DESCRIPTION = "Aerospike Backup Service"
HOMEPAGE = "https://www.aerospike.com"
VENDOR = "Aerospike INC"
LICENSE = "Apache License 2.0"

BINARY_NAME=aerospike-backup-service
CMD_DIR = cmd/backup
BUILD_DIR = build
TARGET_DIR = $(BUILD_DIR)/target
PACKAGE_DIR = $(BUILD_DIR)/package

ARCHS ?= linux/amd64 linux/arm64
PACKAGERS ?= deb rpm

IMAGE_TAG ?= test
IMAGE_REPO ?= aerospike/aerospike-backup-service
IMAGE_CACHE_FROM ?=
IMAGE_CACHE_TO ?=
IMAGE_OUTPUT ?= type=image,push=true
TARGET=$(TARGET_DIR)/$(BINARY_NAME)
ifneq ($(strip $(OS))$(strip $(ARCH)),)
    TARGET=$(TARGET_DIR)/$(BINARY_NAME)_$(OS)_$(ARCH)
endif

GIT_COMMIT := $(shell git rev-parse HEAD)
VERSION ?= $(shell cat VERSION)

# Go parameters
GO ?= $(shell which go || echo "/usr/local/go/bin/go")
# go.uber.org/nilaway has no tagged releases; pin the module pseudo-version.
NILAWAY_VERSION = v0.0.0-20261213234709-e1d86f105b6d
# Keep in sync with golang.org/x/tools in go.mod.
DEADCODE_VERSION = v0.49.0
NFPM ?= $(shell which nfpm)
OS ?= $(shell $(GO) env GOOS)
ARCH ?= $(shell $(GO) env GOARCH)
REGISTRY ?= "docker.io"

PREFIX ?= /usr/local
BINDIR ?= $(PREFIX)/bin
DESTDIR ?=

BUILD_MODE ?= release

ifeq ($(filter debug release,$(BUILD_MODE)),)
$(error BUILD_MODE must be 'debug' or 'release', got '$(BUILD_MODE)')
endif

LDFLAGS_COMMON = \
-X github.com/aerospike/aerospike-backup-service/v3.CommitHash=$(GIT_COMMIT) \
-X github.com/aerospike/aerospike-backup-service/v3.BuildTime=$(shell date -u +'%Y-%m-%dT%H:%M:%SZ')

GOBUILD_debug   = GOOS=$(OS) GOARCH=$(ARCH) CGO_ENABLED=0 $(GO) build -tags debug -gcflags "all=-N -l" -ldflags="$(LDFLAGS_COMMON)"
GOBUILD_release = GOOS=$(OS) GOARCH=$(ARCH) CGO_ENABLED=0 $(GO) build -trimpath -ldflags="-s -w $(LDFLAGS_COMMON)"

GOBUILD = $(GOBUILD_$(BUILD_MODE))
GOTEST = $(GO) test
GOCLEAN = $(GO) clean
GOBIN_VERSION = $(shell $(GO) version 2>/dev/null)

.PHONY: submodules
submodules:
	git submodule update --init --recursive

.PHONY: build
build: submodules
	mkdir -p $(TARGET_DIR)
	$(GOBUILD) -o $(TARGET) ./$(CMD_DIR)

.PHONY: buildx
buildx:
	@for arch in $(ARCHS); do \
	   OS=$$(echo $$arch | cut -d/ -f1); \
	   ARCH=$$(echo $$arch | cut -d/ -f2); \
	   OS=$$OS ARCH=$$ARCH $(MAKE) build; \
	done

.PHONY: install
install: build
	install -d $(DESTDIR)$(BINDIR)
	install -m 755 $(TARGET) $(DESTDIR)$(BINDIR)/$(BINARY_NAME)

.PHONY: uninstall
uninstall:
	rm -f $(DESTDIR)$(BINDIR)/$(BINARY_NAME)

.PHONY: packages
packages: buildx
	@for arch in $(ARCHS); do \
	   OS=$$(echo $$arch | cut -d/ -f1); \
	   ARCH=$$(echo $$arch | cut -d/ -f2); \
	   OS=$$OS ARCH=$$ARCH \
	   NAME=$(BINARY_NAME) \
	   VERSION=$(VERSION) \
	   WORKSPACE=$(WORKSPACE) \
	   MAINTAINER=$(MAINTAINER) \
	   DESCRIPTION=$(DESCRIPTION) \
	   HOMEPAGE=$(HOMEPAGE) \
	   VENDOR=$(VENDOR) \
	   LICENSE=$(LICENSE) \
	   envsubst '$$OS $$ARCH $$NAME $$VERSION $$WORKSPACE $$MAINTAINER $$DESCRIPTION $$HOMEPAGE $$VENDOR $$LICENSE' \
	   < $(PACKAGE_DIR)/nfpm.tmpl.yaml > $(PACKAGE_DIR)/nfpm-$$OS-$$ARCH.yaml; \
	   for packager in $(PACKAGERS); do \
	      $(NFPM) package \
	      --config $(PACKAGE_DIR)/nfpm-$$OS-$$ARCH.yaml \
	      --packager $$packager \
	      --target $(TARGET_DIR); \
	   done; \
	done

.PHONY: checksums
checksums:
	@find . -type f \
	   \( -name '*.deb' -o -name '*.rpm' \) \
	   -exec sh -c 'sha256sum "$$1" | cut -d" " -f1 > "$$1.sha256"' _ {} \;

.PHONY: docker-build
docker-build:
	@GO_VERSION="$$(curl -s 'https://go.dev/dl/?mode=json&include=all' | \
		jq -r --arg ver "go$$($(GO) mod edit -json | \
		jq -r '.Go' | cut -d. -f1-2)" '.[] | select(.version | startswith($$ver)) | .version' | \
		sort -V | tail -n1 | cut -c3- | tr -d '\n')"; \
	DOCKER_BUILDKIT=1 docker build --progress=plain \
	--tag $(IMAGE_REPO):$(IMAGE_TAG) \
	--build-arg GO_VERSION="$$GO_VERSION" \
	--build-arg REGISTRY=$(REGISTRY) \
	--build-arg BUILD_MODE=$(BUILD_MODE) \
	--file $(WORKSPACE)/Dockerfile .

.PHONY: docker-buildx
docker-buildx:
	cd ./build/scripts && ./docker-buildx.sh \
	--repo $(IMAGE_REPO) \
	--tag $(IMAGE_TAG) \
	--registry $(REGISTRY) \
	--platforms "$(ARCHS)" \
	--cache-to "$(IMAGE_CACHE_TO)" \
	--cache-from "$(IMAGE_CACHE_FROM)" \
	--output "$(IMAGE_OUTPUT)" \
	--build-mode "$(BUILD_MODE)"

.PHONY: test
test:
	$(GOTEST) -v ./...

# INTEGRATION_SHARDS splits the integration tests over that many processes run at once, each
# with its own containers. INTEGRATION_TIMEOUT bounds one process.
INTEGRATION_SHARDS ?= 1
INTEGRATION_TIMEOUT ?= 30m
INTEGRATION_DIR = $(WORKSPACE)/$(TARGET_DIR)/integration

.PHONY: test-integration
test-integration:
ifeq ($(INTEGRATION_SHARDS),1)
	$(GOTEST) -tags=integration -count=1 -v -timeout $(INTEGRATION_TIMEOUT) ./test/integration/...
else
	mkdir -p $(INTEGRATION_DIR)
	$(GOTEST) -c -tags=integration -o $(INTEGRATION_DIR)/integration.test ./test/integration
	cd test/integration && seq $(INTEGRATION_SHARDS) | xargs -P $(INTEGRATION_SHARDS) -n 1 sh -c '\
		log=$(INTEGRATION_DIR)/shard-$$1.log; \
		ABS_IT_SHARD=$$1/$(INTEGRATION_SHARDS) $(INTEGRATION_DIR)/integration.test \
			-test.v -test.count=1 -test.timeout=$(INTEGRATION_TIMEOUT) > $$log 2>&1 \
		&& echo "shard $$1: ok" \
		|| { grep -e "--- FAIL" $$log; echo "shard $$1: FAILED, see $$log"; exit 1; }' sh
endif

.PHONY: test-cover
test-cover:
	$(GOTEST) -race -tags=ci ./... -coverprofile=coverage.out -covermode=atomic
	grep -v -E -f .covignore coverage.out > coverage.filtered.out
	$(GO) tool cover -func=coverage.filtered.out | tail -1

.PHONY: test-cover-html
test-cover-html: test-cover
	$(GO) tool cover -html=coverage.filtered.out -o coverage.html

# mocks-generate: runs mockgen over pkg/service* interfaces and writes mockgen.go next to each
#   package. Used by tests; committed mocks must match this output (see mocks-check).
.PHONY: mocks-generate
mocks-generate:
	$(WORKSPACE)/build/scripts/generate-mocks.sh

# Ensure committed mock files match the output of mocks-generate (no hand-edits, no stale mocks).
# The find runs inside the recipe (not at parse time) so it picks up newly created files.
.PHONY: mocks-check
mocks-check: mocks-generate
	@UNTRACKED=$$(git ls-files --others --exclude-standard '*mockgen.go'); \
	if [ -n "$$UNTRACKED" ]; then \
		echo "Untracked mock files found — these should be committed:"; \
		echo "$$UNTRACKED"; \
		exit 1; \
	fi
	@git diff --exit-code -- $$(find . -name '*mockgen.go' -not -path './.git/*') \
		|| (echo "Mock files are out of date. Run 'make mocks-generate' and commit the changes." && exit 1)

.PHONY: format
format:
	gci -w .
	$(GO) fmt ./...

.PHONY: lint
lint:
	golangci-lint run ./...

# Production packages only: skip tests, generated mocks, the docs generator, and
# out-of-module code (stdlib/deps). NilAway otherwise traces into net/http and similar.
# -experimental-struct-init-v2 also reports pointer fields a struct literal leaves unset.
.PHONY: nilaway
nilaway: submodules
	set -euo pipefail; \
	packages="$$($(GO) list ./... | grep -vE '/(build/docs|docs)$$')"; \
	$(GO) run go.uber.org/nilaway/cmd/nilaway@$(NILAWAY_VERSION) \
		-test=false \
		-experimental-struct-init-v2 \
		-exclude-test-files \
		-exclude-file-docstrings='Code generated' \
		-include-pkgs=$$($(GO) list -m) \
		$$packages

# Whole-program reachability from the service binary. See https://go.dev/blog/deadcode
# pkg/validation is a standalone API (config/restore checks) not wired from cmd/backup.
DEADCODE_IGNORE = pkg/validation/
.PHONY: deadcode
deadcode: submodules
	set -euo pipefail; \
	out="$$($(GO) run golang.org/x/tools/cmd/deadcode@$(DEADCODE_VERSION) \
		-filter=github.com/aerospike/aerospike-backup-service \
		./cmd/backup)"; \
	out="$$(printf '%s' "$$out" | grep -vF '$(DEADCODE_IGNORE)' || true)"; \
	if [ -n "$$out" ]; then \
		echo "$$out"; \
		echo "Unreachable functions found. Run the command above without the Makefile wrapper for details."; \
		exit 1; \
	fi

.PHONY: lint-fix
lint-fix:
	golangci-lint run --fix ./...

# docs: generates OpenAPI artifacts, config schema, README sections, DTO markdown,
#   examples, and metrics.json in one pass. Requires Go and Node (npx).
.PHONY: docs
docs:
	cd $(WORKSPACE) && $(GO) run ./build/docs

DOCS_GENERATED := docs/docs.go docs/openapi.json docs/config.schema.json \
	README.md docs/installation.md docs/configuration.md docs/api-examples.md \
	docs/architecture.md docs/monitoring.md docs/migration.md docs/security.md \
	docs/development.md docs/examples/ docs/readme/dto/ docs/metrics.json \
	build/package/README.md

# Ensure committed generated docs match the output of docs (no hand-edits, no stale docs).
.PHONY: docs-check
docs-check: docs
	@git diff --exit-code -- $(DOCS_GENERATED) \
		|| (echo "Generated docs are out of date. Run 'make docs' and commit the changes." && exit 1)
	@UNTRACKED=$$(git ls-files --others --exclude-standard $(DOCS_GENERATED)); \
	if [ -n "$$UNTRACKED" ]; then \
		echo "Untracked generated doc files found — these should be committed:"; \
		echo "$$UNTRACKED"; \
		exit 1; \
	fi

.PHONY: tidy
tidy:
	$(GO) mod tidy

# Verify generated artifacts are committed and up to date (for CI).
.PHONY: generated-check
generated-check: mocks-check docs-check

# Full local PR checklist.
.PHONY: pr
pr: tidy mocks-check format lint-fix test docs

# Both variables are required in one invocation: helm-chart-release reads the VERSION that
# service-release just wrote, so running them separately leaves Chart.yaml describing a
# release that does not exist yet.
#   NEXT_VERSION=v3.8.0 NEXT_HELM_CHART_VERSION=3.1.0 make release
.PHONY: release
release: service-release helm-chart-release

.PHONY: service-release
service-release:
	cd ./build/scripts && ./release.sh $(NEXT_VERSION)

.PHONY: helm-chart-release
helm-chart-release:
	cd ./build/scripts && ./helm-chart-release.sh $(NEXT_HELM_CHART_VERSION)

.PHONY: clean
clean:
	$(GOCLEAN)
	rm -rf $(TARGET_DIR)/*
	@find . -type f -name 'nfpm-*-*.yaml' -exec rm -f {} +
	git submodule foreach --recursive git clean -fd; \
	git submodule deinit --all -f

.PHONY: vulnerability-scan
vulnerability-scan:
	snyk test --policy-path=.snyk --severity-threshold=high

.PHONY: vulnerability-scan-container
vulnerability-scan-container:
	snyk container test $(IMAGE_REPO):$(IMAGE_TAG) \
	--policy-path=.snyk \
	--file=Dockerfile \
	--severity-threshold=high
