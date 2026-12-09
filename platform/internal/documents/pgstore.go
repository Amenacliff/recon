package documents

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

type PGStore struct {
	db *pgxpool.Pool
}

func NewPGStore(db *pgxpool.Pool) *PGStore { return &PGStore{db: db} }

const baseColumns = `d.id::text, d.user_id::text, d.storage_key, d.original_filename,
	coalesce(d.content_type, ''), coalesce(d.size_bytes, 0), d.content_hash,
	d.doc_type, d.status, d.created_at, d.updated_at`

// docColumns adds the latest extraction's fields; use with fromDocs.
const docColumns = baseColumns + `, e.vendor_name, e.doc_date::text,
	trim_scale(e.total_amount)::text, e.currency, e.reference_no, e.confidence::float8`

const fromDocs = ` FROM documents d LEFT JOIN LATERAL (
		SELECT * FROM extractions x WHERE x.document_id = d.id
		ORDER BY x.created_at DESC LIMIT 1) e ON true `

// newDocColumns is docColumns for a just-inserted row (no extraction yet).
const newDocColumns = baseColumns + `, NULL::text, NULL::text, NULL::text, NULL::text, NULL::text, NULL::float8`

func scanDoc(row pgx.Row) (Document, error) {
	var d Document
	var total *string
	err := row.Scan(&d.ID, &d.UserID, &d.StorageKey, &d.Filename,
		&d.ContentType, &d.SizeBytes, &d.ContentHash,
		&d.DocType, &d.Status, &d.CreatedAt, &d.UpdatedAt,
		&d.Vendor, &d.DocDate, &total, &d.Currency, &d.ReferenceNo, &d.Confidence)
	if errors.Is(err, pgx.ErrNoRows) {
		return Document{}, ErrNotFound
	}
	d.Total = number(total)
	d.CreatedAt, d.UpdatedAt = d.CreatedAt.UTC(), d.UpdatedAt.UTC()
	return d, err
}

func number(s *string) *json.Number {
	if s == nil {
		return nil
	}
	n := json.Number(*s)
	return &n
}

func (s *PGStore) FindByHash(ctx context.Context, userID, contentHash string) (Document, error) {
	return scanDoc(s.db.QueryRow(ctx,
		`SELECT `+docColumns+fromDocs+`WHERE d.user_id = $1 AND d.content_hash = $2`,
		userID, contentHash))
}

func (s *PGStore) CreateWithJob(ctx context.Context, d NewDocument) (Document, error) {
	var doc Document
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		var err error
		doc, err = scanDoc(tx.QueryRow(ctx,
			`INSERT INTO documents AS d (user_id, storage_key, original_filename, content_type, size_bytes, content_hash)
			 VALUES ($1, $2, $3, $4, $5, $6)
			 RETURNING `+newDocColumns,
			d.UserID, d.StorageKey, d.Filename, d.ContentType, d.SizeBytes, d.ContentHash))
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `INSERT INTO jobs (document_id, kind) VALUES ($1, 'extract')`, doc.ID)
		return err
	})

	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" {
		return Document{}, ErrDuplicate
	}
	return doc, err
}

func (s *PGStore) Get(ctx context.Context, userID, id string) (Document, error) {
	return scanDoc(s.db.QueryRow(ctx,
		`SELECT `+docColumns+fromDocs+`WHERE d.id = $1 AND d.user_id = $2`, id, userID))
}

func (s *PGStore) List(ctx context.Context, userID string, limit int) ([]Document, error) {
	rows, err := s.db.Query(ctx,
		`SELECT `+docColumns+fromDocs+`WHERE d.user_id = $1
		 ORDER BY d.created_at DESC LIMIT $2`, userID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	docs := []Document{}
	for rows.Next() {
		d, err := scanDoc(rows)
		if err != nil {
			return nil, err
		}
		docs = append(docs, d)
	}
	return docs, rows.Err()
}

func (s *PGStore) Extraction(ctx context.Context, documentID string) (*Extraction, error) {
	var x Extraction
	err := s.db.QueryRow(ctx,
		`SELECT id::text, model, prompt_version, created_at, data FROM extractions
		 WHERE document_id = $1 ORDER BY created_at DESC LIMIT 1`, documentID,
	).Scan(&x.ID, &x.Model, &x.PromptVersion, &x.CreatedAt, &x.Data)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	x.CreatedAt = x.CreatedAt.UTC()

	rows, err := s.db.Query(ctx,
		`SELECT line_no, description, trim_scale(quantity)::text, trim_scale(unit_price)::text,
		        trim_scale(amount)::text
		 FROM line_items WHERE extraction_id = $1 ORDER BY line_no`, x.ID)
	if err != nil {
		return nil, err
	}
	x.LineItems, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (LineItem, error) {
		var li LineItem
		var q, p, a *string
		err := r.Scan(&li.LineNo, &li.Description, &q, &p, &a)
		li.Quantity, li.UnitPrice, li.Amount = number(q), number(p), number(a)
		return li, err
	})
	if err != nil {
		return nil, err
	}

	rows, err = s.db.Query(ctx,
		`SELECT id::text, txn_date::text,
		        trim_scale(CASE direction WHEN 'debit' THEN -amount ELSE amount END)::text,
		        counterparty_raw, narration
		 FROM transactions WHERE extraction_id = $1 ORDER BY txn_date, id`, x.ID)
	if err != nil {
		return nil, err
	}
	x.Transactions, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (Transaction, error) {
		var t Transaction
		var amount string
		err := r.Scan(&t.ID, &t.Date, &amount, &t.Counterparty, &t.Narration)
		t.Amount = json.Number(amount)
		return t, err
	})
	return &x, err
}
