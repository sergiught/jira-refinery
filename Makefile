# Credentials are never stored here. Run "dist/refinery auth login" once to save
# them in the system keyring, or export them (env vars override the keyring):
#   JIRA_EMAIL     Atlassian account email
#   JIRA_API_TOKEN API token; falls back to JIRA_TOKEN
# DIR is the code folder Claude may read (default: this repo). PORT 0 = random.

BINARY_NAME := refinery
BUILD_DIR := $(CURDIR)/dist
GO_BIN := $(shell go env GOPATH)/bin

BUILD_INFO_PKG := github.com/sergiught/jira-refinery/internal/build
GO_LINKER_FLAGS := -X '$(BUILD_INFO_PKG).Commit=$(shell git rev-parse --short HEAD)' -X '$(BUILD_INFO_PKG).Date=$(shell date -u +%Y-%m-%dT%H:%M:%SZ)'

DIR ?= $(CURDIR)
PORT ?= 0

GOLANGCI_LINT_VERSION := v2.15.0
GOVULNCHECK_VERSION := v1.9.0
GOFUMPT_VERSION := v0.12.0
GITLEAKS_VERSION := v8.30.1
GORELEASER_VERSION := v2.20.0

# Tools install to a versioned path so a stale global binary is never reused.
GOLANGCI_LINT := $(GO_BIN)/golangci-lint-$(GOLANGCI_LINT_VERSION)
GOVULNCHECK := $(GO_BIN)/govulncheck-$(GOVULNCHECK_VERSION)
GOFUMPT := $(GO_BIN)/gofumpt-$(GOFUMPT_VERSION)
GITLEAKS := $(GO_BIN)/gitleaks-$(GITLEAKS_VERSION)

.DEFAULT_GOAL := help

# $(call install-tool,<target path>,<module>,<version>)
define install-tool
	@echo "Installing $(2)@$(3)..."
	@mkdir -p "$(GO_BIN)" && tmp=$$(mktemp -d "$(GO_BIN)/.tmp.XXXXXX") && trap 'rm -rf "$$tmp"' EXIT && GOBIN="$$tmp" go install $(2)@$(3) && mv "$$tmp"/* $(1)
endef

$(GOLANGCI_LINT):
	$(call install-tool,$@,github.com/golangci/golangci-lint/v2/cmd/golangci-lint,$(GOLANGCI_LINT_VERSION))

$(GOVULNCHECK):
	$(call install-tool,$@,golang.org/x/vuln/cmd/govulncheck,$(GOVULNCHECK_VERSION))

$(GOFUMPT):
	$(call install-tool,$@,mvdan.cc/gofumpt,$(GOFUMPT_VERSION))

$(GITLEAKS):
	$(call install-tool,$@,github.com/zricethezav/gitleaks/v8,$(GITLEAKS_VERSION))

.PHONY: help build run test lint format audit secrets clean check format-check tools cover install release-snapshot dev

help: ## Show this help
	@grep -E '^[a-zA-Z_-]+:.*?## .*$$' $(MAKEFILE_LIST) | awk 'BEGIN {FS = ":.*?## "}; {printf "\033[36m%-12s\033[0m %s\n", $$1, $$2}'

build: ## Build the refinery binary into dist/
	go build -ldflags "$(GO_LINKER_FLAGS)" -o $(BUILD_DIR)/$(BINARY_NAME) ./cmd/refinery

run: build ## Build and run (DIR=<code folder> PORT=<port>)
	cd "$(DIR)" && JIRA_API_TOKEN="$${JIRA_API_TOKEN:-$$JIRA_TOKEN}" "$(BUILD_DIR)/$(BINARY_NAME)" --port $(PORT)

test: ## Run tests with the race detector
	go test -race ./...

lint: $(GOLANGCI_LINT) ## Run golangci-lint
	$(GOLANGCI_LINT) run -v ./...

format: $(GOFUMPT) ## Format code with gofumpt
	$(GOFUMPT) -l -w .

audit: $(GOVULNCHECK) ## Scan dependencies for known vulnerabilities
	$(GOVULNCHECK) ./...

secrets: $(GITLEAKS) ## Scan the git history for secrets
	$(GITLEAKS) git --redact -v .

clean: ## Remove build output
	rm -rf $(BUILD_DIR)

check: format-check lint test audit secrets ## Run every local quality gate

format-check: $(GOFUMPT) ## Fail if any file needs gofumpt formatting
	@out=$$($(GOFUMPT) -l .) || exit 1; if [ -n "$$out" ]; then printf '%s\n' "$$out" >&2; exit 1; fi

tools: $(GOLANGCI_LINT) $(GOVULNCHECK) $(GOFUMPT) $(GITLEAKS) ## Install the pinned dev tools

cover: ## Run tests with coverage and print the total
	mkdir -p $(BUILD_DIR) && go test -race -coverprofile=$(BUILD_DIR)/cover.out ./... && go tool cover -func=$(BUILD_DIR)/cover.out | tail -1

install: ## Install refinery into GOPATH/bin
	go install -ldflags "$(GO_LINKER_FLAGS)" ./cmd/refinery

release-snapshot: ## Build a local goreleaser snapshot (no publish/sign/sbom)
	go run github.com/goreleaser/goreleaser/v2@$(GORELEASER_VERSION) release --snapshot --clean --skip=publish,sign,sbom

dev: build ## Run against a fake Jira and fake Claude (PORT=<port>)
	scripts/dev.sh $(PORT)
