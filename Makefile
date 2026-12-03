.PHONY: help dev api web web-install web-build build run test lint clean

BIN := bin/minikloud

help: ## Show targets
	@grep -E '^[a-zA-Z_-]+:.*?## ' $(MAKEFILE_LIST) | awk 'BEGIN {FS = ":.*?## "}; {printf "  %-12s %s\n", $$1, $$2}'

dev: ## Run Go API (:8080) and Vite dev server (:5173) together
	@trap 'kill 0' INT TERM EXIT; \
	$(MAKE) api & \
	$(MAKE) web & \
	wait

api: ## Run the Go API
	go run ./cmd/minikloud

web: web-install ## Run the Vite dev server (proxies /api to :8080)
	cd web && pnpm dev

web-install:
	cd web && pnpm install --frozen-lockfile

web-build: web-install ## Build the SPA into web/dist
	cd web && pnpm build

build: web-build ## Build a single binary with the SPA embedded
	go build -o $(BIN) ./cmd/minikloud

run: build ## Build and run the production binary
	MINIKLOUD_MODE=release ./$(BIN)

test: ## Run Go tests
	go test ./...

lint: ## Vet Go code and lint the frontend
	go vet ./...
	cd web && pnpm lint

clean: ## Remove build outputs
	rm -rf bin
	find web/dist -mindepth 1 ! -name .gitkeep -delete
