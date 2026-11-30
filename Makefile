.DEFAULT_GOAL := help
-include .env
export

COMPOSE := docker compose -f infra/docker-compose.yml --env-file .env
GOOSE   := cd platform && go tool goose -dir migrations postgres "$(DATABASE_URL)"

help: ## List targets
	@grep -E '^[a-zA-Z_-]+:.*?## ' $(MAKEFILE_LIST) | awk 'BEGIN{FS=":.*?## "}{printf "  \033[36m%-14s\033[0m %s\n",$$1,$$2}'

setup: ## First-time setup: .env + deps
	@test -f .env || cp .env.example .env
	cd platform && go mod download
	cd ai && uv sync

up: ## Start the whole stack in Docker
	$(COMPOSE) up -d --build

infra: ## Start only Redis (run services locally; DB is Supabase)
	$(COMPOSE) up -d redis

down: ## Stop the stack
	$(COMPOSE) down

logs: ## Tail logs
	$(COMPOSE) logs -f

api: ## Run the Go API locally
	cd platform && go run ./cmd/api

extraction: ## Run the Python extraction service locally
	cd ai && uv run uvicorn extraction.main:app --reload --port 8000

migrate: ## Apply all pending migrations
	$(GOOSE) up

migrate-down: ## Roll back the last migration
	$(GOOSE) down

migrate-status: ## Show which migrations have run
	$(GOOSE) status

migration: ## Create a new migration: make migration name=add_foo
	cd platform && go tool goose -dir migrations -s create $(name) sql

test: test-go test-py ## Run all tests

test-go:
	cd platform && go vet ./... && go test ./...

test-py:
	cd ai && uv run pytest -q

lint: ## Lint Python
	cd ai && uv run ruff check .

eval: ## Run the eval suite (built in M4)
	@echo "evals not built yet — see M4"
