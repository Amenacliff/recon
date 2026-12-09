package reconciliation

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Amenacliff/recon/platform/internal/db"
)

// fixture is one user's books:
//
//	bank statement (USD)            card statement (USD)
//	  L1  -100  pays invoice I1        C1  +500  card payment (transfer from L3)
//	  L2   -30  pays I2 (50) less credit note CN (20)
//	  L3  -500  transfer to the card
//	  L4  +200  income
//	  L5    -5  bank fee
//
// plus receipt R (30, unpaid). Every line starts with the agent's proposal.
type fixture struct {
	pool                       *pgxpool.Pool
	user                       string
	l1, l2, l3, l4, l5, c1     string
	i1, i2, cn, r              string
	m1, m2pay, m2cred, m3, mc1 string
	m4, m5                     string
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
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

	f := &fixture{pool: pool}
	f.user = f.newUser(t)
	t.Cleanup(func() { pool.Exec(ctx, `DELETE FROM users WHERE id = $1`, f.user) })

	bank := f.extraction(t, f.doc(t, "bank.pdf"), "bank_statement", nil, nil)
	card := f.extraction(t, f.doc(t, "card.pdf"), "card_statement", nil, nil)
	f.l1 = f.line(t, bank, "2026-03-01", "100", "debit", "ACME PAYMENT")
	f.l2 = f.line(t, bank, "2026-03-02", "30", "debit", "GLOBEX")
	f.l3 = f.line(t, bank, "2026-03-03", "500", "debit", "CARD PAYMENT")
	f.l4 = f.line(t, bank, "2026-03-04", "200", "credit", "CLIENT X")
	f.l5 = f.line(t, bank, "2026-03-05", "5", "debit", "MONTHLY FEE")
	f.c1 = f.line(t, card, "2026-03-04", "500", "credit", "PAYMENT THANK YOU")

	f.i1 = f.document(t, "invoice", "INV-1", "100")
	f.i2 = f.document(t, "invoice", "INV-2", "50")
	f.cn = f.document(t, "credit_note", "CN-1", "20")
	f.r = f.document(t, "receipt", "R-1", "30")

	f.m1 = f.match(t, f.l1, &f.i1, nil, nil, "payment", "100")
	f.m2pay = f.match(t, f.l2, &f.i2, nil, nil, "payment", "30")
	f.m2cred = f.match(t, f.l2, &f.cn, &f.i2, nil, "credit_applied", "20")
	f.m3 = f.match(t, f.l3, nil, nil, &f.c1, "transfer", "")
	f.mc1 = f.match(t, f.c1, nil, nil, &f.l3, "transfer", "")
	f.m4 = f.match(t, f.l4, nil, nil, nil, "income", "")
	f.m5 = f.match(t, f.l5, nil, nil, nil, "bank_fee", "")
	return f
}

func (f *fixture) newUser(t *testing.T) string {
	t.Helper()
	var id string
	email := fmt.Sprintf("review-%d@example.com", time.Now().UnixNano())
	if err := f.pool.QueryRow(context.Background(),
		`INSERT INTO users (email, password_hash) VALUES ($1, 'x') RETURNING id::text`, email,
	).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func (f *fixture) doc(t *testing.T, name string) string {
	t.Helper()
	var id string
	if err := f.pool.QueryRow(context.Background(),
		`INSERT INTO documents (user_id, storage_key, original_filename, content_hash)
		 VALUES ($1::uuid, $1::text || '/' || $2::text, $2::text, $2::text || gen_random_uuid()) RETURNING id::text`,
		f.user, name).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func (f *fixture) extraction(t *testing.T, docID, docType string, number, total *string) string {
	t.Helper()
	var id string
	if err := f.pool.QueryRow(context.Background(),
		`INSERT INTO extractions (document_id, model, prompt_version, vendor_name, reference_no,
		        total_amount, currency, data)
		 VALUES ($1, 'test', 'v1', 'Vendor', $3, $4::numeric, 'USD', jsonb_build_object('doc_type', $2::text))
		 RETURNING id::text`, docID, docType, number, total).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func (f *fixture) document(t *testing.T, docType, number, total string) string {
	t.Helper()
	id := f.doc(t, number+".pdf")
	f.extraction(t, id, docType, &number, &total)
	return id
}

func (f *fixture) line(t *testing.T, extraction, date, amount, direction, narration string) string {
	t.Helper()
	var id string
	if err := f.pool.QueryRow(context.Background(),
		`INSERT INTO transactions (extraction_id, user_id, txn_date, amount, direction, narration)
		 VALUES ($1, $2, $3, $4, $5, $6) RETURNING id::text`,
		extraction, f.user, date, amount, direction, narration).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func (f *fixture) match(t *testing.T, line string, doc, appliedTo, related *string, kind, amount string) string {
	t.Helper()
	var amt *string
	if amount != "" {
		amt = &amount
	}
	var id string
	if err := f.pool.QueryRow(context.Background(),
		`INSERT INTO matches (user_id, transaction_id, document_id, applied_to_document_id,
		        related_transaction_id, kind, amount, method, confidence, reason)
		 VALUES ($1, $2, $3, $4, $5, $6, $7::numeric, 'agent', 0.9, 'because')
		 RETURNING id::text`, f.user, line, doc, appliedTo, related, kind, amt).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

// statuses returns the line's match rows as "kind:status:method".
func (f *fixture) statuses(t *testing.T, line string) []string {
	t.Helper()
	rows, err := f.pool.Query(context.Background(),
		`SELECT kind || ':' || status || ':' || method FROM matches
		 WHERE transaction_id = $1 ORDER BY kind, status`, line)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var s string
		rows.Scan(&s)
		out = append(out, s)
	}
	return out
}

func (f *fixture) queuedReconcileJobs(t *testing.T) int {
	t.Helper()
	var n int
	f.pool.QueryRow(context.Background(),
		`SELECT count(*) FROM jobs WHERE user_id = $1 AND kind = 'reconcile' AND status = 'queued'`,
		f.user).Scan(&n)
	return n
}

func eq(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestPGStoreView(t *testing.T) {
	f := newFixture(t)
	store := NewPGStore(f.pool)
	svc := NewService(store)
	ctx := context.Background()

	v, err := svc.View(ctx, f.user, false)
	if err != nil {
		t.Fatal(err)
	}
	if v.Summary.Lines != 6 || v.Summary.Proposed != 6 || v.Summary.Confirmed != 0 {
		t.Errorf("summary = %+v", v.Summary)
	}
	if len(v.OpenInvoices) != 0 {
		t.Errorf("open invoices = %+v, want none (both are paid by proposals)", v.OpenInvoices)
	}
	var l2 *Line
	for i := range v.Lines {
		if v.Lines[i].TransactionID == f.l2 {
			l2 = &v.Lines[i]
		}
	}
	if l2 == nil || l2.Amount != "-30" || l2.Account != "bank" || len(l2.Matches) != 2 {
		t.Fatalf("L2 = %+v", l2)
	}
	for _, m := range l2.Matches {
		if m.Document == nil || m.Document.Number == nil {
			t.Errorf("match %s has no document details: %+v", m.ID, m.Document)
		}
	}

	// Rejecting L1's payment reopens INV-1.
	if err := store.Reject(ctx, f.user, f.l1, "wrong invoice"); err != nil {
		t.Fatal(err)
	}
	v, _ = svc.View(ctx, f.user, true)
	if len(v.OpenInvoices) != 1 || v.OpenInvoices[0].ID != f.i1 || v.OpenInvoices[0].OpenBalance != "100" {
		t.Errorf("open invoices after reject = %+v", v.OpenInvoices)
	}
	for _, l := range v.Lines {
		if l.TransactionID == f.l1 && (l.State != StateUnresolved || len(l.Rejected) != 1 || l.Rejected[0].Note != "wrong invoice") {
			t.Errorf("L1 after reject = %+v", l)
		}
	}

	// Another user sees nothing.
	other := f.newUser(t)
	t.Cleanup(func() { f.pool.Exec(ctx, `DELETE FROM users WHERE id = $1`, other) })
	if v, err := svc.View(ctx, other, false); err != nil || len(v.Lines) != 0 || v.LastRun != nil {
		t.Errorf("other user's view = %+v, %v", v, err)
	}
}

func TestPGStoreConfirm(t *testing.T) {
	f := newFixture(t)
	store := NewPGStore(f.pool)
	ctx := context.Background()

	if n, err := store.Confirm(ctx, f.user, []string{f.m1, f.m4}); err != nil || n != 2 {
		t.Fatalf("confirm L1+L4 = %d, %v", n, err)
	}
	if got := f.statuses(t, f.l1); !eq(got, []string{"payment:confirmed:agent"}) {
		t.Errorf("L1 = %v", got)
	}

	// A line is confirmed whole: the payment without its credit note is refused.
	if _, err := store.Confirm(ctx, f.user, []string{f.m2pay}); !errors.Is(err, ErrMatchesChanged) {
		t.Errorf("partial line: err = %v, want ErrMatchesChanged", err)
	}
	if got := f.statuses(t, f.l2); !eq(got, []string{"credit_applied:proposed:agent", "payment:proposed:agent"}) {
		t.Errorf("L2 changed after a refused confirm: %v", got)
	}

	// One side of a transfer confirms both.
	if n, err := store.Confirm(ctx, f.user, []string{f.m3}); err != nil || n != 1 {
		t.Fatalf("confirm transfer = %d, %v", n, err)
	}
	if got := f.statuses(t, f.c1); !eq(got, []string{"transfer:confirmed:agent"}) {
		t.Errorf("C1 = %v, want the partner confirmed too", got)
	}

	// Already confirmed, or replaced by a newer run: the person must reload.
	if _, err := store.Confirm(ctx, f.user, []string{f.m1}); !errors.Is(err, ErrMatchesChanged) {
		t.Errorf("re-confirm: err = %v", err)
	}
	f.pool.Exec(ctx, `DELETE FROM matches WHERE id = $1`, f.m5)
	if _, err := store.Confirm(ctx, f.user, []string{f.m5}); !errors.Is(err, ErrMatchesChanged) {
		t.Errorf("deleted match: err = %v", err)
	}

	// Another user's ids don't exist for them.
	other := f.newUser(t)
	t.Cleanup(func() { f.pool.Exec(ctx, `DELETE FROM users WHERE id = $1`, other) })
	if _, err := store.Confirm(ctx, other, []string{f.m2pay, f.m2cred}); !errors.Is(err, ErrMatchesChanged) {
		t.Errorf("other user: err = %v", err)
	}
}

func TestPGStoreRejectAndReset(t *testing.T) {
	f := newFixture(t)
	store := NewPGStore(f.pool)
	ctx := context.Background()

	if err := store.Reject(ctx, f.user, f.l4, "it's a loan, not income"); err != nil {
		t.Fatal(err)
	}
	if got := f.statuses(t, f.l4); !eq(got, []string{"income:rejected:agent"}) {
		t.Errorf("L4 = %v", got)
	}
	if err := store.Reject(ctx, f.user, f.l4, ""); !errors.Is(err, ErrNothingProposed) {
		t.Errorf("reject again: err = %v", err)
	}
	if err := store.Reject(ctx, f.user, f.l3, ""); err != nil { // a transfer takes its partner
		t.Fatal(err)
	}
	if got := f.statuses(t, f.c1); !eq(got, []string{"transfer:rejected:agent"}) {
		t.Errorf("C1 = %v", got)
	}
	if n := f.queuedReconcileJobs(t); n != 1 {
		t.Errorf("queued reconcile jobs = %d, want 1 (debounced)", n)
	}
	if v, err := store.View(ctx, f.user); err != nil || v.NextRunAt == nil ||
		time.Until(*v.NextRunAt) < 30*time.Second || time.Until(*v.NextRunAt) > 2*time.Minute {
		t.Errorf("next_run_at = %v, %v; want about a minute from now", v.NextRunAt, err)
	}

	// Undo: a rejection is removed, a confirmation goes back to proposed.
	if _, err := store.Confirm(ctx, f.user, []string{f.m1}); err != nil {
		t.Fatal(err)
	}
	for _, l := range []string{f.l4, f.l1, f.l3} {
		if err := store.Reset(ctx, f.user, l); err != nil {
			t.Fatal(err)
		}
	}
	if got := f.statuses(t, f.l4); len(got) != 0 {
		t.Errorf("L4 after reset = %v, want nothing", got)
	}
	if got := f.statuses(t, f.c1); len(got) != 0 {
		t.Errorf("C1 after resetting L3 = %v, want nothing", got)
	}
	if got := f.statuses(t, f.l1); !eq(got, []string{"payment:proposed:agent"}) {
		t.Errorf("L1 after reset = %v", got)
	}
	if err := store.Reset(ctx, f.user, f.l5); err != nil { // nothing to undo is fine
		t.Errorf("reset untouched line: %v", err)
	}

	other := f.newUser(t)
	t.Cleanup(func() { f.pool.Exec(ctx, `DELETE FROM users WHERE id = $1`, other) })
	if err := store.Reject(ctx, other, f.l2, ""); !errors.Is(err, ErrNotFound) {
		t.Errorf("other user reject: err = %v", err)
	}
	if err := store.Reset(ctx, other, f.l2); !errors.Is(err, ErrNotFound) {
		t.Errorf("other user reset: err = %v", err)
	}
}

func TestPGStoreManualMatch(t *testing.T) {
	f := newFixture(t)
	svc := NewService(NewPGStore(f.pool))
	ctx := context.Background()
	pay := func(doc, amount string) Allocation { return Allocation{DocumentID: doc, Amount: Amount(amount)} }

	// L5 was the bank fee; the person says it paid part of the receipt.
	err := svc.Match(ctx, f.user, f.l5, ManualMatch{Kind: "partial_payment",
		Allocations: []Allocation{pay(f.r, "5")}, Note: "card machine rental"})
	if err != nil {
		t.Fatal(err)
	}
	if got := f.statuses(t, f.l5); !eq(got, []string{"partial_payment:confirmed:manual"}) {
		t.Errorf("L5 = %v (the agent's proposal should be replaced)", got)
	}
	if err := svc.Match(ctx, f.user, f.l5, ManualMatch{Kind: "bank_fee"}); !errors.Is(err, ErrAlreadyConfirmed) {
		t.Errorf("match a confirmed line: err = %v", err)
	}

	invalidCases := map[string]struct {
		line string
		m    ManualMatch
	}{
		"money in pays a bill":   {f.l4, ManualMatch{Kind: "payment", Allocations: []Allocation{pay(f.r, "200")}}},
		"amounts don't add up":   {f.l1, ManualMatch{Kind: "payment", Allocations: []Allocation{pay(f.r, "25")}}},
		"more than owed":         {f.l2, ManualMatch{Kind: "payment", Allocations: []Allocation{pay(f.i1, "30")}}},
		"pays a credit note":     {f.l1, ManualMatch{Kind: "payment", Allocations: []Allocation{pay(f.cn, "100")}}},
		"unknown document":       {f.l1, ManualMatch{Kind: "payment", Allocations: []Allocation{pay("00000000-0000-0000-0000-000000000000", "100")}}},
		"transfer, same account": {f.l1, ManualMatch{Kind: "transfer", RelatedTransactionID: &f.l3}},
	}
	for name, c := range invalidCases {
		var inv *InvalidError
		if err := svc.Match(ctx, f.user, c.line, c.m); !errors.As(err, &inv) {
			t.Errorf("%s: err = %v, want InvalidError", name, err)
		}
	}
	if got := f.statuses(t, f.l1); !eq(got, []string{"payment:proposed:agent"}) {
		t.Errorf("L1 changed by a refused match: %v", got)
	}

	// INV-1 is only owed once the agent's proposal on L1 is replaced; a
	// credit note reduces what L2 has to cover.
	err = svc.Match(ctx, f.user, f.l1, ManualMatch{Kind: "payment", Allocations: []Allocation{pay(f.i1, "100")}})
	if err != nil {
		t.Fatalf("re-match L1 by hand: %v", err)
	}
	f.pool.Exec(ctx, `DELETE FROM matches WHERE transaction_id = $1`, f.l2)
	err = svc.Match(ctx, f.user, f.l2, ManualMatch{Kind: "payment", Allocations: []Allocation{
		pay(f.i2, "30"), {DocumentID: f.cn, Amount: "20", AppliesToInvoiceID: &f.i2}}})
	if err != nil {
		t.Fatalf("payment with credit note: %v", err)
	}
	if got := f.statuses(t, f.l2); !eq(got, []string{"credit_applied:confirmed:manual", "payment:confirmed:manual"}) {
		t.Errorf("L2 = %v", got)
	}

	// A transfer by hand records both sides.
	f.pool.Exec(ctx, `DELETE FROM matches WHERE transaction_id IN ($1, $2)`, f.l3, f.c1)
	if err := svc.Match(ctx, f.user, f.l3, ManualMatch{Kind: "transfer", RelatedTransactionID: &f.c1}); err != nil {
		t.Fatal(err)
	}
	if got := f.statuses(t, f.c1); !eq(got, []string{"transfer:confirmed:manual"}) {
		t.Errorf("C1 = %v", got)
	}

	other := f.newUser(t)
	t.Cleanup(func() { f.pool.Exec(ctx, `DELETE FROM users WHERE id = $1`, other) })
	if err := svc.Match(ctx, other, f.l4, ManualMatch{Kind: "income"}); !errors.Is(err, ErrNotFound) {
		t.Errorf("other user: err = %v", err)
	}
}

func TestPGStoreFlags(t *testing.T) {
	f := newFixture(t)
	svc := NewService(NewPGStore(f.pool))
	ctx := context.Background()

	var flag string
	if err := f.pool.QueryRow(ctx,
		`INSERT INTO document_flags (user_id, document_id, kind, detail)
		 VALUES ($1, $2, 'duplicate_document', 'same as INV-1') RETURNING id::text`, f.user, f.i2,
	).Scan(&flag); err != nil {
		t.Fatal(err)
	}
	if err := svc.DismissFlag(ctx, f.user, flag, "different invoice, same amount"); err != nil {
		t.Fatal(err)
	}
	v, _ := svc.View(ctx, f.user, true)
	if len(v.Flags) != 0 || v.Summary.OpenFlags != 0 {
		t.Errorf("needs_review flags after dismiss = %+v", v.Flags)
	}
	v, _ = svc.View(ctx, f.user, false)
	if len(v.Flags) != 1 || v.Flags[0].Status != "dismissed" || v.Flags[0].Note == "" {
		t.Errorf("all flags = %+v", v.Flags)
	}

	if err := svc.ReopenFlag(ctx, f.user, flag); err != nil {
		t.Fatal(err)
	}
	if v, _ := svc.View(ctx, f.user, true); len(v.Flags) != 1 || v.Flags[0].Status != "open" {
		t.Errorf("after reopen = %+v", v.Flags)
	}

	other := f.newUser(t)
	t.Cleanup(func() { f.pool.Exec(ctx, `DELETE FROM users WHERE id = $1`, other) })
	if err := svc.DismissFlag(ctx, other, flag, ""); !errors.Is(err, ErrNotFound) {
		t.Errorf("other user: err = %v", err)
	}
}

// The agent paired L3 with C1 as a transfer, then changed its mind about C1
// (record a payment there), leaving L3's transfer pointing at C1.
func TestPGStoreTransferTouchesOnlyTheMirror(t *testing.T) {
	f := newFixture(t)
	store := NewPGStore(f.pool)
	ctx := context.Background()
	f.pool.Exec(ctx, `DELETE FROM matches WHERE id = $1`, f.mc1)
	f.match(t, f.c1, nil, nil, nil, "income", "")

	if _, err := store.Confirm(ctx, f.user, []string{f.m3}); !errors.Is(err, ErrMatchesChanged) {
		t.Errorf("confirm a transfer the partner no longer mirrors: err = %v", err)
	}
	if err := store.Reject(ctx, f.user, f.l3, "no"); err != nil {
		t.Fatal(err)
	}
	if got := f.statuses(t, f.c1); !eq(got, []string{"income:proposed:agent"}) {
		t.Errorf("C1 = %v; its own proposal must be left alone", got)
	}
	if got := f.statuses(t, f.l3); !eq(got, []string{"transfer:rejected:agent"}) {
		t.Errorf("L3 = %v", got)
	}
}

func TestPGStoreManualMatchClearsTheMirror(t *testing.T) {
	f := newFixture(t)
	svc := NewService(NewPGStore(f.pool))
	ctx := context.Background()

	// Upper-case ids work too.
	if err := svc.Match(ctx, f.user, strings.ToUpper(f.l3), ManualMatch{Kind: "bank_fee"}); err != nil {
		t.Fatal(err)
	}
	if got := f.statuses(t, f.c1); len(got) != 0 {
		t.Errorf("C1 = %v; the proposed transfer pointing at L3 should be gone", got)
	}
	if got := f.statuses(t, f.l3); !eq(got, []string{"bank_fee:confirmed:manual"}) {
		t.Errorf("L3 = %v", got)
	}
	if err := svc.Reject(ctx, f.user, strings.ToUpper(f.l4), ""); err != nil {
		t.Errorf("reject with an upper-case id: %v", err)
	}
}
