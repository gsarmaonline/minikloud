.PHONY: release help dev api web web-install web-build build run test lint clean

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
	./$(BIN)

test: ## Run Go tests
	go test ./...

lint: ## Vet Go code and type-check the frontend
	go vet ./...
	cd web && pnpm exec tsc -b

clean: ## Remove build outputs
	rm -rf bin
	find web/dist -mindepth 1 ! -name .gitkeep -delete

VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)

release: web-build ## Build dist/minikloud-linux-{amd64,arm64}.tar.gz and dist/SHA256SUMS (VERSION=v1.2.3)
	rm -rf dist && mkdir -p dist
	for arch in amd64 arm64; do \
		d=dist/minikloud-linux-$$arch; mkdir -p $$d; \
		GOOS=linux GOARCH=$$arch CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X main.version=$(VERSION)" -o $$d/minikloud ./cmd/minikloud; \
		cp deploy/install.sh deploy/minikloud.service $$d/; \
		tar -C dist -czf $$d.tar.gz minikloud-linux-$$arch; rm -rf $$d; \
	done
	cp deploy/install.sh dist/install.sh
	cd dist && (sha256sum *.tar.gz install.sh 2>/dev/null || shasum -a 256 *.tar.gz install.sh) > SHA256SUMS
