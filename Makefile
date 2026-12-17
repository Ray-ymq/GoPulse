# GoPulse 本地开发命令
SHELL := /bin/bash

CONFIG ?= configs/config.yaml
BIN_DIR := bin
SERVER_BIN := $(BIN_DIR)/gopulse-server
MIGRATE_BIN := $(BIN_DIR)/gopulse-migrate

.DEFAULT_GOAL := help

.PHONY: help infra-up infra-down infra-logs run migrate-up migrate-down migrate-version migrate-force fmt-check test test-race vet build ci-backend web-install web-dev web-build web-check check

help: ## 显示可用命令
	@grep -E '^[a-zA-Z_-]+:.*?## .*$$' $(MAKEFILE_LIST) | awk 'BEGIN {FS = ":.*?## "}; {printf "  \033[36m%-16s\033[0m %s\n", $$1, $$2}'

infra-up: ## 启动 MySQL、Redis、RabbitMQ
	docker compose up -d --wait

infra-down: ## 停止本地中间件
	docker compose down

infra-logs: ## 查看中间件日志
	docker compose logs -f --tail=100

run: ## 启动后端服务
	go run ./cmd/server -config $(CONFIG)

migrate-up: ## 执行全部数据库迁移
	go run ./cmd/migrate -config $(CONFIG) -action up

migrate-down: ## 回滚全部数据库迁移
	go run ./cmd/migrate -config $(CONFIG) -action down

migrate-version: ## 查看当前迁移版本
	go run ./cmd/migrate -config $(CONFIG) -action version

fmt-check: ## 检查 Go 代码格式
	@unformatted="$$(gofmt -l $$(git ls-files '*.go'))" || exit $$?; \
	if [ -n "$$unformatted" ]; then \
		echo "以下 Go 文件未通过 gofmt:"; \
		echo "$$unformatted"; \
		exit 1; \
	fi

test: ## 运行后端测试
	go test ./...

test-race: ## 运行后端竞态检测测试
	go test -race -count=1 ./...

vet: ## 运行 Go 静态检查
	go vet ./...

build: ## 构建后端二进制到 bin/
	mkdir -p $(BIN_DIR)
	go build -trimpath -o $(SERVER_BIN) ./cmd/server
	go build -trimpath -o $(MIGRATE_BIN) ./cmd/migrate

ci-backend: fmt-check vet test-race build ## CI 使用的后端检查：格式、静态检查、竞态测试与构建

web-install: ## 安装前端依赖
	cd web && npm install

web-dev: ## 启动前端开发服务器
	cd web && npm run dev

web-build: ## 构建前端
	cd web && npm run build

web-check: ## 检查前端代码、组件测试与生产构建
	cd web && npm run lint && npm run test && npm run build

check: fmt-check vet test web-check ## 提交前检查：Go 格式检查、静态检查、测试和前端检查
