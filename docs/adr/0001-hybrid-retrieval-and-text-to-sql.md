# ADR-0001: Ask your books: hybrid retrieval, text-to-SQL, and how a question stays inside one user's data

- Status: accepted
- Date: 2026-12-09

## Context
M5 adds an Ask box. Questions come in two shapes:
- "What does this document say?" (items, prices, terms, notes) needs search over documents, with citations.
- "How much / how many / which is biggest?" needs exact arithmetic over the books.

Language models are bad at that arithmetic and good at writing SQL.

Two constraints shape every choice:
- **A question may only ever see the asker's data.**
- **Quality must be measured, not asserted.**

The data is small per user: one small business has tens to a few hundred documents, which is a few hundred chunks. There is no OCR text: extraction sends files straight to a vision model. So the searchable text has to be built from the extracted fields.

## Decision
1. **One agent, two tools.** A short tool-use loop (`ai/rag/ask.py`) lets the model pick `search_documents`, `query_ledger`, or both, then answer citing `[d1]`/`[q1]` labels. A separate router call would add latency and a second place to be wrong. The model already knows from the question which tool fits.
2. **Chunks from extracted data** (`ai/rag/chunks.py`):
   - a header chunk per document, line items in groups of 10, statement lines in groups of 15
   - each chunk repeats whose it is, so a hit can be cited alone
   - text the extractor marked as addressed to an AI is removed, so a poisoned document can't steer the answering model through search results
3. **Hybrid retrieval:**
   - Rewrite the query, then BM25 and pgvector cosine side by side.
   - Combine them with reciprocal rank fusion, which needs ranks only, not calibrated scores.
   - The model reranks the top 20 down to 6.
   - **BM25 runs in Python** over the user's chunks, loaded per search. This is real BM25 (Postgres `ts_rank` is not) and readable in 20 lines. It's fine up to a few thousand chunks per user.
4. **Embeddings:** OpenAI `text-embedding-3-small` (1536 dimensions), stored in pgvector with an HNSW index. The index is shared across users and filtered by `user_id`, so searches widen `hnsw.ef_search` to keep one user's rows from being crowded out.
5. **Text-to-SQL over views, three independent layers:**
   - **`sqlglot` parser:** exactly one SELECT; only `ledger.*` views or its own CTEs; an allowlist of functions. This rules out writes, `SET`/`RESET`, `set_config`, `pg_sleep`, catalog tables and `SELECT INTO`.
   - **Database (migration 00017):** a READ ONLY transaction with a 3-second timeout runs as role `recon_reader`, which can read only the `ledger` views. The views are `security_barrier` and filter on `recon.user_id`, set with `SET LOCAL` for that one transaction.
   - **Driver:** psycopg refuses stacked statements.

   The model runs the SQL that `sqlglot` regenerates, not its own text, so a quirk in how the two parse can't smuggle anything through.
6. **The Python ask service is called over HTTP by the Go API** (`POST /v1/ask`, streamed NDJSON). Go authenticates the user and passes the id with a shared internal token. It is not a job on the queue, because a question can't wait behind a 4-minute reconcile run.

## Alternatives considered
- **Postgres full-text search for the keyword side:**
  - in favour: no per-query loading, GIN-indexed
  - against: not BM25 (no length normalisation or idf saturation), and the milestone is partly about learning BM25
  - Move to `pg_search`/ParadeDB (BM25 inside Postgres) when a user passes a few thousand chunks or a search takes over ~100 ms.
- **A cross-encoder reranker:** better per dollar at scale, but it needs a model server; reranking with the LLM is one call and good enough here. Revisit at M9, when serving open models arrives.
- **Row-level security on the base tables instead of views:** stronger in principle, but RLS on tables the Go API also writes needs every connection to set the user. That is a bigger change, better done with M13's auth work. The views give the same guarantee for the read-only path today.
- **A role per user:** perfect isolation, but unmanageable, and Supabase's pooler makes it awkward.
- **Letting the model write SQL against the real tables:** simplest, and one prompt injection away from reading other users' rows.

## Consequences
- **Measurable:** `make eval-ask` reports retrieval hit@k and MRR per variant, SQL execution accuracy, answer correctness, abstention, refusal and LLM-judged faithfulness, with cost and latency.
- **The parser is load-bearing for one thing:** `set_config('recon.user_id', …)` is callable by `recon_reader` at the database level, so if the parser let it through, a query could choose whose rows the views show. The function allowlist blocks it, and `test_ledger.py` pins that. M13's move to RLS with a per-request role removes this dependence.
- **Every new view must filter on `recon.user_id`** and be granted to `recon_reader`. The open-balance view duplicates `_DOCS` arithmetic in `ai/recon/tools.py` and `docsSQL` in Go: three copies to keep in step.
- **Indexing is a separate job kind (`index`).** Only extract jobs change a document's status.
- **Ask calls the model directly, like extraction and the agent do;** routing through the Go gateway arrives with M14.
