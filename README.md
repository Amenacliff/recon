# Recon

An AI back office for accounting firms. Clients upload invoices, receipts and bank
statements; Recon extracts the data, reconciles the books, flags anything suspicious,
and answers questions about the money.

The full plan lives in [`Recon-AI-Engineering-Build-Plan.pdf`](Recon-AI-Engineering-Build-Plan.pdf).
The ingestion design is on the [whiteboard](https://claude.ai/artifact/H6R7UHA2TqfPiXucqtnuvi).

## Layout

```
platform/   Go: API, workers, LLM gateway, MCP server, Temporal workflows, integrations
ai/         Python: extraction, RAG, agents, voice, training
web/        TypeScript: the web app (Vite + React)
evals/      golden sets, graders, reports
serving/    vLLM configs and benchmarks
infra/      Docker Compose, Terraform
docs/       brief, SOW, ADRs, notes, runbook
```

Go owns the plumbing; Python owns anything model-shaped. Every LLM call from Python goes
through the Go gateway.

## Getting started

Needs Go 1.27+, Python 3.12 + [uv](https://docs.astral.sh/uv/), Docker, and a
[Supabase](https://supabase.com) project (Postgres + Storage).

```sh
make setup      # creates .env and installs dependencies
                # → fill in DATABASE_URL and SUPABASE_* in .env
make migrate    # create the tables in Supabase
make up         # api, worker, extraction
curl localhost:8080/healthz
curl localhost:8000/healthz
make test
```

Or run the pieces locally: `make api`, `make worker` and `make web` in three terminals,
then open http://localhost:3000. The web app needs Node 22+ and pnpm.

## How a document flows

```
POST /v1/documents → Supabase Storage + extract job
  → worker extracts it (OpenAI, one call)        → extractions, line_items, transactions
  → schedules a reconcile job for the user, 60s out (pushed back by each new
    document, never more than 10 min), so a batch of uploads gives one run
  → reconciliation agent works through the statement lines with its tools
                                                  → matches (proposed), document_flags
```

The web app (`web/`, Vite + React) shows all of it: an overview of where the books stand, a
review screen, and the documents with what Recon read from each. Changes stream in live
(`GET /v1/events`, Server-Sent Events fed by Postgres `NOTIFY`), including each step the agent
takes while it runs.

A person then reviews the agent's work (`/v1/reconciliation`): confirm lines (one or many),
reject with a note the agent reads on its next run, match a line by hand, undo, and dismiss
flags. Rejecting or undoing schedules another agent run. Confirmed decisions survive
re-extracting a statement.

- `make recon` runs the agent by hand; every run is logged in `recon_runs` with tokens and cost.
- `make eval` scores extraction, `make eval-recon ARGS="--run"` scores reconciliation,
  both against `evals/golden/`.

## Milestones

- [ ] M0 Discovery · [ ] M1 Ingestion API · [ ] M2 Ship it early · [ ] M3 Extraction
- [ ] M4 Evals v1 · [ ] M5 Ask your books · [ ] M6 Money graph · [ ] M7 Side quest
- [ ] M8 Your own model · [ ] M9 Serve it · [ ] M10 Reconciliation agent
- [ ] M11 Integrations · [ ] M12 Month-end close · [ ] M13 Lock it down
- [ ] M14 Run it like prod · [ ] M15 Voice · [ ] M16 Handover

## Rules of the road

1. Ship every milestone to the live URL.
2. `make eval` before any model, prompt or agent change.
3. A "what broke and what I learned" note per milestone in `docs/notes/`.
4. Decisions go in `docs/adr/`.
