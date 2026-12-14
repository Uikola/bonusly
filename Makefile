BINARY_NAME := bonusly
BUILD_DIR := bin
GO := go

.PHONY: build test test-integration vet lint fmt tidy sqlc vendor key run compose-up compose-down clean help

build: ## Build the binary into ./bin
	$(GO) build -trimpath -o $(BUILD_DIR)/$(BINARY_NAME) ./cmd/bonusly

test: ## Run all tests with the race detector
	$(GO) test -race ./...

test-integration: ## Run unit and integration tests against a real PostgreSQL
	TEST_DATABASE_URL=$${TEST_DATABASE_URL:-postgres://bonusly:bonusly@localhost:5432/bonusly?sslmode=disable} \
		$(GO) test -race -count=1 -tags=integration ./...

vet: ## Run go vet
	$(GO) vet ./...

lint: ## Run golangci-lint
	golangci-lint run ./...

fmt: ## Format code
	$(GO) fmt ./...

tidy: ## Sync module dependencies
	$(GO) mod tidy

sqlc: ## Generate type-safe DB code from queries (requires sqlc)
	sqlc generate

vendor: ## Download the Mini App libraries into web/vendor (run once, needs network)
	curl -fsSL -o web/vendor/telegram-web-app.js https://telegram.org/js/telegram-web-app.js
	curl -fsSL -o web/vendor/vue.global.prod.js https://cdn.jsdelivr.net/npm/vue@3.4.31/dist/vue.global.prod.js
	curl -fsSL -o web/vendor/html5-qrcode.min.js https://unpkg.com/html5-qrcode@2.3.8/html5-qrcode.min.js
	rm -f web/vendor/.gitkeep

key: ## Generate a TOKEN_ENC_KEY value for .env
	$(GO) run ./cmd/bonusly -genkey

run: ## Run the app locally (needs .env exported or direnv)
	$(GO) run ./cmd/bonusly

compose-up: ## Build and start postgres + app
	docker compose -f deploy/docker-compose.yml up -d --build

compose-down: ## Stop and remove containers
	docker compose -f deploy/docker-compose.yml down

clean: ## Remove build artifacts
	rm -rf $(BUILD_DIR) coverage.out

help: ## Show available targets
	@grep -E '^[a-zA-Z_-]+:.*?## ' $(MAKEFILE_LIST) | awk 'BEGIN {FS = ":.*?## "}; {printf "  \033[36m%-14s\033[0m %s\n", $$1, $$2}'
