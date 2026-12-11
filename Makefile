# Polaris CLI 构建脚本。所有 go 命令都带 GOTOOLCHAIN=local，避免自动下载工具链。

BINARY   := polaris-cli
PKG      := github.com/polarismesh/polaris-cli
MAIN     := ./cmd/polaris-cli
DIST     := dist

GO       := GOTOOLCHAIN=local go
VERSION  ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
COMMIT   ?= $(shell git rev-parse --short HEAD 2>/dev/null || echo none)
DATE     ?= $(shell date -u +%Y-%m-%dT%H:%M:%SZ)

LDFLAGS  := -s -w \
	-X $(PKG)/internal/version.Version=$(VERSION) \
	-X $(PKG)/internal/version.Commit=$(COMMIT) \
	-X $(PKG)/internal/version.Date=$(DATE)

PLATFORMS := linux/amd64 linux/arm64 darwin/amd64 darwin/arm64 windows/amd64 windows/arm64

.PHONY: all build test lint snapshot cross clean

all: build

## build: 编译本机二进制到 ./dist/polaris-cli
build:
	@mkdir -p $(DIST)
	CGO_ENABLED=0 $(GO) build -trimpath -ldflags "$(LDFLAGS)" -o $(DIST)/$(BINARY) $(MAIN)

## test: 运行全部单测（开启 race 检测）
test:
	$(GO) test -race ./...

## lint: gofmt + go vet + golangci-lint（本机未安装 golangci-lint 时跳过并提示）
lint:
	@unformatted="$$(gofmt -l .)"; \
	if [ -n "$$unformatted" ]; then echo "gofmt needed:"; echo "$$unformatted"; exit 1; fi
	$(GO) vet ./...
	@if command -v golangci-lint >/dev/null 2>&1; then \
		GOTOOLCHAIN=local golangci-lint run ./...; \
	else \
		echo "golangci-lint not found, skipped (CI runs it)"; \
	fi

## snapshot: 用 goreleaser 本地构建全部平台（不发布）
snapshot:
	@command -v goreleaser >/dev/null 2>&1 || { echo "goreleaser not found; use 'make cross' instead" >&2; exit 1; }
	GOTOOLCHAIN=local goreleaser build --snapshot --clean

## cross: 不依赖 goreleaser，用 GOOS/GOARCH 交叉编译 6 个平台到 dist/
cross:
	@set -e; for p in $(PLATFORMS); do \
		os=$${p%/*}; arch=$${p#*/}; ext=""; \
		if [ "$$os" = "windows" ]; then ext=".exe"; fi; \
		out="$(DIST)/$(BINARY)_$${os}_$${arch}/$(BINARY)$$ext"; \
		echo "building $$out"; \
		CGO_ENABLED=0 GOOS=$$os GOARCH=$$arch $(GO) build -trimpath -ldflags "$(LDFLAGS)" -o "$$out" $(MAIN); \
	done

## clean: 删除构建产物
clean:
	rm -rf $(DIST)
