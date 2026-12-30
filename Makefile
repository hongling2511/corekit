# Unified build entry for corekit. CI runs these same targets.

# Pinned tool versions; CI and local runs install exactly these into ./bin.
GOLANGCI_LINT_VERSION := v2.15.0
GOVULNCHECK_VERSION   := v1.10.0
BUF_VERSION           := v1.75.0
# protoc-gen-go stays at the google.golang.org/protobuf version in go.mod,
# the runtime its generated code needs.
PROTOC_GEN_GO_VERSION      := v1.36.12
PROTOC_GEN_GO_GRPC_VERSION := v1.6.2
SWAG_VERSION               := v1.16.6
OAPI_CODEGEN_VERSION       := v2.9.0
SQLC_VERSION               := v1.31.1

BIN                := $(CURDIR)/bin
GOLANGCI_LINT      := $(BIN)/golangci-lint-$(GOLANGCI_LINT_VERSION)/golangci-lint
GOVULNCHECK        := $(BIN)/govulncheck-$(GOVULNCHECK_VERSION)/govulncheck
BUF                := $(BIN)/buf-$(BUF_VERSION)/buf
PROTOC_GEN_GO      := $(BIN)/protoc-gen-go-$(PROTOC_GEN_GO_VERSION)/protoc-gen-go
PROTOC_GEN_GO_GRPC := $(BIN)/protoc-gen-go-grpc-$(PROTOC_GEN_GO_GRPC_VERSION)/protoc-gen-go-grpc
SWAG               := $(BIN)/swag-$(SWAG_VERSION)/swag
OAPI_CODEGEN       := $(BIN)/oapi-codegen-$(OAPI_CODEGEN_VERSION)/oapi-codegen
SQLC               := $(BIN)/sqlc-$(SQLC_VERSION)/sqlc

# The git ref buf breaking compares the proto files with; CI fetches it.
BUF_BREAKING_AGAINST ?= origin/main
# The proto module (buf.yaml).
PROTO_DIR := cmd/sample/proto

.PHONY: build test lint gen run docker tools

build:
	go build ./...

# An explicit per-package timeout, Go's default of 10m written out: a
# backstop, not a budget. A test package keeps well under it by sharing
# its servers (testkit.Shared) and running its tests in parallel.
test:
	go test -race -timeout 10m ./...

# golangci-lint runs the linters (including depguard layering rules) and the
# gofumpt formatter check; govulncheck scans for known vulnerabilities; buf
# lints the proto files and checks them for breaking changes against
# BUF_BREAKING_AGAINST, which must exist. Where that ref has no proto files
# yet there is nothing to break, and the check says so and passes.
lint: $(GOLANGCI_LINT) $(GOVULNCHECK) $(BUF)
	$(GOLANGCI_LINT) run ./...
	$(GOVULNCHECK) ./...
	$(BUF) lint
	@git rev-parse --verify --quiet '$(BUF_BREAKING_AGAINST)^{commit}' >/dev/null || \
		{ echo "buf breaking: git ref $(BUF_BREAKING_AGAINST) not found; fetch it or set BUF_BREAKING_AGAINST" >&2; exit 1; }
	@if git ls-tree -r --name-only '$(BUF_BREAKING_AGAINST)' -- $(PROTO_DIR) | grep -q '\.proto$$'; then \
		echo "$(BUF) breaking --against '.git#ref=$(BUF_BREAKING_AGAINST)'"; \
		$(BUF) breaking --against '.git#ref=$(BUF_BREAKING_AGAINST)'; \
	else \
		echo "buf breaking: $(BUF_BREAKING_AGAINST) has no proto files under $(PROTO_DIR); nothing to compare"; \
	fi

# buf generates the gRPC code with the pinned plugins, gen-openapi.sh the
# OpenAPI document and the SDK, sqlc the database queries (cmd/sample/sqlc.yaml),
# then go generate regenerates the rest. CI checks the result matches what is committed.
gen: $(BUF) $(PROTOC_GEN_GO) $(PROTOC_GEN_GO_GRPC) $(SWAG) $(OAPI_CODEGEN) $(SQLC)
	PATH="$(dir $(PROTOC_GEN_GO)):$(dir $(PROTOC_GEN_GO_GRPC)):$$PATH" $(BUF) generate --clean
	SWAG=$(SWAG) OAPI_CODEGEN=$(OAPI_CODEGEN) scripts/gen-openapi.sh
	rm -rf cmd/sample/internal/mysqldb cmd/sample/internal/pgdb # sqlc leaves the code of a deleted file
	cd cmd/sample && $(SQLC) generate
	go generate ./...

# Runs the sample service (its HTTP API on http.addr, default :8080, and its
# management port on admin.addr, default :8081; set SAMPLE_GRPC_ADDR, such as
# :9090, to serve gRPC too) until SIGINT or SIGTERM. Set
# SAMPLE_DB_DSN to a MySQL database migrated with `go run ./cmd/sample migrate`
# (for PostgreSQL, also set SAMPLE_DB_DRIVER=postgres); with the auth middleware
# enabled, also SAMPLE_AUTH_JWT_KEY, a token signing key of at least 32 bytes.
run:
	go run ./cmd/sample serve

# No image yet; the Dockerfile arrives in a later stage.
docker:
	@echo "docker: no image to build yet"

tools: $(GOLANGCI_LINT) $(GOVULNCHECK) $(BUF) $(PROTOC_GEN_GO) $(PROTOC_GEN_GO_GRPC) $(SWAG) $(OAPI_CODEGEN) $(SQLC)

$(GOLANGCI_LINT):
	GOBIN=$(dir $@) go install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@$(GOLANGCI_LINT_VERSION)

$(GOVULNCHECK):
	GOBIN=$(dir $@) go install golang.org/x/vuln/cmd/govulncheck@$(GOVULNCHECK_VERSION)

$(BUF):
	GOBIN=$(dir $@) go install github.com/bufbuild/buf/cmd/buf@$(BUF_VERSION)

$(PROTOC_GEN_GO):
	GOBIN=$(dir $@) go install google.golang.org/protobuf/cmd/protoc-gen-go@$(PROTOC_GEN_GO_VERSION)

$(PROTOC_GEN_GO_GRPC):
	GOBIN=$(dir $@) go install google.golang.org/grpc/cmd/protoc-gen-go-grpc@$(PROTOC_GEN_GO_GRPC_VERSION)

$(SWAG):
	GOBIN=$(dir $@) go install github.com/swaggo/swag/cmd/swag@$(SWAG_VERSION)

$(OAPI_CODEGEN):
	GOBIN=$(dir $@) go install github.com/oapi-codegen/oapi-codegen/v2/cmd/oapi-codegen@$(OAPI_CODEGEN_VERSION)

$(SQLC):
	GOBIN=$(dir $@) go install github.com/sqlc-dev/sqlc/cmd/sqlc@$(SQLC_VERSION)
