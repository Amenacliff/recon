-- +goose Up
-- The rows on an invoice or receipt: what was actually bought.
CREATE TABLE line_items (
    id            uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    extraction_id uuid NOT NULL REFERENCES extractions (id) ON DELETE CASCADE,
    line_no       integer NOT NULL,           -- order on the original document
    description   text,
    quantity      numeric(19, 4),
    unit_price    numeric(19, 4),
    amount        numeric(19, 4),
    UNIQUE (extraction_id, line_no)
);

-- +goose Down
DROP TABLE line_items;
