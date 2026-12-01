package documents

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

type PGStore struct {
	db *pgxpool.Pool
}

func NewPGStore(db *pgxpool.Pool) *PGStore { return &PGStore{db: db} }

const docColumns = `id::text, user_id::text, storage_key, original_filename,
	coalesce(content_type, ''), coalesce(size_bytes, 0), content_hash,
	doc_type, status, created_at, updated_at`

func scanDoc(row pgx.Row) (Document, error) {
	var d Document
	err := row.Scan(&d.ID, &d.UserID, &d.StorageKey, &d.Filename,
		&d.ContentType, &d.SizeBytes, &d.ContentHash,
		&d.DocType, &d.Status, &d.CreatedAt, &d.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return Document{}, ErrNotFound
	}
	d.CreatedAt, d.UpdatedAt = d.CreatedAt.UTC(), d.UpdatedAt.UTC()
	return d, err
}

func (s *PGStore) FindByHash(ctx context.Context, userID, contentHash string) (Document, error) {
	return scanDoc(s.db.QueryRow(ctx,
		`SELECT `+docColumns+` FROM documents WHERE user_id = $1 AND content_hash = $2`,
		userID, contentHash))
}

func (s *PGStore) CreateWithJob(ctx context.Context, d NewDocument) (Document, error) {
	var doc Document
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		var err error
		doc, err = scanDoc(tx.QueryRow(ctx,
			`INSERT INTO documents (user_id, storage_key, original_filename, content_type, size_bytes, content_hash)
			 VALUES ($1, $2, $3, $4, $5, $6)
			 RETURNING `+docColumns,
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
		`SELECT `+docColumns+` FROM documents WHERE id = $1 AND user_id = $2`, id, userID))
}

func (s *PGStore) List(ctx context.Context, userID string, limit int) ([]Document, error) {
	rows, err := s.db.Query(ctx,
		`SELECT `+docColumns+` FROM documents WHERE user_id = $1
		 ORDER BY created_at DESC LIMIT $2`, userID, limit)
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
