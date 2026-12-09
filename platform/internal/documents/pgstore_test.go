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

	if x, err := store.Extraction(ctx, doc.ID); err != nil || x != nil {
		t.Errorf("extraction before extracting = %+v, %v", x, err)
	}

	// Two extractions: list, get and Extraction use the latest one.
	var oldX, newX string
	for i, vendor := range []string{"Old Vendor", "Acme Ltd"} {
		id := &oldX
		if i == 1 {
			id = &newX
		}
		if err := pool.QueryRow(ctx,
			`INSERT INTO extractions (document_id, model, prompt_version, vendor_name, doc_date,
			     total_amount, currency, reference_no, confidence, created_at)
			 VALUES ($1::uuid, 'm', 'p' || $3::int, $2::text, '2026-03-04', 1204.50, 'GBP', 'INV-7', 0.9,
			         now() + make_interval(secs => $3::int))
			 RETURNING id::text`, doc.ID, vendor, i).Scan(id); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := pool.Exec(ctx,
		`INSERT INTO line_items (extraction_id, line_no, description, quantity, unit_price, amount)
		 VALUES ($1::uuid, 1, 'Hosting', 2, 602.25, 1204.50)`, newX); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx,
		`INSERT INTO transactions (extraction_id, user_id, txn_date, amount, direction, narration)
		 VALUES ($1::uuid, $2::uuid, '2026-03-05', 30, 'debit', 'Fee')`, newX, userID); err != nil {
		t.Fatal(err)
	}

	got, err := store.Get(ctx, userID, doc.ID)
	if err != nil || got.Vendor == nil || *got.Vendor != "Acme Ltd" || *got.Total != "1204.5" ||
		*got.DocDate != "2026-03-04" || *got.Currency != "GBP" || *got.ReferenceNo != "INV-7" || *got.Confidence != 0.9 {
		t.Errorf("get with extraction = %+v, %v", got, err)
	}
	if list, err := store.List(ctx, userID, 10); err != nil || len(list) != 1 || *list[0].Vendor != "Acme Ltd" {
		t.Errorf("list with extraction = %+v, %v", list, err)
	}
	x, err := store.Extraction(ctx, doc.ID)
	if err != nil || x == nil || x.ID != newX || len(x.LineItems) != 1 || *x.LineItems[0].UnitPrice != "602.25" ||
		len(x.Transactions) != 1 || x.Transactions[0].Amount != "-30" {
		t.Errorf("extraction = %+v, %v", x, err)
	}
}
