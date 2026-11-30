-- +goose Up
-- One row per extraction run. Re-running with a new model or prompt adds a row,
-- so results can be compared.
CREATE TABLE extractions (
    id             uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    document_id    uuid NOT NULL REFERENCES documents (id) ON DELETE CASCADE,
    model          text NOT NULL,
    prompt_version text NOT NULL,

    -- Core fields promoted to columns: matching and SQL query these.
    vendor_name    text,
    doc_date       date,
    total_amount   numeric(19, 4),
    currency       char(3),                   -- ISO 4217, e.g. NGN
    reference_no   text,

    data           jsonb NOT NULL DEFAULT '{}', -- full structured output + type-specific extras
    confidence     numeric(4, 3) CHECK (confidence BETWEEN 0 AND 1),
    created_at     timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX extractions_document_idx ON extractions (document_id, created_at DESC);

-- +goose Down
DROP TABLE extractions;
