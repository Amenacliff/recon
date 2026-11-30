-- +goose Up
-- One row per bank statement line.
CREATE TABLE transactions (
    id               uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    extraction_id    uuid NOT NULL REFERENCES extractions (id) ON DELETE CASCADE,
    user_id          uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    txn_date         date NOT NULL,
    amount           numeric(19, 4) NOT NULL CHECK (amount >= 0), -- always positive; see direction
    direction        text NOT NULL CHECK (direction IN ('debit', 'credit')),
    counterparty_raw text,
    narration        text
);

CREATE INDEX transactions_extraction_idx ON transactions (extraction_id);
CREATE INDEX transactions_user_date_idx ON transactions (user_id, txn_date);

-- +goose Down
DROP TABLE transactions;
