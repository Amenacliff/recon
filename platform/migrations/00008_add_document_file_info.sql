-- +goose Up
-- What the upload endpoint detected, so the worker knows how to parse the file.
ALTER TABLE documents
    ADD COLUMN content_type text,   -- detected from the file's bytes, not its name
    ADD COLUMN size_bytes   bigint;

-- +goose Down
ALTER TABLE documents
    DROP COLUMN size_bytes,
    DROP COLUMN content_type;
