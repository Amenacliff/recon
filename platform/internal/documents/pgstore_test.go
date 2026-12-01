package documents

import (
	"context"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/Amenacliff/recon/platform/internal/db"
)

// TestPGStore runs against a real, migrated Postgres. Skipped unless
// TEST_DATABASE_URL is set. Point it at a throwaway database, never production.
func TestPGStore(t *testing.T) {
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("TEST_DATABASE_URL not set")
	}
	ctx := context.Background()
	pool, err := db.Connect(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	store := NewPGStore(pool)

	var userID string
	email := fmt.Sprintf("docs-%d@example.com", time.Now().UnixNano())
	if err := pool.QueryRow(ctx,
		`INSERT INTO users (email, password_hash) VALUES ($1, 'x') RETURNING id::text`, email,
	).Scan(&userID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { pool.Exec(ctx, `DELETE FROM users WHERE id = $1`, userID) })

	n := NewDocument{
		UserID: userID, StorageKey: userID + "/abc.pdf", Filename: "march.pdf",
		ContentType: "application/pdf", SizeBytes: 1234, ContentHash: "abc",
	}
	doc, err := store.CreateWithJob(ctx, n)
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if doc.Status != "uploaded" || doc.DocType != "unknown" || doc.SizeBytes != 1234 {
		t.Errorf("doc = %+v", doc)
	}

	var jobKind, jobStatus string
	if err := pool.QueryRow(ctx, `SELECT kind, status FROM jobs WHERE document_id = $1`, doc.ID).
		Scan(&jobKind, &jobStatus); err != nil || jobKind != "extract" || jobStatus != "queued" {
		t.Fatalf("job = %q %q, %v; want extract queued", jobKind, jobStatus, err)
	}

	if _, err := store.CreateWithJob(ctx, n); !errors.Is(err, ErrDuplicate) {
		t.Fatalf("duplicate: err = %v", err)
	}
	var jobs int
	pool.QueryRow(ctx, `SELECT count(*) FROM jobs WHERE document_id = $1`, doc.ID).Scan(&jobs)
	if jobs != 1 {
		t.Errorf("jobs after duplicate = %d, want 1 (transaction should roll back)", jobs)
	}

	if got, err := store.FindByHash(ctx, userID, "abc"); err != nil || got.ID != doc.ID {
		t.Errorf("find by hash = %+v, %v", got, err)
	}
	if _, err := store.Get(ctx, userID, doc.ID); err != nil {
		t.Errorf("get: %v", err)
	}
	if _, err := store.Get(ctx, "00000000-0000-0000-0000-000000000000", doc.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("get as other user: err = %v", err)
	}
	if list, err := store.List(ctx, userID, 10); err != nil || len(list) != 1 {
		t.Errorf("list = %d docs, %v", len(list), err)
	}
}
