-include .env
POSTGRES_PORT ?= 5432
export POSTGRES_PORT DATABASE_URL
DATABASE_URL ?= postgres://rockets:rockets@localhost:$(POSTGRES_PORT)/rockets?sslmode=disable
ARGS ?=

GENERATED_DIRS := internal/adapter/persistence/sqlcdb internal/adapter/httpapi/docs

TARGETS := help env up down down-v logs run load build docker-build test test-race test-shuffle test-e2e generate docs check-generate migrate-up migrate-down migrate-status vet lint fmt clean

.PHONY: $(TARGETS)

help:
	@echo "Targets:"
	@for t in $(TARGETS); do echo "  make $$t"; done

env:
	@if [ -f .env ]; then echo ".env already exists, leaving it unchanged"; else cp .env.example .env && echo "created .env from .env.example"; fi

up:
	docker compose up -d --build

down:
	docker compose down

down-v:
	docker compose down -v

logs:
	docker compose logs -f api

run:
	docker compose up -d --wait postgres
	DATABASE_URL='$(DATABASE_URL)' LOG_FORMAT=text go run ./cmd/api

load:
	docker compose --profile load run --rm rockets launch $(ARGS) http://host.docker.internal:8088/messages

build:
	go build -o bin/api ./cmd/api
	go build -o bin/migrate ./cmd/migrate

docker-build:
	docker compose build

test:
	go test ./...

test-race:
	go test -race ./...

test-shuffle:
	go test -shuffle=on -count=2 ./...

test-e2e:
	go test -tags e2e ./e2e/... -v

generate:
	go tool sqlc generate

docs:
	go tool swag fmt -d internal/adapter/httpapi
	go tool swag init -g router.go -d internal/adapter/httpapi -o internal/adapter/httpapi/docs

check-generate: generate docs
	git diff --exit-code -- $(GENERATED_DIRS)
	@test -z "$$(git status --porcelain -- $(GENERATED_DIRS))" || { git status --porcelain -- $(GENERATED_DIRS); echo "generated code is out of date or uncommitted"; exit 1; }

migrate-up:
	DATABASE_URL='$(DATABASE_URL)' go run ./cmd/migrate up

migrate-down:
	DATABASE_URL='$(DATABASE_URL)' go run ./cmd/migrate down

migrate-status:
	DATABASE_URL='$(DATABASE_URL)' go run ./cmd/migrate status

vet:
	go vet ./...
	go tool sqlc vet

lint:
	golangci-lint run ./...

fmt:
	golangci-lint fmt ./...

clean:
	go clean --testcache
	rm -rf bin
