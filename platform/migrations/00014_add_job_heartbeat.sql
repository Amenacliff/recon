-- +goose Up

-- A running job's worker updates this every few seconds to show it is alive.
-- A job is only treated as abandoned when its heartbeat goes quiet, however
-- long it has been running.
ALTER TABLE jobs ADD COLUMN heartbeat_at timestamptz;

-- +goose Down
ALTER TABLE jobs DROP COLUMN heartbeat_at;
