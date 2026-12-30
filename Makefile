# Norman — Build & Code Generation
#
# Targets:
#   help      Show this help message
#   generate  Generate protocol types + server handlers and client library from api-spec.yaml
#   build     Compile all packages (binaries in dist/); run `make generate` manually first to update generated code
#   lint      Run golangci-lint on all packages (includes generated .gen.go)
#   test      Run all unit tests with coverage report
#   test-race Run all unit tests with race detector
#   test-short Run short tests only (skip slow/integration)
#   clean     Remove generated files and binaries in dist/

.PHONY: help generate build lint rebuild test test-race test-short test-integration clean generate-docs generate-docs-html completion verify

CODEGEN := ~/go/bin/oapi-codegen
DIST    := dist

# Build-time version injection via ldflags.
GIT_VERSION := $(shell git describe --tags --always --dirty 2>/dev/null || echo "unknown")
BUILD_DATE  := $(shell date -u +%Y-%m-%dT%H:%M:%SZ)
VERSION_FLAGS := -ldflags "-X github.com/norman/norman/pkg/version.Version=$(GIT_VERSION) -X github.com/norman/norman/pkg/version.Date=$(BUILD_DATE)"

help:
	@echo "Norman Build System"
	@echo ""
	@echo "Targets:"
	@echo "  help        - Show this help message"
	@echo "  generate    - Generate protocol types + server handlers and client library from api-spec.yaml"
	@echo "  lint        - Run golangci-lint on all packages (includes generated .gen.go)"
	@echo "  build       - Run generate + lint + compile all packages (binaries in $(DIST)/)"
	@echo "  rebuild     - Clean + regenerate + build (safe sequential rebuild)"
	@echo "  verify      - Run full CI pipeline: generate → lint → build → unit tests + integration tests"
	@echo "  test        - Run all unit tests with coverage report"
	@echo "  test-race   - Run all unit tests with race detector"
	@echo "  test-short    - Run short tests only (skip slow/integration)"
	@echo "  test-integration - Build binaries and run integration tests (client-server communication)"
	@echo "  generate-docs   - Generate API reference HTML from api-spec.yaml"
	@echo "  generate-docs-html - Convert all docs/*.md to styled HTML (Material Design)"

generate:
	@mkdir -p pkg/protocol
	@echo "Generating protocol types + server handlers and client library..."
	$(CODEGEN) -config oapi-codegen-server.yaml api-spec.yaml
	$(CODEGEN) -config oapi-codegen-client.yaml api-spec.yaml
	@echo "Regenerated code; compiling..."

lint:
	@echo "Linting (includes generated .gen.go files)..."
	golangci-lint run ./...

build: lint
	go mod tidy
	mkdir -p $(DIST)
	go build $(VERSION_FLAGS) -o $(DIST)/norman ./cmd/norman
	go build $(VERSION_FLAGS) -o $(DIST)/norman-server ./cmd/norman-server
	go build $(VERSION_FLAGS) -o $(DIST)/roger ./cmd/roger

rebuild:
	@$(MAKE) clean
	@$(MAKE) build

test:
	@echo "Running all tests with coverage..."
	go test -count=1 -coverpkg=./... ./... -coverprofile=/tmp/_coverage.out
	@echo ""
	@grep -v '\.gen\.go' /tmp/_coverage.out > /tmp/_coverage_filtered.out || true
	@go tool cover -func=/tmp/_coverage_filtered.out | tail -n +2 | awk '{printf "  %-40s %s\n", $$1, $$3}'
	@rm -f /tmp/_coverage.out /tmp/_coverage_filtered.out

test-race:
	@echo "Running all tests with race detector..."
	go test -race -count=1 ./...

coverage:
	@echo "Running tests with race detection and coverage..."
	go test -race -count=1 -coverprofile=coverage.out ./...

badge:
	@echo "Generating coverage badge..."
	go run ./cmd/badge-gen -input coverage.out -output docs/coverage-badge.svg

test-short:
	go test -short ./...

test-integration: build
	@echo "Running integration tests (client-server communication)..."
	go test -v -count=1 ./cmd/norman/...

clean:
	rm -rf $(DIST)
	rm -f docs/*.html

generate-docs:
	@echo "Generating API reference HTML via Scalar..."
	go run ./cmd/docs-gen/ -spec api-spec.yaml -out docs/api-reference.html --title "Norman API Reference" --css ":root{--bg-color:#000000;--color-gold:#D4AF37;--color-red:#A52A2A;--color-silver:#E5E5E5;--color-charcoal:#1C1C1C}"

generate-docs-html: generate-docs
	@echo "Converting markdown files to HTML..."
	go run ./cmd/md2html/ --out docs/ $(shell find docs -name '*.md' | sort)

# Shell completion scripts for Bash, Zsh, and Fish.
# Usage: make completion bash|zsh|fish > /etc/bash_completion.d/norman
completion:
	@echo "Generating shell completion scripts..."
	@go build $(VERSION_FLAGS) -o $(DIST)/norman ./cmd/norman
	@go build $(VERSION_FLAGS) -o $(DIST)/roger ./cmd/roger
	@go build $(VERSION_FLAGS) -o $(DIST)/norman-server ./cmd/norman-server
	@echo "  Bash completions:"
	@$(DIST)/norman completion bash > $(DIST)/_norman.bash
	@$(DIST)/roger completion bash > $(DIST)/_roger.bash
	@$(DIST)/norman-server completion bash > $(DIST)/_norman-server.bash
	@echo "  Zsh completions:"
	@$(DIST)/norman completion zsh > $(DIST)/_norman.zsh
	@$(DIST)/roger completion zsh > $(DIST)/_roger.zsh
	@$(DIST)/norman-server completion zsh > $(DIST)/_norman-server.zsh
	@echo "  Fish completions:"
	@$(DIST)/norman completion fish > $(DIST)/_norman.fish
	@$(DIST)/roger completion fish > $(DIST)/_roger.fish
	@$(DIST)/norman-server completion fish > $(DIST)/_norman-server.fish
	@echo ""
	@echo "Completion scripts written to $(DIST)/"
	@echo ""
	@echo "Install Bash:  source $(DIST)/_norman.bash"
	@echo "Install Zsh:   source $(DIST)/_norman.zsh"
	@echo "Install Fish:  source $(DIST)/_norman.fish"

# Verify runs all CI steps in a single command.
verify:
	@echo "Running full CI pipeline: generate → lint → build → unit tests + integration tests"
	@$(MAKE) generate
	@echo ""
	@golangci-lint run ./...
	@echo ""
	@$(MAKE) build
	@echo ""
	@$(MAKE) test-short
	@echo ""
	@$(MAKE) test
	@echo ""
	@$(MAKE) test-race
	@echo ""
	@$(MAKE) test-integration
