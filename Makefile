IMG ?= preview-env-operator:dev
CHART ?= charts/preview-env-operator

# Packages controller-gen reads. Listed one by one: a "./..." pattern trips
# over directories that hold no Go files.
API_PATHS ?= ./api/v1alpha1
RBAC_PATHS ?= ./internal/controller;./internal/secretsync

.PHONY: all
all: build

##@ Development

.PHONY: manifests
manifests: controller-gen ## Generate the CRD and the manager ClusterRole into config/ and copy them into the Helm chart.
	$(CONTROLLER_GEN) crd paths="$(API_PATHS)" output:crd:artifacts:config=config/crd/bases
	$(CONTROLLER_GEN) rbac:roleName=manager-role paths="$(RBAC_PATHS)" output:rbac:artifacts:config=config/rbac
	cp config/crd/bases/*.yaml $(CHART)/crds/
	cp config/rbac/role.yaml $(CHART)/files/manager-role.yaml

.PHONY: generate
generate: controller-gen ## Generate DeepCopy methods for the API types.
	$(CONTROLLER_GEN) object:headerFile="hack/boilerplate.go.txt" paths="$(API_PATHS)"

.PHONY: fmt
fmt: ## Run go fmt.
	go fmt ./...

.PHONY: vet
vet: ## Run go vet.
	go vet ./...

.PHONY: test
test: manifests generate fmt vet setup-envtest ## Run unit tests and the envtest suite.
	KUBEBUILDER_ASSETS="$(shell $(ENVTEST) use $(ENVTEST_K8S_VERSION) --bin-dir $(LOCALBIN) -p path)" go test ./... -coverprofile cover.out

.PHONY: test-e2e
test-e2e: ## Deploy to a throwaway kind cluster and curl a preview URL.
	bash hack/e2e/run.sh

##@ Build

.PHONY: build
build: generate fmt vet ## Build the manager binary.
	go build -o bin/manager ./cmd

.PHONY: run
run: generate fmt vet ## Run the manager against the cluster in your current kubeconfig.
	go run ./cmd

.PHONY: install
install: manifests ## Install the CRDs into the cluster in your current kubeconfig.
	kubectl apply -k config/crd

.PHONY: uninstall
uninstall: manifests ## Remove the CRDs from the cluster in your current kubeconfig.
	kubectl delete -k config/crd --ignore-not-found

.PHONY: docker-build
docker-build: ## Build the manager image.
	docker build -t $(IMG) .

##@ Deployment

.PHONY: helm-lint
helm-lint: manifests ## Lint the Helm chart and render it with default values.
	helm lint $(CHART)
	helm template preview-env-operator $(CHART) > /dev/null

.PHONY: helm-install
helm-install: manifests ## Install or upgrade the operator with Helm in the current cluster.
	helm upgrade --install preview-env-operator $(CHART) --namespace preview-env-operator-system --create-namespace

.PHONY: deploy
deploy: manifests ## Deploy the CRD, RBAC and operator to the current cluster.
	kubectl apply -k config/default

.PHONY: undeploy
undeploy: ## Remove everything `make deploy` created.
	kubectl delete -k config/default --ignore-not-found

##@ Tools

LOCALBIN ?= $(shell pwd)/bin
$(LOCALBIN):
	mkdir -p $(LOCALBIN)

CONTROLLER_GEN ?= $(LOCALBIN)/controller-gen
CONTROLLER_TOOLS_VERSION ?= v0.23.0

.PHONY: controller-gen
controller-gen: $(CONTROLLER_GEN) ## Install controller-gen into ./bin.
$(CONTROLLER_GEN): | $(LOCALBIN)
	GOBIN=$(LOCALBIN) go install sigs.k8s.io/controller-tools/cmd/controller-gen@$(CONTROLLER_TOOLS_VERSION)

ENVTEST ?= $(LOCALBIN)/setup-envtest
ENVTEST_VERSION ?= release-0.25
# Kubernetes version of the kube-apiserver and etcd binaries envtest runs.
ENVTEST_K8S_VERSION ?= 1.37.0

.PHONY: setup-envtest
setup-envtest: $(ENVTEST) ## Install setup-envtest into ./bin.
$(ENVTEST): | $(LOCALBIN)
	GOBIN=$(LOCALBIN) go install sigs.k8s.io/controller-runtime/tools/setup-envtest@$(ENVTEST_VERSION)

.PHONY: help
help: ## Show this help.
	@awk 'BEGIN {FS = ":.*##"} /^[a-zA-Z_-]+:.*?##/ { printf "  %-15s %s\n", $$1, $$2 } /^##@/ { printf "\n%s\n", substr($$0, 5) }' $(MAKEFILE_LIST)
