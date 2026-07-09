BINARY := llmproxy
PKG := ./cmd/llmproxy

.PHONY: help build run test test-race cover vet fmt tidy docker-build docker-up clean

help: ## Show this help
	@grep -E '^[a-zA-Z_-]+:.*?## .*$$' $(MAKEFILE_LIST) | \
		awk 'BEGIN {FS = ":.*?## "}; {printf "  \033[36m%-14s\033[0m %s\n", $$1, $$2}'

build: ## Build the binary into ./bin
	@mkdir -p bin
	go build -trimpath -ldflags="-s -w" -o bin/$(BINARY) $(PKG)

run: ## Run the gateway (mock provider, seeded dev key)
	go run $(PKG)

test: ## Run all tests
	go test ./...

test-race: ## Run tests with the race detector
	go test -race ./...

cover: ## Run tests and open a coverage report
	go test -coverprofile=coverage.out ./...
	go tool cover -func=coverage.out | tail -1

vet: ## Run go vet
	go vet ./...

fmt: ## Format the code
	gofmt -s -w .

tidy: ## Tidy go.mod / go.sum
	go mod tidy

docker-build: ## Build the Docker image
	docker build -t $(BINARY):latest .

docker-up: ## Start via docker compose
	docker compose up --build

clean: ## Remove build artifacts and local databases
	rm -rf bin coverage.out *.db *.db-wal *.db-shm
