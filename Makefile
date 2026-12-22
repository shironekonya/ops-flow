GO ?= go
BINARY ?= opsflow
BUILD_DIR ?= bin
CONFIG ?= configs/config.yaml

.PHONY: build run test lint migrate clean

build:
	mkdir -p $(BUILD_DIR)
	$(GO) build -o $(BUILD_DIR)/$(BINARY) ./cmd/server

run:
	$(GO) run ./cmd/server -config $(CONFIG)

test:
	$(GO) test ./...

lint:
	$(GO) vet ./...

migrate:
	$(GO) run ./cmd/migrate -config $(CONFIG) -dir migrations

clean:
	rm -rf $(BUILD_DIR)
