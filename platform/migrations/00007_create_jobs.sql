-- +goose Up
-- Background work queue. The API inserts a job in the same transaction as the
-- document, so a document can never exist without its job. Workers claim jobs
-- with SELECT ... FOR UPDATE SKIP LOCKED.
CREATE TABLE jobs (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    document_id  uuid NOT NULL REFERENCES documents (id) ON DELETE CASCADE,
    kind         text NOT NULL CHECK (kind IN ('extract')),
    status       text NOT NULL DEFAULT 'queued'
        CHECK (status IN ('queued', 'running', 'done', 'failed')),
    attempts     integer NOT NULL DEFAULT 0,
    max_attempts integer NOT NULL DEFAULT 5,
    run_after    timestamptz NOT NULL DEFAULT now(),  -- not before this time (retry backoff)
    locked_at    timestamptz,                         -- when a worker claimed it
    last_error   text,
    created_at   timestamptz NOT NULL DEFAULT now(),
    finished_at  timestamptz
);

-- Workers only ever look for queued jobs that are due; keep that lookup small.
CREATE INDEX jobs_queue_idx ON jobs (run_after) WHERE status = 'queued';
CREATE INDEX jobs_document_idx ON jobs (document_id);

-- +goose Down
DROP TABLE jobs;
