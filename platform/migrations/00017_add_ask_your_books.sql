-- +goose Up

-- M5 "Ask your books": search over documents, and read-only SQL over the books.

-- 1. Searchable chunks of each document's latest extraction, with embeddings
--    (ai/rag/chunks.py builds them, ai/rag/index.py writes them).
CREATE EXTENSION IF NOT EXISTS vector;

CREATE TABLE document_chunks (
    id            uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id       uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    document_id   uuid NOT NULL REFERENCES documents (id) ON DELETE CASCADE,
    extraction_id uuid NOT NULL REFERENCES extractions (id) ON DELETE CASCADE,
    kind          text NOT NULL CHECK (kind IN ('header', 'line_items', 'statement_lines')),
    position      integer NOT NULL,           -- order within the document
    content       text NOT NULL,
    embedding     vector(1536) NOT NULL,
    model         text NOT NULL,              -- the embedding model
    created_at    timestamptz NOT NULL DEFAULT now(),
    UNIQUE (document_id, kind, position)
);

CREATE INDEX document_chunks_user_idx ON document_chunks (user_id);
CREATE INDEX document_chunks_embedding_idx ON document_chunks
    USING hnsw (embedding vector_cosine_ops);

-- Indexing is its own job, so a failed embedding call is retried without
-- extracting the document again.
ALTER TABLE jobs DROP CONSTRAINT jobs_kind_check;
ALTER TABLE jobs ADD CONSTRAINT jobs_kind_check CHECK (kind IN ('extract', 'reconcile', 'index'));
ALTER TABLE jobs DROP CONSTRAINT jobs_target_check;
ALTER TABLE jobs ADD CONSTRAINT jobs_target_check CHECK (
    (kind IN ('extract', 'index') AND document_id IS NOT NULL)
    OR (kind = 'reconcile' AND user_id IS NOT NULL)
);

-- 2. The books as read-only views for text-to-SQL (ai/rag/ledger.py).
--
-- Each view shows only the rows of the user named in the recon.user_id
-- setting, which the app sets (SET LOCAL) for one read-only transaction before
-- switching to recon_reader. recon_reader can read these views and nothing
-- else; the views run with their owner's rights, so it needs no access to the
-- tables underneath. security_barrier stops a crafted WHERE clause from seeing
-- rows before the user filter. ledger.py also parses every query and refuses
-- anything but one SELECT over ledger.* with an allowlist of functions (so the
-- query can't change recon.user_id itself).
CREATE SCHEMA ledger;

-- +goose StatementBegin
DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'recon_reader') THEN
        CREATE ROLE recon_reader NOLOGIN;
    END IF;
END
$$;
-- +goose StatementEnd

-- The latest extraction of each of the asker's documents.
CREATE VIEW ledger.documents WITH (security_barrier) AS
SELECT d.id, d.original_filename AS filename,
       coalesce(e.data->>'doc_type', d.doc_type) AS doc_type,
       e.vendor_name AS vendor, e.reference_no AS number, e.doc_date,
       (e.data->>'due_date')::date AS due_date, trim(e.currency) AS currency,
       e.total_amount AS total, (e.data->>'tax_amount')::numeric AS tax,
       e.data->>'applies_to_invoice' AS applies_to_invoice, d.created_at AS uploaded_at
FROM documents d
JOIN LATERAL (SELECT * FROM extractions x WHERE x.document_id = d.id
              ORDER BY x.created_at DESC LIMIT 1) e ON true
WHERE d.user_id = current_setting('recon.user_id', true)::uuid;

-- Invoices, receipts and credit notes with what is still owed: the same
-- arithmetic as _DOCS in ai/recon/tools.py (rejected matches don't count).
CREATE VIEW ledger.bills WITH (security_barrier) AS
WITH applied AS (
    SELECT doc, sum(amount) AS amount FROM (
        SELECT document_id AS doc, amount FROM matches
         WHERE user_id = current_setting('recon.user_id', true)::uuid
           AND status <> 'rejected' AND kind IN ('payment', 'partial_payment')
        UNION ALL
        SELECT applied_to_document_id, amount FROM matches
         WHERE user_id = current_setting('recon.user_id', true)::uuid
           AND status <> 'rejected' AND kind = 'credit_applied'
        UNION ALL
        SELECT document_id, amount FROM matches
         WHERE user_id = current_setting('recon.user_id', true)::uuid
           AND status <> 'rejected' AND kind = 'credit_applied'
    ) x GROUP BY doc
)
SELECT d.id, d.doc_type, d.vendor, d.number, d.doc_date, d.due_date, d.currency, d.total,
       d.total - coalesce(a.amount, 0) AS open_balance,
       -- flagged as a second upload of another document: not owed twice
       EXISTS (SELECT 1 FROM document_flags f WHERE f.document_id = d.id
                 AND f.kind = 'duplicate_document' AND f.status = 'open') AS duplicate
FROM ledger.documents d LEFT JOIN applied a ON a.doc = d.id
WHERE d.doc_type IN ('invoice', 'receipt', 'credit_note');

CREATE VIEW ledger.line_items WITH (security_barrier) AS
SELECT d.id AS document_id, d.vendor, d.number, li.line_no, li.description,
       li.quantity, li.unit_price, li.amount
FROM ledger.documents d
JOIN LATERAL (SELECT x.id FROM extractions x WHERE x.document_id = d.id
              ORDER BY x.created_at DESC LIMIT 1) e ON true
JOIN line_items li ON li.extraction_id = e.id;

-- Statement lines: amount is negative for money out. state is what the
-- review screen shows: confirmed, proposed or unmatched.
CREATE VIEW ledger.statement_lines WITH (security_barrier) AS
SELECT t.id, d.id AS statement_id,
       CASE WHEN d.doc_type = 'card_statement' THEN 'card' ELSE 'bank' END AS account,
       t.txn_date AS date,
       CASE WHEN t.direction = 'debit' THEN -t.amount ELSE t.amount END AS amount,
       d.currency, t.narration AS description, t.counterparty_raw AS counterparty,
       CASE WHEN EXISTS (SELECT 1 FROM matches m WHERE m.transaction_id = t.id
                           AND m.status = 'confirmed') THEN 'confirmed'
            WHEN EXISTS (SELECT 1 FROM matches m WHERE m.transaction_id = t.id
                           AND m.status = 'proposed') THEN 'proposed'
            ELSE 'unmatched' END AS state
FROM ledger.documents d
JOIN LATERAL (SELECT x.id FROM extractions x WHERE x.document_id = d.id
              ORDER BY x.created_at DESC LIMIT 1) e ON true
JOIN transactions t ON t.extraction_id = e.id;

CREATE VIEW ledger.matches WITH (security_barrier) AS
SELECT transaction_id AS line_id, document_id, applied_to_document_id,
       related_transaction_id AS related_line_id, kind, amount, status, method,
       confidence, reason, note, created_at
FROM matches
WHERE user_id = current_setting('recon.user_id', true)::uuid AND status <> 'rejected';

CREATE VIEW ledger.flags WITH (security_barrier) AS
SELECT document_id, kind, detail, status, created_at
FROM document_flags
WHERE user_id = current_setting('recon.user_id', true)::uuid;

GRANT USAGE ON SCHEMA ledger TO recon_reader;
GRANT SELECT ON ALL TABLES IN SCHEMA ledger TO recon_reader;
-- The app switches to recon_reader with SET LOCAL ROLE for each question.
-- +goose StatementBegin
DO $$
BEGIN
    EXECUTE format('GRANT recon_reader TO %I', current_user);
END
$$;
-- +goose StatementEnd

-- +goose Down
DROP SCHEMA ledger CASCADE;
-- The role is left in place: it may own grants in other databases of the cluster.
DELETE FROM jobs WHERE kind = 'index';
ALTER TABLE jobs DROP CONSTRAINT jobs_target_check;
ALTER TABLE jobs ADD CONSTRAINT jobs_target_check CHECK (
    (kind = 'extract' AND document_id IS NOT NULL)
    OR (kind = 'reconcile' AND user_id IS NOT NULL)
);
ALTER TABLE jobs DROP CONSTRAINT jobs_kind_check;
ALTER TABLE jobs ADD CONSTRAINT jobs_kind_check CHECK (kind IN ('extract', 'reconcile'));
DROP TABLE document_chunks;
