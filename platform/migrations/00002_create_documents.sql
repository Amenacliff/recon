-- +goose Up
CREATE TABLE documents (
    id                uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id           uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    storage_key       text NOT NULL,          -- object path in Supabase Storage
    original_filename text NOT NULL,
    content_hash      text NOT NULL,          -- SHA-256 hex of the file bytes
    doc_type          text NOT NULL DEFAULT 'unknown'
        CHECK (doc_type IN ('invoice', 'receipt', 'bank_statement', 'unknown')),
    status            text NOT NULL DEFAULT 'uploaded'
        CHECK (status IN ('uploaded', 'extracting', 'extracted', 'failed')),
    raw_text          text,                   -- OCR output, for search and RAG
    created_at        timestamptz NOT NULL DEFAULT now(),
    updated_at        timestamptz NOT NULL DEFAULT now()
);

-- The same file uploaded twice by one user is one document.
CREATE UNIQUE INDEX documents_user_hash_key ON documents (user_id, content_hash);
CREATE INDEX documents_user_created_idx ON documents (user_id, created_at DESC);

-- +goose Down
DROP TABLE documents;
