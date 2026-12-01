-- +goose Up

-- Jobs are no longer always about one document: a reconcile job is about a
-- user (all their statements and documents together).
ALTER TABLE jobs ALTER COLUMN document_id DROP NOT NULL;
ALTER TABLE jobs ADD COLUMN user_id uuid REFERENCES users (id) ON DELETE CASCADE;

ALTER TABLE jobs DROP CONSTRAINT jobs_kind_check;
ALTER TABLE jobs ADD CONSTRAINT jobs_kind_check CHECK (kind IN ('extract', 'reconcile'));
ALTER TABLE jobs ADD CONSTRAINT jobs_target_check CHECK (
    (kind = 'extract' AND document_id IS NOT NULL)
    OR (kind = 'reconcile' AND user_id IS NOT NULL)
);

-- At most one reconcile job waiting per user: scheduling again just pushes
-- its start time back (see worker/queue.py schedule_reconcile).
CREATE UNIQUE INDEX jobs_one_queued_reconcile_idx ON jobs (user_id)
    WHERE kind = 'reconcile' AND status = 'queued';

-- +goose Down
DELETE FROM jobs WHERE kind = 'reconcile';
DROP INDEX jobs_one_queued_reconcile_idx;
ALTER TABLE jobs DROP CONSTRAINT jobs_target_check;
ALTER TABLE jobs DROP CONSTRAINT jobs_kind_check;
ALTER TABLE jobs ADD CONSTRAINT jobs_kind_check CHECK (kind IN ('extract'));
ALTER TABLE jobs DROP COLUMN user_id;
ALTER TABLE jobs ALTER COLUMN document_id SET NOT NULL;
