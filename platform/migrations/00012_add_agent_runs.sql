-- +goose Up

-- A credit note's match points at the credit note (document_id) and at the
-- invoice whose balance it reduces (applied_to_document_id).
ALTER TABLE matches
    ADD COLUMN applied_to_document_id uuid REFERENCES documents (id) ON DELETE CASCADE;

-- One row per reconciliation agent run: what it cost and how it ended.
CREATE TABLE recon_runs (
    id             uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id        uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    model          text NOT NULL,
    prompt_version text NOT NULL,
    status         text NOT NULL DEFAULT 'running'
                       CHECK (status IN ('running', 'finished', 'failed', 'gave_up')),
    turns          int NOT NULL DEFAULT 0,      -- model calls
    tool_calls     int NOT NULL DEFAULT 0,
    input_tokens   int NOT NULL DEFAULT 0,
    output_tokens  int NOT NULL DEFAULT 0,
    cost_usd       numeric(12, 6),
    latency_ms     int,
    summary        text,                        -- the agent's closing summary, or the error
    started_at     timestamptz NOT NULL DEFAULT now(),
    finished_at    timestamptz
);

CREATE INDEX recon_runs_user_idx ON recon_runs (user_id, started_at DESC);

ALTER TABLE matches ADD COLUMN run_id uuid REFERENCES recon_runs (id) ON DELETE SET NULL;

-- +goose Down
ALTER TABLE matches DROP COLUMN run_id;
DROP TABLE recon_runs;
ALTER TABLE matches DROP COLUMN applied_to_document_id;
