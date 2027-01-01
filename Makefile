# Developer entry points; CI runs the same targets. `make help` lists them.

.DEFAULT_GOAL := help

GOLANGCI_LINT         ?= golangci-lint
GOLANGCI_LINT_VERSION := v2.15.0
GOVULNCHECK_VERSION   := v1.9.0
ACTIONLINT_VERSION    := v1.7.12

.PHONY: help build test cover e2e record lint lint-tools lint-workflows check-sample vuln clean

help: ## Show this help
	@awk 'BEGIN {FS = ":.*## "} /^[a-zA-Z0-9_-]+:.*## / {printf "  %-15s %s\n", $$1, $$2}' $(MAKEFILE_LIST)

build: ## Build bin/angelia-agent (CGO disabled)
	CGO_ENABLED=0 go build -trimpath -o bin/angelia-agent ./cmd/angelia-agent

test: ## Run unit tests with the race detector
	go test -race ./...

cover: ## Unit tests with the race detector and the 80% coverage gate on internal/
	go test -race -coverpkg=./internal/... -coverprofile=coverage.out ./...
	scripts/coverage-gate.sh coverage.out 80

# Downloads the angelia release once, then waits about five minutes for a
# release event (the shortest watch interval).
e2e: ## Run the end-to-end test against a real angelia
	go test -race -tags e2e -count=1 -timeout 15m ./e2e/

record: ## Replace the transcripts that can be recorded (needs ANTHROPIC_API_KEY, costs money)
	go test -tags live -count=1 -run TestLive ./internal/claude/ -record

# A go1.26 build cannot lint go1.27 code, so build with this module's toolchain.
lint-tools: ## Install the pinned golangci-lint version into GOBIN
	GOTOOLCHAIN=$$(go env GOVERSION) go install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@$(GOLANGCI_LINT_VERSION)

lint: ## Run golangci-lint and the gofumpt format check
	$(GOLANGCI_LINT) run
	$(GOLANGCI_LINT) fmt --diff

# go run checks the module against the Go checksum database.
lint-workflows: ## Lint the GitHub workflows with actionlint
	GOTOOLCHAIN=$$(go env GOVERSION) go run github.com/rhysd/actionlint/cmd/actionlint@$(ACTIONLINT_VERSION)

check-sample: ## Check sample/ with the Angelia version it pins (needs docker and jq)
	scripts/check-sample.sh

vuln: ## Check for known vulnerabilities (needs access to vuln.go.dev)
	GOTOOLCHAIN=$$(go env GOVERSION) go run golang.org/x/vuln/cmd/govulncheck@$(GOVULNCHECK_VERSION) ./...

clean: ## Remove build output
	rm -rf bin coverage.out
