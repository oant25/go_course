include .env.example
-include .env
export

OPENAPI_SPEC   := contracts/openapi/trip-service.openapi.yaml
MIGRATIONS_DIR := migrations
GOOSE          := go tool goose -dir $(MIGRATIONS_DIR) postgres "$$DATABASE_URL"
PROTOC         ?= protoc
PUSH_GO_PACKAGE := github.com/oant25/go_course/internal/generated/push/v1

.PHONY: generate generate-openapi generate-proto generate-mocks migrate migrate-down migrate-reset migrate-status run build tidy

generate: generate-openapi generate-proto generate-mocks

generate-mocks:
	go generate ./internal/usecase/... ./internal/worker/... ./internal/infra/postgres/transaction/... ./internal/infra/telemetry/... ./internal/infra/kafka/... ./internal/http/... ./internal/grpc/... ./internal/consumer/... ./internal/producer/...

generate-proto:
	@set -eu; plugins=$$(mktemp -d); trap 'rm -rf "$$plugins"' EXIT HUP INT TERM; \
	go build -o "$$plugins/protoc-gen-go" google.golang.org/protobuf/cmd/protoc-gen-go; \
	go build -o "$$plugins/protoc-gen-go-grpc" google.golang.org/grpc/cmd/protoc-gen-go-grpc; \
	PATH="$$plugins:$$PATH" $(PROTOC) -I contracts/proto \
		--go_out=internal/generated --go_opt=paths=source_relative \
		--go_opt=Mpush/v1/push.proto=$(PUSH_GO_PACKAGE) \
		--go-grpc_out=internal/generated --go-grpc_opt=paths=source_relative \
		--go-grpc_opt=Mpush/v1/push.proto=$(PUSH_GO_PACKAGE) \
		contracts/proto/trip/v1/trip_service.proto contracts/proto/push/v1/push.proto

generate-openapi:
	go tool oapi-codegen -config openapi.yaml $(OPENAPI_SPEC)

migrate:
	@$(GOOSE) up

migrate-down:
	@$(GOOSE) down

migrate-reset:
	@$(GOOSE) reset

migrate-status:
	@$(GOOSE) status

run:
	go run ./cmd/trip-service

build:
	go build -o bin/trip-service ./cmd/trip-service

tidy:
	go mod tidy

GOLANGCI_LINT ?= golangci-lint
COVERAGE_DIR := .coverage

.PHONY: test test-unit test-integration lint fmt
test:
	$(MAKE) test-unit
	$(MAKE) test-integration

test-unit:
	mkdir -p $(COVERAGE_DIR)
	go test -race -count=2 -covermode=atomic -coverprofile=$(COVERAGE_DIR)/unit.out ./...
	go tool cover -func=$(COVERAGE_DIR)/unit.out

test-integration:
	@test -n "$${DATABASE_URL:-}" || { echo 'Для интеграционных тестов требуется DATABASE_URL' >&2; exit 1; }
	@test -n "$${BROKER_BROKERS:-}" || { echo 'Для интеграционных тестов требуется BROKER_BROKERS' >&2; exit 1; }
	go test -race -count=2 -tags=integration ./internal/repository/... ./internal/gateway/...

lint:
	$(GOLANGCI_LINT) run
	@set -eu; diff_file=$$(mktemp); trap 'rm -f "$$diff_file"' EXIT HUP INT TERM; \
	$(GOLANGCI_LINT) fmt --diff > "$$diff_file"; \
	cat "$$diff_file"; \
	if test -s "$$diff_file"; then echo 'Форматирование отличается; выполните make fmt' >&2; exit 1; fi

fmt:
	$(GOLANGCI_LINT) fmt
