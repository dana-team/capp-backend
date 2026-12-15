##@ General

.PHONY: help
help: ## Display this help message
	@awk 'BEGIN {FS = ":.*##"; printf "\nUsage:\n  make \033[36m<target>\033[0m\n"} /^[a-zA-Z_0-9-]+:.*?##/ { printf "  \033[36m%-20s\033[0m %s\n", $$1, $$2 } /^##@/ { printf "\n\033[1m%s\033[0m\n", substr($$0, 5) } ' $(MAKEFILE_LIST)

##@ Development

LOCALBIN ?= $(shell pwd)/bin
$(LOCALBIN):
	mkdir -p $(LOCALBIN)

GOLANGCI_LINT_VERSION ?= v2.14.0
GOLANGCI_LINT = $(LOCALBIN)/golangci-lint-$(GOLANGCI_LINT_VERSION)

.PHONY: golangci-lint
golangci-lint: $(GOLANGCI_LINT) ## Download golangci-lint locally if necessary.
$(GOLANGCI_LINT): | $(LOCALBIN)
	curl -sSfL https://golangci-lint.run/install.sh | sh -s -- -b $(LOCALBIN) $(GOLANGCI_LINT_VERSION)
	@mv $(LOCALBIN)/golangci-lint $(GOLANGCI_LINT)

.PHONY: fmt
fmt: ## Format all Go source files
	gofmt -w .

.PHONY: vet
vet: ## Run go vet against code
	go vet ./...

.PHONY: lint
lint: golangci-lint ## Run golangci-lint
	$(GOLANGCI_LINT) run ./...

.PHONY: tidy
tidy: ## Tidy go module dependencies
	go mod tidy

##@ Build

# SCALAR_VERSION pins the embedded Scalar bundle to a reviewed @scalar/api-reference
# release. Bump it deliberately (in its own PR) rather than re-running fetch-ui against
# an unpinned "latest" URL, which would otherwise ship whatever third-party build is
# newest on jsDelivr at download time, unreviewed.
SCALAR_VERSION := 1.78.0

.PHONY: fetch-ui
fetch-ui: ## Download the Scalar API reference JS bundle for disconnected (air-gapped) deployments
	@mkdir -p internal/server/ui
	@echo "Downloading Scalar API reference bundle v$(SCALAR_VERSION)..."
	curl -fsSL \
	  "https://cdn.jsdelivr.net/npm/@scalar/api-reference@$(SCALAR_VERSION)" \
	  -o internal/server/ui/scalar.min.js
	@echo "Saved to internal/server/ui/scalar.min.js ($(shell wc -c < internal/server/ui/scalar.min.js) bytes)"

# Build tags for the server binary. They drop two dependencies it never uses and
# make it about 6 MB (8%) smaller. Keep them in sync with deploy/Dockerfile and
# the server builds in .github/workflows/test.yaml and release.yaml.
#   nomsgpack   - gin's MessagePack codec (github.com/ugorji/go/codec)
#   grpcnotrace - golang.org/x/net/trace, imported by grpc (a transitive
#                 dependency), which registers /debug/requests and
#                 /debug/events on http.DefaultServeMux
SERVER_GO_TAGS ?= nomsgpack,grpcnotrace

.PHONY: build
build: fmt vet ## Build the server binary
	go build -tags=$(SERVER_GO_TAGS) -o bin/server ./cmd/server/...

.PHONY: build-cli
build-cli: fmt vet ## Build the cappctl CLI binary
	go build -o bin/cappctl ./cmd/cappctl/...

.PHONY: build-capp-mcp
build-capp-mcp: fmt vet ## Build the capp-mcp binary
	go build -o bin/capp-mcp ./cmd/mcp/...

.PHONY: run
run: fmt vet ## Run the server locally using the default config file
	go run -tags=$(SERVER_GO_TAGS) ./cmd/server/... --config=config/config.yaml

.PHONY: build-plugin
build-plugin: ## Write the RCS Claude plugin zip for PUBLIC_URL (capp-mcp's external URL) to dist/rcs-plugin.zip
	@test -n "$(PUBLIC_URL)" || (echo "usage: make build-plugin PUBLIC_URL=https://capp-mcp.example.com" && exit 1)
	@mkdir -p dist
	go run ./cmd/mcp/... --write-plugin=dist/rcs-plugin.zip --public-url=$(PUBLIC_URL)

.PHONY: run-capp-mcp
run-capp-mcp: fmt vet ## Run capp-mcp locally against a local capp-backend on :8080
	go run ./cmd/mcp/... --backend-url=http://localhost:8080

##@ Test

.PHONY: test
test: ## Run all unit tests with race detection
	go test -v -race ./...

.PHONY: test-cover
test-cover: ## Run tests and generate an HTML coverage report
	go test -race -coverprofile=coverage.out ./...
	go tool cover -html=coverage.out -o coverage.html
	@echo "Coverage report written to coverage.html"

##@ Docker

.PHONY: docker-build
docker-build: ## Build the Docker image
	docker build -t ghcr.io/dana-team/capp-backend:latest -f deploy/Dockerfile .

.PHONY: docker-push
docker-push: ## Push the Docker image to the registry
	docker push ghcr.io/dana-team/capp-backend:latest

.PHONY: docker-build-cli
docker-build-cli: ## Build the cappctl Docker image (requires cappctl-linux-amd64 binary in repo root)
	docker build -t ghcr.io/dana-team/cappctl:latest -f deploy/Dockerfile.cappctl .

.PHONY: docker-build-capp-mcp
docker-build-capp-mcp: ## Build the capp-mcp Docker image
	docker build -t ghcr.io/dana-team/capp-mcp:latest -f deploy/Dockerfile.capp-mcp .

##@ Deployment

.PHONY: deploy
deploy: ## Apply Kubernetes manifests to the current cluster
	kubectl apply -f deploy/
