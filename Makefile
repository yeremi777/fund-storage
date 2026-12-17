ifneq (,$(wildcard .env))
include .env
export
endif

MIGRATIONS_DIR := internal/database/migrations
GOOSE = PGHOST="$${DB_HOST}" PGPORT="$${DB_PORT}" PGDATABASE="$${DB_NAME}" PGUSER="$${DB_USERNAME}" PGPASSWORD="$${DB_PASSWORD}" PGSSLMODE="$${DB_SSLMODE}" goose -dir $(MIGRATIONS_DIR) postgres ""

.PHONY: api seed test test-integration vet migrate-up migrate-status migrate-down migrate-create db-env
api: db-env
	go run ./cmd/api

seed: db-env
	$(if $(findstring command line,$(origin name)),$(if $(name),,$(error name is empty; use name=<seed>)))
	go run ./cmd/seed $(foreach n,$(name),--name $(n))

test:
	go test ./...

test-integration: db-env
	@go test -tags integration -count=1 -p 1 ./...

vet:
	go vet ./...
	go vet -tags integration ./...

migrate-up: db-env
	@$(GOOSE) up

migrate-status: db-env
	@$(GOOSE) status

migrate-down: db-env
	@$(GOOSE) down

migrate-create:
	$(if $(name),,$(error usage: make migrate-create name=<name>))
	goose -dir $(MIGRATIONS_DIR) create $(name) sql

db-env:
	$(foreach v,DB_HOST DB_PORT DB_NAME DB_USERNAME DB_SSLMODE,$(if $($(v)),,$(error $(v) is not set; copy .env.example to .env)))
