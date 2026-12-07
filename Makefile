-include .env.example
-include .env
export

.PHONY: generate migrate migrate-down migrate-status run build lint test test-integration

generate:
	@set -e; plugins=$$(mktemp -d); trap 'rm -rf "$$plugins"' EXIT; \
	go build -o "$$plugins/protoc-gen-go" google.golang.org/protobuf/cmd/protoc-gen-go; \
	go build -o "$$plugins/protoc-gen-go-grpc" google.golang.org/grpc/cmd/protoc-gen-go-grpc; \
	PATH="$$plugins:$$PATH" protoc -I contracts/proto \
		--go_out=internal/generated --go_opt=paths=source_relative \
		--go_opt=Mpush/v1/push.proto=github.com/Kirill0230/template-go-avito/internal/generated/push/v1 \
		--go-grpc_out=internal/generated --go-grpc_opt=paths=source_relative \
		--go-grpc_opt=Mpush/v1/push.proto=github.com/Kirill0230/template-go-avito/internal/generated/push/v1 \
		contracts/proto/trip/v1/trip_service.proto contracts/proto/push/v1/push.proto
	go generate ./internal/...
	go tool oapi-codegen \
		-generate types,chi-server \
		-package api \
		-include-operation-ids createTrip,getTrip,finishTrip,createTripPosition,listTripPositions,health,ready \
		-o internal/generated/api.gen.go \
		contracts/openapi/trip-service.openapi.yaml

migrate:
	go tool goose \
		-dir ./migrations \
		postgres "$(DATABASE_URL)" up

migrate-down:
	go tool goose \
		-dir ./migrations \
		postgres "$(DATABASE_URL)" down

migrate-status:
	go tool goose \
		-dir ./migrations \
		postgres "$(DATABASE_URL)" status

run:
	go run ./cmd/trip-service

build:
	mkdir -p bin
	go build -o bin/trip-service ./cmd/trip-service

lint:
	golangci-lint run ./...

test:
	go test \
		-race \
		-count=1 \
		-coverpkg=./internal/domain/...,./internal/usecase/... \
		-coverprofile=coverage.out \
		./...
	go tool cover -func=coverage.out

test-integration:
	go test \
		-race \
		-count=1 \
		-tags=integration \
		./internal/repository/... ./internal/infra/kafka/...
