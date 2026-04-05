.PHONY: build run test docker-build docker-up docker-down clean tidy lint

BINARY := gateway
CMD     := ./cmd/gateway
IMAGE   := mcp-gateway:latest

## build: compile the gateway binary
build:
	go build -ldflags="-s -w" -o bin/$(BINARY) $(CMD)

## run: build and run with default config
run: build
	GATEWAY_CONFIG=configs/gateway.yaml ./bin/$(BINARY)

## test: run all tests
test:
	go test ./... -v -race -count=1

## tidy: tidy and verify modules
tidy:
	go mod tidy
	go mod verify

## lint: run go vet
lint:
	go vet ./...

## docker-build: build Docker image
docker-build:
	docker build -t $(IMAGE) .

## docker-up: start gateway + Redis with docker-compose
docker-up:
	docker compose up -d

## docker-down: stop docker-compose services
docker-down:
	docker compose down

## clean: remove build artifacts and local data
clean:
	rm -rf bin/ data/

## help: list targets
help:
	@sed -n 's/^## //p' $(MAKEFILE_LIST) | column -t -s ':'
