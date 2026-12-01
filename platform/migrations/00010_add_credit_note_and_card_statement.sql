-- +goose Up
ALTER TABLE documents DROP CONSTRAINT documents_doc_type_check;
ALTER TABLE documents ADD CONSTRAINT documents_doc_type_check CHECK (
    doc_type IN ('invoice', 'credit_note', 'receipt', 'bank_statement', 'card_statement', 'unknown')
);

-- +goose Down
ALTER TABLE documents DROP CONSTRAINT documents_doc_type_check;
ALTER TABLE documents ADD CONSTRAINT documents_doc_type_check CHECK (
    doc_type IN ('invoice', 'receipt', 'bank_statement', 'unknown')
);
