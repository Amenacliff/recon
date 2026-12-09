// Package documents handles uploading documents and reading their status.
//
// An upload stores the file in object storage, then writes the document row
// and an "extract" job in one transaction. A background worker picks the job up.
package documents

import (
	"context"
	"encoding/json"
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

	// From the latest extraction; null until the document is extracted.
	Vendor      *string      `json:"vendor"`
	DocDate     *string      `json:"doc_date"` // YYYY-MM-DD
	Total       *json.Number `json:"total"`
	Currency    *string      `json:"currency"`
	ReferenceNo *string      `json:"reference_no"`
	Confidence  *float64     `json:"confidence"`
}

// Extraction is what the model read from a document, with its lines.
type Extraction struct {
	ID            string          `json:"id"`
	Model         string          `json:"model"`
	PromptVersion string          `json:"prompt_version"`
	CreatedAt     time.Time       `json:"created_at"`
	Data          json.RawMessage `json:"data"`
	LineItems     []LineItem      `json:"line_items"`
	Transactions  []Transaction   `json:"transactions"`
}

type LineItem struct {
	LineNo      int          `json:"line_no"`
	Description *string      `json:"description"`
	Quantity    *json.Number `json:"quantity"`
	UnitPrice   *json.Number `json:"unit_price"`
	Amount      *json.Number `json:"amount"`
}

// Transaction is a statement line; Amount is signed (money out is negative).
type Transaction struct {
	ID           string      `json:"id"`
	Date         string      `json:"date"`
	Amount       json.Number `json:"amount"`
	Counterparty *string     `json:"counterparty"`
	Narration    *string     `json:"narration"`
}

// Detail is a document with its latest extraction (null before extraction).
type Detail struct {
	Document
	Extraction *Extraction `json:"extraction"`
}

// FileURL is a short-lived link to the original file.
type FileURL struct {
	URL       string    `json:"url"`
	ExpiresAt time.Time `json:"expires_at"`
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
	// Extraction returns the document's latest extraction, or nil. Callers
	// check ownership with Get first.
	Extraction(ctx context.Context, documentID string) (*Extraction, error)
}

// ObjectStorage stores uploaded files. storage.Supabase implements it.
type ObjectStorage interface {
	Upload(ctx context.Context, key, contentType string, body io.Reader, size int64) error
	// SignedURL returns a link to the object that works for ttl.
	SignedURL(ctx context.Context, key string, ttl time.Duration) (string, error)
}
