// Package documents handles uploading documents and reading their status.
//
// An upload stores the file in object storage, then writes the document row
// and an "extract" job in one transaction. A background worker picks the job up.
package documents

import (
	"context"
	"errors"
	"io"
	"time"
)

type Document struct {
	ID          string    `json:"id"`
	UserID      string    `json:"-"`
	StorageKey  string    `json:"-"`
	Filename    string    `json:"filename"`
	ContentType string    `json:"content_type"`
	SizeBytes   int64     `json:"size_bytes"`
	ContentHash string    `json:"content_hash"`
	DocType     string    `json:"doc_type"`
	Status      string    `json:"status"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// NewDocument is what an upload records.
type NewDocument struct {
	UserID      string
	StorageKey  string
	Filename    string
	ContentType string
	SizeBytes   int64
	ContentHash string
}

var (
	ErrNotFound  = errors.New("document not found")
	ErrDuplicate = errors.New("document already uploaded")
	ErrNoFiles   = errors.New("no files in request")
)

// Store is the persistence uploads need. PGStore implements it.
type Store interface {
	// FindByHash returns the user's document with this content hash, or ErrNotFound.
	FindByHash(ctx context.Context, userID, contentHash string) (Document, error)
	// CreateWithJob inserts the document and its extract job atomically.
	// Returns ErrDuplicate if the user already has a document with this hash.
	CreateWithJob(ctx context.Context, d NewDocument) (Document, error)
	// Get returns one of the user's documents, or ErrNotFound (also for
	// documents that belong to someone else).
	Get(ctx context.Context, userID, id string) (Document, error)
	// List returns the user's most recent documents first.
	List(ctx context.Context, userID string, limit int) ([]Document, error)
}

// ObjectStorage stores uploaded files. storage.Supabase implements it.
type ObjectStorage interface {
	Upload(ctx context.Context, key, contentType string, body io.Reader, size int64) error
}
