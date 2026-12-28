ifneq (,$(wildcard .env))
include .env
export
DATABASE_URL_RAW := $(shell sed -n 's/^DATABASE_URL=//p' .env | tail -n 1)
ifneq (,$(DATABASE_URL_RAW))
DATABASE_URL := $(DATABASE_URL_RAW)
endif
endif

DATABASE_URL := $(patsubst "%",%,$(patsubst '%',%,$(DATABASE_URL)))

MIGRATIONS_DIR := internal/database/migrations
DB_FIELDS_READY := $(and $(DB_HOST),$(DB_PORT),$(DB_NAME),$(DB_USERNAME),$(DB_SSLMODE))
ifneq (,$(DB_FIELDS_READY))
GOOSE = PGHOST="$${DB_HOST}" PGPORT="$${DB_PORT}" PGDATABASE="$${DB_NAME}" PGUSER="$${DB_USERNAME}" PGPASSWORD="$${DB_PASSWORD}" PGSSLMODE="$${DB_SSLMODE}" goose -dir $(MIGRATIONS_DIR) postgres ""
else
GOOSE = goose -dir $(MIGRATIONS_DIR) postgres "$${DATABASE_URL}"
endif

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

ifneq (,$(DB_FIELDS_READY))
db-env:
else ifneq (,$(DATABASE_URL))
db-env:
	@test -n "$${DATABASE_URL}" || { echo 'DATABASE_URL is not available to the command' >&2; exit 1; }
else
db-env:
	$(foreach v,DB_HOST DB_PORT DB_NAME DB_USERNAME DB_SSLMODE,$(if $($(v)),,$(error $(v) is not set; copy .env.example to .env)))
endif
