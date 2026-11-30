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
make up         # Redis, api, extraction
curl localhost:8080/healthz
curl localhost:8000/healthz
make test
```

`make infra` starts only Redis, so you can run `make api` and `make extraction`
locally with hot reload.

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
