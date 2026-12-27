# Copyright ectobase contributors
# SPDX-License-Identifier: Apache-2.0

GO ?= go
LOCALBIN := $(CURDIR)/bin
TEST_TIMEOUT ?= 30m
ENVTEST_K8S_VERSION ?= 1.33.0

.PHONY: all
all: build

.PHONY: build
build: ## Build every package
	$(GO) build ./...

.PHONY: binaries
binaries: ## Build the binaries into bin/
	$(GO) build -o $(LOCALBIN)/ ./cmd/...

.PHONY: generate
generate: ## Generate the CRD (the chart's crds/) and the deepcopy functions
	$(GO) tool controller-gen object:headerFile=hack/boilerplate.go.txt paths=./api/... crd:crdVersions=v1 output:crd:dir=deploy/helm/ectobase-provider-local-ephemeral/crds

.PHONY: docs-reference
docs-reference: ## Write the help of each command to docs/reference, for the site
	hack/docs-reference.sh

.PHONY: generated
generated: generate docs-reference tidy vendor-hash ## Bring every generated file up to date (CI checks it)

.PHONY: ci
ci: ## Run a group of CI, GROUP=NAME, or list the groups
	hack/ci.sh $(if $(GROUP),run $(GROUP),list)

.PHONY: fmt
fmt: ## Format the sources
	golangci-lint fmt ./...

.PHONY: vet
vet: ## Run go vet
	$(GO) vet ./...

.PHONY: lint
lint: ## Run golangci-lint
	golangci-lint run ./...

.PHONY: tidy
tidy: ## Tidy go.mod (never prompts for git credentials)
	GOWORK=off GIT_TERMINAL_PROMPT=0 $(GO) mod tidy

.PHONY: envtest-assets
envtest-assets: ## Download envtest's kube-apiserver and etcd into bin/k8s and print their directory
	@$(GO) tool setup-envtest use $(ENVTEST_K8S_VERSION) --bin-dir $(LOCALBIN) -p path

.PHONY: test
test: ## Run every test, rootless, with envtest's kube-apiserver and etcd
	KUBEBUILDER_ASSETS="$$($(MAKE) -s envtest-assets)" $(GO) test -timeout $(TEST_TIMEOUT) ./... $(testargs)

.PHONY: test-short
test-short: ## Run the tests that need no API server
	KUBEBUILDER_ASSETS= $(GO) test ./... $(testargs)

# The sibling checkouts make dev-workspace puts into ../go.work.
WORKSPACE_MODULES ?= ectobase ectobase/eri ectobase-provider-local-ephemeral

.PHONY: dev-workspace
dev-workspace: ## Write ../go.work using the sibling checkouts, for local multi-repo work (untracked; GOWORK=off ignores it)
	hack/dev-workspace.sh $(WORKSPACE_MODULES)

# The NixOS VM test: the test binaries are built here and run as root in a VM (nix/vmtest).
# The driver keeps its sockets in XDG_RUNTIME_DIR: a private and short one per run.
VMTEST_BIN ?= $(CURDIR)/bin/vmtest

.PHONY: test-vm
test-vm: ## Run the volumeplugin on XFS and btrfs, in a NixOS VM (needs /dev/kvm, no root)
	rm -rf $(VMTEST_BIN) && mkdir -p $(VMTEST_BIN)
	$(GO) test -c -o $(VMTEST_BIN)/hostplugin.test ./pkg/hostplugin
	$(GO) test -c -o $(VMTEST_BIN)/volumeplugin.test ./cmd/ectobase-local-ephemeral-volumeplugin
	rt=$$(mktemp -d /tmp/vmt.XXXXXX) && trap 'rm -rf "$$rt"' EXIT && trap 'exit 130' INT TERM && \
	cd $(VMTEST_BIN) && XDG_RUNTIME_DIR="$$rt" ECTOBASE_VMTEST_BIN=$(VMTEST_BIN) ECTOBASE_VMTEST_PATH="$$PATH" \
		"$$(nix build --no-link --print-out-paths $(CURDIR)#checks.x86_64-linux.vm-host.driver)/bin/nixos-test-driver"

# The package whose vendor directory nix/vendor-hash pins.
VENDOR_PACKAGE := ectobase-local-ephemeral-volumeplugin
# The images (flake outputs image-<name>): ghcr.io/ectobase/<name>:<revision>.
IMAGES := ectobase-local-ephemeral-volumeprovider ectobase-local-ephemeral-volumeplugin

.PHONY: vendor-hash
vendor-hash: ## Set nix/vendor-hash to the Go modules of go.mod and go.sum (after every change of them)
	hack/update-vendor-hash.sh $(VENDOR_PACKAGE)

.PHONY: images
images: ## Build every image with Nix and load it into Docker
	@set -e; for i in $(IMAGES); do docker load -i "$$(nix build --no-link --print-out-paths .#image-$$i)"; done

.PHONY: test-images
test-images: images ## Run each image's binary with --help, by name too (the exec probes), and the volumeplugin's tools
	@set -e; for i in $(IMAGES); do \
		ref="ghcr.io/ectobase/$$i:$$(nix eval --raw .#image-$$i.imageTag)"; \
		docker run --rm "$$ref" --help >/dev/null; \
		docker run --rm --entrypoint "$$i" "$$ref" --help >/dev/null; \
		echo "ok $$ref"; \
	done; \
	docker run --rm --entrypoint prlimit "$$ref" --as=1073741824 -- qemu-img --version

.PHONY: push-images
push-images: images ## Push every image to ghcr.io (for CI; needs a login)
	@set -e; for i in $(IMAGES); do docker push "ghcr.io/ectobase/$$i:$$(nix eval --raw .#image-$$i.imageTag)"; done

CHART := deploy/helm/ectobase-provider-local-ephemeral

.PHONY: test-chart
test-chart: ## Lint, render and validate the chart (kubeconform, Kubernetes 1.33) and compare its golden file
	hack/test-chart.sh $(CHART) ectobase-system e2e

.PHONY: chart-golden
chart-golden: ## Rewrite the chart's golden file (deploy/helm/testdata) from its render
	UPDATE_GOLDEN=1 hack/test-chart.sh $(CHART) ectobase-system e2e

.PHONY: bump-core
bump-core: ## Require core and its ERI module at REV, a pushed core commit: go.mod, go.sum, flake.nix, flake.lock and nix/vendor-hash
	@test -n "$(REV)" || { echo "usage: make bump-core REV=<core commit>"; exit 2; }
	hack/bump-core.sh $(REV) $(VENDOR_PACKAGE)
