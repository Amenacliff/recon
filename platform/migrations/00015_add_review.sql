-- +goose Up

-- A person reviews what the agent proposed: when they decided, and why. The
-- agent reads the note on its next run (e.g. why a match was rejected).
ALTER TABLE matches
    ADD COLUMN reviewed_at timestamptz,
    ADD COLUMN note        text;

-- A person can dismiss a flag ("seen, not a problem"). Agent runs replace only
-- open flags, so a dismissal survives them.
ALTER TABLE document_flags
    ADD COLUMN status       text NOT NULL DEFAULT 'open' CHECK (status IN ('open', 'dismissed')),
    ADD COLUMN dismissed_at timestamptz,
    ADD COLUMN note         text;

-- +goose Down
ALTER TABLE document_flags
    DROP COLUMN note,
    DROP COLUMN dismissed_at,
    DROP COLUMN status;
ALTER TABLE matches
    DROP COLUMN note,
    DROP COLUMN reviewed_at;
