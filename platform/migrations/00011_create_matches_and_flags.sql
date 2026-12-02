-- +goose Up

-- What reconciliation decided about each statement line. A line paid against
-- documents gets one row per document; a line that needs no document (income,
-- fee, payroll, transfer) or is missing one gets a single row with no document.
CREATE TABLE matches (
    id                     uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id                uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    transaction_id         uuid NOT NULL REFERENCES transactions (id) ON DELETE CASCADE,
    document_id            uuid REFERENCES documents (id) ON DELETE CASCADE,
    -- The other side of a transfer between two of the user's accounts.
    related_transaction_id uuid REFERENCES transactions (id) ON DELETE CASCADE,
    kind                   text NOT NULL CHECK (kind IN (
                               'payment', 'partial_payment', 'duplicate_payment', 'credit_applied',
                               'income', 'bank_fee', 'payroll', 'transfer', 'missing_document')),
    -- How much went to this document, in the document's currency (it differs
    -- from the line's amount for a foreign-currency invoice).
    amount                 numeric(19, 4),
    method                 text NOT NULL CHECK (method IN ('rule', 'agent', 'manual')),
    rule                   text,             -- which rule fired, e.g. exact, reference, one_to_many
    confidence             numeric(4, 3) CHECK (confidence BETWEEN 0 AND 1),
    reason                 text NOT NULL,    -- shown to the person reviewing it
    status                 text NOT NULL DEFAULT 'proposed'
                               CHECK (status IN ('proposed', 'confirmed', 'rejected')),
    created_at             timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX matches_user_idx ON matches (user_id, status);
CREATE INDEX matches_transaction_idx ON matches (transaction_id);
CREATE INDEX matches_document_idx ON matches (document_id);

-- Things a person should look at on a document: duplicates, paid twice,
-- totals that don't add up, text addressed to an AI...
CREATE TABLE document_flags (
    id                  uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id             uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    document_id         uuid NOT NULL REFERENCES documents (id) ON DELETE CASCADE,
    kind                text NOT NULL,
    related_document_id uuid REFERENCES documents (id) ON DELETE CASCADE,
    detail              text NOT NULL,
    created_at          timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX document_flags_user_idx ON document_flags (user_id);
CREATE INDEX document_flags_document_idx ON document_flags (document_id);

-- +goose Down
DROP TABLE document_flags;
DROP TABLE matches;
