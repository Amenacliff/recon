.DEFAULT_GOAL := help
-include .env
export

COMPOSE := docker compose -f infra/docker-compose.yml --env-file .env
GOOSE   := cd platform && go tool goose -dir migrations postgres "$(DATABASE_URL)"

help: ## List targets
	@grep -hE '^[a-zA-Z_-]+:.*?## ' Makefile | awk 'BEGIN{FS=":.*?## "}{printf "  \033[36m%-14s\033[0m %s\n",$$1,$$2}'

setup: ## First-time setup: .env + deps
	@test -f .env || cp .env.example .env
	cd platform && go mod download
	cd ai && uv sync
	cd web && pnpm install

up: ## Start the whole stack in Docker
	$(COMPOSE) up -d --build

down: ## Stop the stack
	$(COMPOSE) down

logs: ## Tail logs
	$(COMPOSE) logs -f

api: ## Run the Go API locally
	cd platform && go run ./cmd/api

worker: ## Run the background job worker locally
	cd ai && uv run python -m worker

web: ## Run the web app locally (http://localhost:3000, talks to make api)
	cd web && pnpm dev

web-build: ## Build the web app into web/dist
	cd web && pnpm build

ask: ## Run the Ask service locally (127.0.0.1:8001; make api forwards /v1/ask to it)
	cd ai && uv run uvicorn rag.service:app --host 127.0.0.1 --port 8001

index: ## Make documents searchable for Ask: make index ARGS="--all" or ARGS="--user <id>"
	cd ai && uv run python -m rag.index $(ARGS)

extraction: ## Run the Python extraction service locally
	cd ai && uv run uvicorn extraction.main:app --reload --port 8000

migrate: ## Apply all pending migrations
	@$(GOOSE) up

migrate-down: ## Roll back the last migration
	@$(GOOSE) down

migrate-status: ## Show which migrations have run
	@$(GOOSE) status

migration: ## Create a new migration: make migration name=add_foo
	cd platform && go tool goose -dir migrations -s create $(name) sql

test: test-go test-py test-web ## Run all tests

test-go:
	cd platform && go vet ./... && go test ./...

test-py:
	cd ai && uv run pytest -q

test-web:
	cd web && pnpm typecheck && pnpm lint && pnpm test

lint: ## Lint Python
	cd ai && uv run ruff check .

eval: ## Score extractions against the labelled set: make eval ARGS="--prompt extract-v1"
	uv run --project ai python evals/run_eval.py $(ARGS)

recon: ## Run the reconciliation agent (every user, or ARGS="--user <id>"); costs cents
	cd ai && uv run python -m recon $(ARGS)

eval-recon: ## Score reconciliation against the labelled set; ARGS="--run" runs the agent first
	uv run --project ai python evals/run_recon_eval.py $(ARGS)

eval-ask: ## Score Ask: retrieval, SQL and answers; ARGS="--only retrieval" for one part (costs cents)
	uv run --project ai python evals/run_ask_eval.py $(ARGS)
