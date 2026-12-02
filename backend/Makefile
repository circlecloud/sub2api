.PHONY: build build-embed generate test test-unit test-slow test-integration test-e2e test-e2e-local

VERSION ?= $(shell ./scripts/resolve-version.sh)
LDFLAGS ?= -s -w -X main.Version=$(VERSION)
TEST_TIMEOUT ?= 30m

build:
	CGO_ENABLED=0 go build -ldflags="$(LDFLAGS)" -trimpath -o bin/server ./cmd/server

build-embed:
	CGO_ENABLED=0 go build -tags embed -ldflags="$(LDFLAGS)" -trimpath -o bin/server ./cmd/server

generate:
	go generate ./ent
	go generate ./cmd/server

test:
	go test -timeout="$(TEST_TIMEOUT)" ./...
	golangci-lint run ./...

test-unit:
	go test -tags=unit -timeout="$(TEST_TIMEOUT)" ./...

# 手动执行 slow 套件，避免重复运行全部常规测试
test-slow:
	go test -tags='unit slow' -run '^TestSlow' -count=1 -timeout="$(TEST_TIMEOUT)" ./internal/service

test-integration:
	go test -tags=integration -timeout="$(TEST_TIMEOUT)" ./...

test-e2e:
	@test -n "$(strip $(BASE_URL))" || { printf '%s\n' 'BASE_URL must explicitly point to an isolated E2E test service' >&2; exit 1; }
	BASE_URL="$(BASE_URL)" go test -tags=e2e -v -count=1 -timeout="$(TEST_TIMEOUT)" ./internal/integration/...

test-e2e-local: test-e2e
