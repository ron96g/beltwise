# Image URL to use all building/pushing image targets
IMG ?= controller:latest
# YEAR defines the year value used for substituting the YEAR placeholder in the boilerplate header.
YEAR ?= $(shell date +%Y)

# Get the currently used golang install path (in GOPATH/bin, unless GOBIN is set)
ifeq (,$(shell go env GOBIN))
GOBIN=$(shell go env GOPATH)/bin
else
GOBIN=$(shell go env GOBIN)
endif

# CONTAINER_TOOL defines the container tool to be used for building images.
# Be aware that the target commands are only tested with Docker which is
# scaffolded by default. However, you might want to replace it to use other
# tools. (i.e. podman)
CONTAINER_TOOL ?= docker

# Setting SHELL to bash allows bash commands to be executed by recipes.
# Options are set to exit when a recipe line exits non-zero or a piped command fails.
SHELL = /usr/bin/env bash -o pipefail
.SHELLFLAGS = -ec

.PHONY: all
all: build

##@ General

# The help target prints out all targets with their descriptions organized
# beneath their categories. The categories are represented by '##@' and the
# target descriptions by '##'. The awk command is responsible for reading the
# entire set of makefiles included in this invocation, looking for lines of the
# file as xyz: ## something, and then pretty-format the target and help. Then,
# if there's a line with ##@ something, that gets pretty-printed as a category.
# More info on the usage of ANSI control characters for terminal formatting:
# https://en.wikipedia.org/wiki/ANSI_escape_code#SGR_parameters
# More info on the awk command:
# http://linuxcommand.org/lc3_adv_awk.php

.PHONY: help
help: ## Display this help.
	@awk 'BEGIN {FS = ":.*##"; printf "\nUsage:\n  make \033[36m<target>\033[0m\n"} /^[a-zA-Z_0-9-]+:.*?##/ { printf "  \033[36m%-15s\033[0m %s\n", $$1, $$2 } /^##@/ { printf "\n\033[1m%s\033[0m\n", substr($$0, 5) } ' $(MAKEFILE_LIST)

##@ Development

.PHONY: manifests
manifests: controller-gen ## Generate WebhookConfiguration, ClusterRole and CustomResourceDefinition objects.
	"$(CONTROLLER_GEN)" rbac:roleName=manager-role crd webhook paths="{./api/...,./internal/...,./cmd/...}" output:crd:artifacts:config=config/crd/bases

.PHONY: generate
generate: controller-gen ## Generate code containing DeepCopy, DeepCopyInto, and DeepCopyObject method implementations.
	"$(CONTROLLER_GEN)" object:headerFile="hack/boilerplate.go.txt",year=$(YEAR) paths="{./api/...,./internal/...,./cmd/...}"

.PHONY: fmt
fmt: ## Run go fmt against code.
	go fmt ./...

.PHONY: fmt-yaml
fmt-yaml: yamlfmt ## Format the repository's YAML (google/yamlfmt, ../.yamlfmt; generated CRDs/RBAC excluded).
	cd .. && "$(YAMLFMT)" '**/*.{yaml,yml}'

.PHONY: lint-yaml
lint-yaml: yamlfmt ## Fail on unformatted YAML (CI).
	cd .. && "$(YAMLFMT)" -lint '**/*.{yaml,yml}'

.PHONY: vet
vet: ## Run go vet against code.
	go vet ./...

.PHONY: test
test: manifests generate fmt vet setup-envtest ## Run tests.
	KUBEBUILDER_ASSETS="$(shell "$(ENVTEST)" use $(ENVTEST_K8S_VERSION) --bin-dir "$(LOCALBIN)" -p path)" go test $$(go list ./... | grep -v /e2e) -coverprofile cover.out

# TODO(user): To use a different vendor for e2e tests, modify the setup under 'tests/e2e'.
# The default setup assumes Kind is pre-installed and builds/loads the Manager Docker image locally.
# kubectl kuberc is disabled by default for test isolation; enable with:
# - KUBECTL_KUBERC=true
# CertManager is installed by default; skip with:
# - CERT_MANAGER_INSTALL_SKIP=true
KIND_CLUSTER ?= controlplane-test-e2e

.PHONY: setup-test-e2e
setup-test-e2e: ## Set up a Kind cluster for e2e tests if it does not exist
	@command -v $(KIND) >/dev/null 2>&1 || { \
		echo "Kind is not installed. Please install Kind manually."; \
		exit 1; \
	}
	@case "$$($(KIND) get clusters)" in \
		*"$(KIND_CLUSTER)"*) \
			echo "Kind cluster '$(KIND_CLUSTER)' already exists. Skipping creation." ;; \
		*) \
			echo "Creating Kind cluster '$(KIND_CLUSTER)'..."; \
			$(KIND) create cluster --name $(KIND_CLUSTER) ;; \
	esac

.PHONY: test-e2e
test-e2e: setup-test-e2e manifests generate fmt vet ## Run the e2e tests. Expected an isolated environment using Kind.
	KIND=$(KIND) KIND_CLUSTER=$(KIND_CLUSTER) go test -tags=e2e ./test/e2e/ -v -ginkgo.v
	$(MAKE) cleanup-test-e2e

.PHONY: cleanup-test-e2e
cleanup-test-e2e: ## Tear down the Kind cluster used for e2e tests
	@$(KIND) delete cluster --name $(KIND_CLUSTER)

.PHONY: lint
lint: golangci-lint ## Run golangci-lint linter
	"$(GOLANGCI_LINT)" run

.PHONY: lint-fix
lint-fix: golangci-lint ## Run golangci-lint linter and perform fixes
	"$(GOLANGCI_LINT)" run --fix

.PHONY: lint-config
lint-config: golangci-lint ## Verify golangci-lint linter configuration
	"$(GOLANGCI_LINT)" config verify

##@ Build

.PHONY: build
build: manifests generate fmt vet ## Build manager binary.
	go build -o bin/manager ./cmd

.PHONY: run
# The factory's data root (ADR-0174): keyed by the cluster, never the checkout, so every worktree targeting the same
# cluster shares mirrors, workspaces, sessions, caches and transcripts. DATA_ROOT=... overrides it.
KUBE_CONTEXT := $(shell kubectl config current-context 2>/dev/null | tr -c 'A-Za-z0-9._\n-' '_' )
DATA_ROOT ?= $${XDG_STATE_HOME:-$$HOME/.local/state}/software-factory/$(or $(KUBE_CONTEXT),default)
STATE_FLAGS = --data-root="$(DATA_ROOT)"
NODE ?= $(shell command -v node)
# The Mermaid parser publish_artifact validates diagrams with (ADR-0160); installed from its lockfile.
MERMAID_CHECK = --mermaid-check=$(CURDIR)/mermaid-check/check.mjs --node=$(NODE)

.PHONY: mermaid-check
mermaid-check: mermaid-check/node_modules/.package-lock.json ## Install the Mermaid parser helper (ADR-0160).
mermaid-check/node_modules/.package-lock.json: mermaid-check/package.json mermaid-check/package-lock.json
	cd mermaid-check && npm ci --no-audit --no-fund

# Both run targets resolve definitions from the cluster: `make install`, then apply them from the manifests repository
# (kubectl apply -k "github.com/ron96g/software-factory-manifests//overlays/kind?ref=main", ADR-0195).
run: manifests generate fmt vet mermaid-check ## Run a controller from your host with the fake data plane (reads ./.env when present).
	go run ./cmd $(if $(wildcard .env),--env-file=.env,) $(STATE_FLAGS) $(MERMAID_CHECK) --ui-unauthenticated

.PHONY: run-bwrap
run-bwrap: manifests generate fmt vet mermaid-check ## Run a controller from your host that executes real agents in the bwrap sandbox.
	go run ./cmd $(if $(wildcard .env),--env-file=.env,) $(STATE_FLAGS) --runtime-backend=bwrap \
		--runner=$(abspath $(CURDIR)/../dataplane/runner.ts) \
		--node=$(NODE) --mermaid-check=$(CURDIR)/mermaid-check/check.mjs --ui-unauthenticated

.PHONY: migrate-data-root
migrate-data-root: ## Copy the old checkout-relative .data/ state into DATA_ROOT once (never deletes, never overwrites; ADR-0174 §6).
	@root="$(DATA_ROOT)"; mkdir -p "$$root"; echo "migrating into $$root"; \
	for d in mirrors workspaces sessions cache; do \
		if [ -d "$(abspath $(CURDIR)/../.data)/$$d" ]; then mkdir -p "$$root/$$d" && cp -an "$(abspath $(CURDIR)/../.data)/$$d/." "$$root/$$d/" && echo "  copied $$d"; fi; \
	done; \
	if [ -f "$(CURDIR)/.data/transcripts.db" ] && [ ! -e "$$root/transcripts.db" ]; then \
		cp -a "$(CURDIR)/.data/transcripts.db" "$$root/transcripts.db" && echo "  copied transcripts.db"; fi

# If you wish to build the manager image targeting other platforms you can use the --platform flag.
# (i.e. docker build --platform linux/arm64). However, you must enable docker buildKit for it.
# More info: https://docs.docker.com/develop/develop-images/build_enhancements/
# Override BASE_IMAGE to build from another registry, e.g.
# make docker-build IMG=<img> BASE_IMAGE=docker.io/library/golang:1.26
.PHONY: docker-build
docker-build: ## Build docker image with the manager.
	$(CONTAINER_TOOL) build $(if $(BASE_IMAGE),--build-arg BASE_IMAGE=$(BASE_IMAGE)) -t ${IMG} .

# The data-plane runner image of the kubernetes backend (ADR-0187 §2), built from ../dataplane.
RUNNER_IMG ?= factory-runner:dev
RUNNER_KIND_CLUSTER ?= rtbench

.PHONY: runner-image
runner-image: ## Build the data-plane runner image (RUNNER_IMG).
	$(CONTAINER_TOOL) build $(if $(NODE_IMAGE),--build-arg NODE_IMAGE=$(NODE_IMAGE)) -t ${RUNNER_IMG} ../dataplane

.PHONY: kind-load-runner
kind-load-runner: runner-image ## Build the runner image and load it into the kind cluster RUNNER_KIND_CLUSTER.
	$(KIND) load docker-image ${RUNNER_IMG} --name $(RUNNER_KIND_CLUSTER)

# The toolchain images (ADR-0204): the runner image extended per toolchain (../dataplane/images/<name>), named
# <RUNNER_IMG repo>-<name>:<tag>, e.g. factory-runner-go:dev. A SandboxProfile names one as its `image`.
TOOLCHAIN_IMAGES ?= go node python
RUNNER_REPO = $(firstword $(subst :, ,$(RUNNER_IMG)))
RUNNER_TAG = $(or $(word 2,$(subst :, ,$(RUNNER_IMG))),latest)

.PHONY: toolchain-images
toolchain-images: runner-image ## Build the toolchain images (RUNNER_IMG extended per toolchain).
	for t in $(TOOLCHAIN_IMAGES); do \
	  $(CONTAINER_TOOL) build --build-arg BASE_IMAGE=${RUNNER_IMG} -t $(RUNNER_REPO)-$$t:$(RUNNER_TAG) ../dataplane/images/$$t || exit 1; \
	done

.PHONY: kind-load-toolchains
kind-load-toolchains: toolchain-images ## Build the toolchain images and load them into the kind cluster RUNNER_KIND_CLUSTER.
	for t in $(TOOLCHAIN_IMAGES); do $(KIND) load docker-image $(RUNNER_REPO)-$$t:$(RUNNER_TAG) --name $(RUNNER_KIND_CLUSTER) || exit 1; done

# The kubernetes backend's real-cluster acceptance suite (AC-K1 cluster criteria), gated off in `make test`. It uses only
# the kube context FACTORY_KIND_CONTEXT (never the current one), deploys the manager in-cluster (config/kind) and
# config/runs, and needs both images loaded into the kind cluster.
FACTORY_KIND_CONTEXT ?= kind-rtbench
MANAGER_KIND_IMG ?= factory-manager:dev

.PHONY: kind-load-manager
kind-load-manager: ## Build the manager image (MANAGER_KIND_IMG) and load it into RUNNER_KIND_CLUSTER.
	$(MAKE) docker-build IMG=$(MANAGER_KIND_IMG)
	$(KIND) load docker-image ${MANAGER_KIND_IMG} --name $(RUNNER_KIND_CLUSTER)

# The console image (../ui), run as a sidecar of the manager in config/kind.
UI_IMG ?= factory-ui:dev

.PHONY: ui-image
ui-image: ## Build the console image (UI_IMG).
	$(CONTAINER_TOOL) build $(if $(NODE_IMAGE),--build-arg NODE_IMAGE=$(NODE_IMAGE)) -t ${UI_IMG} ../ui

.PHONY: kind-load-ui
kind-load-ui: ui-image ## Build the console image and load it into RUNNER_KIND_CLUSTER.
	$(KIND) load docker-image ${UI_IMG} --name $(RUNNER_KIND_CLUSTER)

##@ Kind (the whole factory on a kind cluster)

# The cluster `make kind-up` brings the factory up on. Separate from RUNNER_KIND_CLUSTER (the suite's cluster).
KIND_UP_CLUSTER ?= factory

.PHONY: kind-cluster
kind-cluster: ## Create the kind cluster KIND_UP_CLUSTER (with the devices gVisor needs) and install runsc.
	./hack/kind/cluster.sh $(KIND_UP_CLUSTER)

.PHONY: kind-up
kind-up: manifests kustomize ## Bring the whole factory up on the kind cluster KIND_UP_CLUSTER, built from the checkout (images, CRDs, manifests, TLS).
	$(MAKE) kind-load-toolchains RUNNER_KIND_CLUSTER=$(KIND_UP_CLUSTER)
	$(MAKE) kind-load-manager RUNNER_KIND_CLUSTER=$(KIND_UP_CLUSTER)
	$(MAKE) kind-load-ui RUNNER_KIND_CLUSTER=$(KIND_UP_CLUSTER)
	KUSTOMIZE=$(KUSTOMIZE) ./hack/kind/up.sh $(KIND_UP_CLUSTER)

# The published images (ADR-0217, ADR-0219): ./install.sh's default, and this target, pull them instead of building.
GHCR_PREFIX ?= ghcr.io/ron96g/beltwise
IMAGE_TAG ?= main

.PHONY: kind-up-release
kind-up-release: kustomize ## Bring the whole factory up on KIND_UP_CLUSTER using the published GHCR images (IMAGE_TAG; no local build, ADR-0219).
	cd config/release && "$(KUSTOMIZE)" edit set image factory-manager=$(GHCR_PREFIX)-manager:$(IMAGE_TAG) factory-ui=$(GHCR_PREFIX)-console:$(IMAGE_TAG)
	sed -i "s#value: $(GHCR_PREFIX)-runner:.*#value: $(GHCR_PREFIX)-runner:$(IMAGE_TAG)#" config/release/runner_image.yaml
	KUSTOMIZE=$(KUSTOMIZE) FACTORY_KUSTOMIZE_DIR=config/release ./hack/kind/up.sh $(KIND_UP_CLUSTER)

.PHONY: kind-secrets
kind-secrets: ## Create the Kubernetes Secrets the applied definitions reference, from controlplane/.env (ADR-0132).
	./hack/kind/secrets.sh $(KIND_UP_CLUSTER)

.PHONY: kind-console
kind-console: ## Dev only (feature work): forward the UI API and run the Next dev server; `make kind-up` serves the console on :7890.
	./hack/kind/console.sh $(KIND_UP_CLUSTER)

.PHONY: kind-down
kind-down: ## Delete the kind cluster KIND_UP_CLUSTER.
	$(KIND) delete cluster --name $(KIND_UP_CLUSTER)

.PHONY: test-cluster
test-cluster: kind-load-runner kind-load-manager kustomize ## Run the real-cluster acceptance suite in-cluster on FACTORY_KIND_CONTEXT.
	FACTORY_KIND_CONTEXT=$(FACTORY_KIND_CONTEXT) FACTORY_RUNNER_IMAGE=$(RUNNER_IMG) FACTORY_MANAGER_IMAGE=$(MANAGER_KIND_IMG) \
		go test ./test/acceptance/ -run 'TestAC_K[12]_Cluster' -count=1 -v -timeout 30m

.PHONY: docker-push
docker-push: ## Push docker image with the manager.
	$(CONTAINER_TOOL) push ${IMG}

# PLATFORMS defines the target platforms for the manager image be built to provide support to multiple
# architectures. (i.e. make docker-buildx IMG=myregistry/mypoperator:0.0.1). To use this option you need to:
# - be able to use docker buildx. More info: https://docs.docker.com/build/buildx/
# - have enabled BuildKit. More info: https://docs.docker.com/develop/develop-images/build_enhancements/
# - be able to push the image to your registry (i.e. if you do not set a valid value via IMG=<myregistry/image:<tag>> then the export will fail)
# To adequately provide solutions that are compatible with multiple platforms, you should consider using this option.
PLATFORMS ?= linux/arm64,linux/amd64,linux/s390x,linux/ppc64le
.PHONY: docker-buildx
docker-buildx: ## Build and push docker image for the manager for cross-platform support
	# copy existing Dockerfile and insert --platform=${BUILDPLATFORM} into Dockerfile.cross, and preserve the original Dockerfile
	sed -e '1 s/\(^FROM\)/FROM --platform=\$$\{BUILDPLATFORM\}/; t' -e ' 1,// s//FROM --platform=\$$\{BUILDPLATFORM\}/' Dockerfile > Dockerfile.cross
	- $(CONTAINER_TOOL) buildx create --name controlplane-builder
	$(CONTAINER_TOOL) buildx use controlplane-builder
	- $(CONTAINER_TOOL) buildx build --push --platform=$(PLATFORMS) $(if $(BASE_IMAGE),--build-arg BASE_IMAGE=$(BASE_IMAGE)) --tag ${IMG} -f Dockerfile.cross .
	- $(CONTAINER_TOOL) buildx rm controlplane-builder
	rm Dockerfile.cross

.PHONY: build-installer
build-installer: manifests generate kustomize ## Generate a consolidated YAML with CRDs and deployment.
	mkdir -p dist
	cd config/manager && "$(KUSTOMIZE)" edit set image controller=${IMG}
	"$(KUSTOMIZE)" build config/default > dist/install.yaml

##@ Deployment

ifndef ignore-not-found
  ignore-not-found = false
endif

.PHONY: install
install: manifests kustomize ## Install CRDs into the K8s cluster specified in ~/.kube/config.
	@out="$$( "$(KUSTOMIZE)" build config/crd 2>/dev/null || true )"; \
	if [ -n "$$out" ]; then echo "$$out" | "$(KUBECTL)" apply -f -; else echo "No CRDs to install; skipping."; fi

.PHONY: uninstall
uninstall: manifests kustomize ## Uninstall CRDs from the K8s cluster specified in ~/.kube/config. Call with ignore-not-found=true to ignore resource not found errors during deletion.
	@out="$$( "$(KUSTOMIZE)" build config/crd 2>/dev/null || true )"; \
	if [ -n "$$out" ]; then echo "$$out" | "$(KUBECTL)" delete --ignore-not-found=$(ignore-not-found) -f -; else echo "No CRDs to delete; skipping."; fi

.PHONY: deploy
deploy: manifests kustomize ## Deploy controller to the K8s cluster specified in ~/.kube/config.
	cd config/manager && "$(KUSTOMIZE)" edit set image controller=${IMG}
	"$(KUSTOMIZE)" build config/default | "$(KUBECTL)" apply -f -

.PHONY: undeploy
undeploy: kustomize ## Undeploy controller from the K8s cluster specified in ~/.kube/config. Call with ignore-not-found=true to ignore resource not found errors during deletion.
	"$(KUSTOMIZE)" build config/default | "$(KUBECTL)" delete --ignore-not-found=$(ignore-not-found) -f -

##@ Dependencies

## Location to install dependencies to
LOCALBIN ?= $(shell pwd)/bin
$(LOCALBIN):
	mkdir -p "$(LOCALBIN)"

## Tool Binaries
KUBECTL ?= kubectl
KIND ?= kind
KUSTOMIZE ?= $(LOCALBIN)/kustomize
YAMLFMT ?= $(LOCALBIN)/yamlfmt
CONTROLLER_GEN ?= $(LOCALBIN)/controller-gen
ENVTEST ?= $(LOCALBIN)/setup-envtest
GOLANGCI_LINT = $(LOCALBIN)/golangci-lint

## Tool Versions
KUSTOMIZE_VERSION ?= v5.8.1
YAMLFMT_VERSION ?= v0.17.2
CONTROLLER_TOOLS_VERSION ?= v0.22.0

#ENVTEST_VERSION is the controller-runtime version to use for setup-envtest, derived from go.mod
ENVTEST_VERSION ?= $(shell v='$(call gomodver,sigs.k8s.io/controller-runtime)'; \
  [ -n "$$v" ] || { echo "Set ENVTEST_VERSION manually (controller-runtime replace has no tag)" >&2; exit 1; }; \
  printf '%s\n' "$$v")

#ENVTEST_K8S_VERSION is the version of Kubernetes to use for setting up ENVTEST binaries (i.e. 1.31)
ENVTEST_K8S_VERSION ?= $(shell v='$(call gomodver,k8s.io/api)'; \
  [ -n "$$v" ] || { echo "Set ENVTEST_K8S_VERSION manually (k8s.io/api replace has no tag)" >&2; exit 1; }; \
  printf '%s\n' "$$v" | sed -E 's/^v?[0-9]+\.([0-9]+).*/1.\1/')

GOLANGCI_LINT_VERSION ?= v2.13.1
.PHONY: kustomize
kustomize: $(KUSTOMIZE) ## Download kustomize locally if necessary.
YAMLFMT_BIN := $(YAMLFMT)-$(YAMLFMT_VERSION)

.PHONY: yamlfmt
yamlfmt: $(YAMLFMT_BIN) ## Download yamlfmt locally if necessary.
$(YAMLFMT_BIN): $(LOCALBIN)
	$(call go-install-tool,$(YAMLFMT),github.com/google/yamlfmt/cmd/yamlfmt,$(YAMLFMT_VERSION))

$(KUSTOMIZE): $(LOCALBIN)
	$(call go-install-tool,$(KUSTOMIZE),sigs.k8s.io/kustomize/kustomize/v5,$(KUSTOMIZE_VERSION))

.PHONY: controller-gen
controller-gen: $(CONTROLLER_GEN) ## Download controller-gen locally if necessary.
$(CONTROLLER_GEN): $(LOCALBIN)
	$(call go-install-tool,$(CONTROLLER_GEN),sigs.k8s.io/controller-tools/cmd/controller-gen,$(CONTROLLER_TOOLS_VERSION))

.PHONY: setup-envtest
setup-envtest: envtest ## Download the binaries required for ENVTEST in the local bin directory.
	@echo "Setting up envtest binaries for Kubernetes version $(ENVTEST_K8S_VERSION)..."
	@"$(ENVTEST)" use $(ENVTEST_K8S_VERSION) --bin-dir "$(LOCALBIN)" -p path || { \
		echo "Error: Failed to set up envtest binaries for version $(ENVTEST_K8S_VERSION)."; \
		exit 1; \
	}

.PHONY: envtest
envtest: $(ENVTEST) ## Download setup-envtest locally if necessary.
$(ENVTEST): $(LOCALBIN)
	$(call go-install-tool,$(ENVTEST),sigs.k8s.io/controller-runtime/tools/setup-envtest,$(ENVTEST_VERSION))

.PHONY: golangci-lint
golangci-lint: $(GOLANGCI_LINT) ## Download golangci-lint locally if necessary.
$(GOLANGCI_LINT): $(LOCALBIN)
	$(call go-install-tool,$(GOLANGCI_LINT),github.com/golangci/golangci-lint/v2/cmd/golangci-lint,$(GOLANGCI_LINT_VERSION))
	@test -f .custom-gcl.yml && { \
		echo "Building custom golangci-lint with plugins..." && \
		$(GOLANGCI_LINT) custom --destination $(LOCALBIN) --name golangci-lint-custom && \
		mv -f $(LOCALBIN)/golangci-lint-custom $(GOLANGCI_LINT); \
	} || true

# go-install-tool will 'go install' any package with custom target and name of binary, if it doesn't exist
# $1 - target path with name of binary
# $2 - package url which can be installed
# $3 - specific version of package
define go-install-tool
@[ -f "$(1)-$(3)" ] && [ "$$(readlink -- "$(1)" 2>/dev/null)" = "$(1)-$(3)" ] || { \
set -e; \
package=$(2)@$(3) ;\
echo "Downloading $${package}" ;\
rm -f "$(1)" ;\
GOBIN="$(LOCALBIN)" go install $${package} ;\
mv "$(LOCALBIN)/$$(basename "$(1)")" "$(1)-$(3)" ;\
} ;\
ln -sf "$$(realpath "$(1)-$(3)")" "$(1)"
endef

define gomodver
$(shell go list -m -f '{{if .Replace}}{{.Replace.Version}}{{else}}{{.Version}}{{end}}' $(1) 2>/dev/null)
endef
