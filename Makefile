# Unified build entry for corekit. CI runs these same targets.

# Pinned tool versions; CI and local runs install exactly these into ./bin.
GOLANGCI_LINT_VERSION := v2.15.0
GOVULNCHECK_VERSION   := v1.10.0

BIN           := $(CURDIR)/bin
GOLANGCI_LINT := $(BIN)/golangci-lint-$(GOLANGCI_LINT_VERSION)/golangci-lint
GOVULNCHECK   := $(BIN)/govulncheck-$(GOVULNCHECK_VERSION)/govulncheck

.PHONY: build test lint gen run docker tools

build:
	go build ./...

# An explicit per-package timeout, Go's default of 10m written out: a
# backstop, not a budget. A test package keeps well under it by sharing
# its servers (testkit.Shared) and running its tests in parallel.
test:
	go test -race -timeout 10m ./...

# golangci-lint runs the linters (including depguard layering rules) and the
# gofumpt formatter check; govulncheck scans for known vulnerabilities.
lint: $(GOLANGCI_LINT) $(GOVULNCHECK)
	$(GOLANGCI_LINT) run ./...
	$(GOVULNCHECK) ./...

gen:
	go generate ./...

# Runs the sample service (its HTTP API on http.addr, default :8080, and its
# management port on admin.addr, default :8081) until SIGINT or SIGTERM. Set
# SAMPLE_DB_DSN to a MySQL database migrated with `go run ./cmd/sample migrate`
# (for PostgreSQL, also set SAMPLE_DB_DRIVER=postgres); with the auth middleware
# enabled, also SAMPLE_AUTH_JWT_KEY, a token signing key of at least 32 bytes.
run:
	go run ./cmd/sample serve

# No image yet; the Dockerfile arrives in a later stage.
docker:
	@echo "docker: no image to build yet"

tools: $(GOLANGCI_LINT) $(GOVULNCHECK)

$(GOLANGCI_LINT):
	GOBIN=$(dir $@) go install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@$(GOLANGCI_LINT_VERSION)

$(GOVULNCHECK):
	GOBIN=$(dir $@) go install golang.org/x/vuln/cmd/govulncheck@$(GOVULNCHECK_VERSION)
