GOLANGCI_VERSION ?= v2.15.0

.PHONY: help tools check build lint fmt test test-race test-integration bench vuln

help: ## List the targets
	@grep -E '^[a-zA-Z_-]+:.*## ' $(MAKEFILE_LIST) | awk 'BEGIN {FS = ":.*## "} {printf "  %-18s %s\n", $$1, $$2}'

tools: ## Install the Go dev tools and the git hooks (install lefthook and gitleaks first, see CONTRIBUTING.md)
	go install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@$(GOLANGCI_VERSION)
	go install golang.org/x/vuln/cmd/govulncheck@latest
	go install golang.org/x/perf/cmd/benchstat@latest
	lefthook install

check: build lint test ## Build, lint and unit tests: must pass before every commit

build: ## Compile every package
	go build ./...

lint: ## Run golangci-lint (includes the architecture rules in depguard)
	golangci-lint run ./...

fmt: ## Format the code with gofumpt and goimports
	golangci-lint fmt ./...

test: ## Unit tests
	go test -short -count=1 ./...

test-race: ## Unit tests with the race detector
	go test -race -count=1 ./...

test-integration: ## Integration tests (Postgres, S3, MQTT through testcontainers; needs Docker)
	go test -race -tags=integration -count=1 ./...

bench: ## Benchmarks, 6 runs each, saved to bench.txt for benchstat
	go test -run='^$$' -bench=. -benchmem -count=6 ./... | tee bench.txt

vuln: ## Check dependencies for known vulnerabilities
	govulncheck ./...
