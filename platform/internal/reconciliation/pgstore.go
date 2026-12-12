package reconciliation

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"math/big"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// After a person rejects or undoes something the agent takes another pass,
// debounced like the worker's schedule_reconcile (ai/worker/queue.py): one
// waiting job per user, pushed back by each change, capped.
const (
	reconcileDelay   = 60 * time.Second
	reconcileMaxWait = 10 * time.Minute
)

type PGStore struct {
	db *pgxpool.Pool
}

func NewPGStore(db *pgxpool.Pool) *PGStore { return &PGStore{db: db} }

// querier is a pool or a transaction.
type querier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

// The statement lines and documents below are the same queries the agent uses
// (_LINES and _DOCS in ai/recon/tools.py), so the review screen and the agent
// always see the same lines and open balances. Change them together. One
// deliberate difference: while a run is going, the agent's _DOCS leaves out what
// earlier runs proposed or flagged, so it decides again; this copy keeps
// counting it, so the person still sees it until the run replaces it.

// linesSQL: every line of the latest extraction of each of the user's statements.
const linesSQL = `
WITH latest AS (
    SELECT DISTINCT ON (d.id) d.id AS doc_id, e.*
    FROM documents d JOIN extractions e ON e.document_id = d.id
    WHERE d.user_id = $1
    ORDER BY d.id, e.created_at DESC
)
SELECT t.id::text, l.doc_id::text,
       CASE WHEN l.data->>'doc_type' = 'card_statement' THEN 'card' ELSE 'bank' END,
       t.txn_date::text,
       trim_scale(CASE WHEN t.direction = 'debit' THEN -t.amount ELSE t.amount END)::text,
       coalesce(trim(l.currency), ''), coalesce(t.narration, ''), coalesce(t.counterparty_raw, '')
FROM latest l JOIN transactions t ON t.extraction_id = l.id
ORDER BY t.txn_date, t.id`

// docsSQL: the latest extraction of each document, with what is still owed:
// total minus payments and credit notes applied (rejected matches and
// duplicate payments don't count).
const docsSQL = `
WITH latest AS (
    SELECT DISTINCT ON (d.id) d.id AS doc_id, d.original_filename, e.*
    FROM documents d JOIN extractions e ON e.document_id = d.id
    WHERE d.user_id = $1
    ORDER BY d.id, e.created_at DESC
), applied AS (
    SELECT doc, sum(amount) AS amount FROM (
        SELECT document_id AS doc, amount FROM matches
         WHERE user_id = $1 AND status <> 'rejected' AND kind IN ('payment', 'partial_payment')
        UNION ALL  -- a credit note reduces the invoice it applies to...
        SELECT applied_to_document_id, amount FROM matches
         WHERE user_id = $1 AND status <> 'rejected' AND kind = 'credit_applied'
        UNION ALL  -- ...and is used up itself
        SELECT document_id, amount FROM matches
         WHERE user_id = $1 AND status <> 'rejected' AND kind = 'credit_applied'
    ) x GROUP BY doc
)
SELECT l.doc_id::text, l.original_filename, coalesce(l.data->>'doc_type', 'unknown'),
       l.vendor_name, l.reference_no, l.doc_date::text, l.data->>'due_date', trim(l.currency),
       trim_scale(l.total_amount)::text,
       trim_scale(l.total_amount - coalesce(a.amount, 0))::text,
       (SELECT coalesce(array_agg(f.kind), '{}') FROM document_flags f
         WHERE f.document_id = l.doc_id AND f.status = 'open')
FROM latest l LEFT JOIN applied a ON a.doc = l.doc_id`

type line struct {
	Line
	amount *big.Rat
}

type doc struct {
	DocumentRef
	due   *string
	open  *big.Rat // nil when the document has no total
	openT Amount
	flags []string
}

func loadLines(ctx context.Context, q querier, userID string) ([]line, map[string]*line, error) {
	rows, err := q.Query(ctx, linesSQL, userID)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	var out []line
	for rows.Next() {
		var l line
		if err := rows.Scan(&l.TransactionID, &l.StatementDocumentID, &l.Account, &l.Date,
			&l.Amount, &l.Currency, &l.Description, &l.Counterparty); err != nil {
			return nil, nil, err
		}
		l.amount = rat(l.Amount)
		l.Matches, l.Rejected = []Match{}, []Match{}
		out = append(out, l)
	}
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	byID := make(map[string]*line, len(out))
	for i := range out {
		byID[out[i].TransactionID] = &out[i]
	}
	return out, byID, nil
}

func loadDocs(ctx context.Context, q querier, userID string) (map[string]*doc, error) {
	rows, err := q.Query(ctx, docsSQL, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	docs := map[string]*doc{}
	for rows.Next() {
		var d doc
		var total, open *string
		if err := rows.Scan(&d.ID, &d.Filename, &d.Type, &d.Vendor, &d.Number, &d.Date, &d.due,
			&d.Currency, &total, &open, &d.flags); err != nil {
			return nil, err
		}
		d.Total, d.openT = amount(total), amount(open)
		if open != nil {
			d.open = rat(d.openT)
		}
		docs[d.ID] = &d
	}
	return docs, rows.Err()
}

func (s *PGStore) View(ctx context.Context, userID string) (View, error) {
	// One snapshot, so the lines, matches and balances agree with each other.
	var v View
	err := pgx.BeginTxFunc(ctx, s.db, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly},
		func(tx pgx.Tx) error {
			lines, byID, err := loadLines(ctx, tx, userID)
			if err != nil {
				return err
			}
			docs, err := loadDocs(ctx, tx, userID)
			if err != nil {
				return err
			}
			if err := attachMatches(ctx, tx, userID, byID, docs); err != nil {
				return err
			}
			v.Lines = make([]Line, len(lines))
			for i, l := range lines {
				v.Lines[i] = l.Line
			}
			v.OpenInvoices = openInvoices(docs)
			if v.Flags, err = loadFlags(ctx, tx, userID); err != nil {
				return err
			}
			if v.LastRun, err = lastRun(ctx, tx, userID); err != nil {
				return err
			}
			v.NextRunAt, err = nextRun(ctx, tx, userID)
			return err
		})
	return v, err
}

func attachMatches(ctx context.Context, q querier, userID string, lines map[string]*line,
	docs map[string]*doc) error {
	rows, err := q.Query(ctx,
		`SELECT id::text, transaction_id::text, kind, status, method, trim_scale(amount)::text,
		        trim_scale(confidence)::text, reason, coalesce(note, ''), document_id::text,
		        applied_to_document_id::text, related_transaction_id::text
		 FROM matches WHERE user_id = $1 ORDER BY created_at, id`, userID)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var m Match
		var amt, conf, docID *string
		if err := rows.Scan(&m.ID, &m.TransactionID, &m.Kind, &m.Status, &m.Method, &amt, &conf,
			&m.Reason, &m.Note, &docID, &m.AppliesToDocumentID, &m.RelatedTransactionID); err != nil {
			return err
		}
		m.Amount, m.Confidence = amount(amt), amount(conf)
		if docID != nil {
			if d, ok := docs[*docID]; ok {
				ref := d.DocumentRef
				m.Document = &ref
			} else {
				m.Document = &DocumentRef{ID: *docID}
			}
		}
		l, ok := lines[m.TransactionID]
		if !ok {
			continue // a line from an older extraction
		}
		if m.Status == "rejected" {
			l.Rejected = append(l.Rejected, m)
		} else {
			l.Matches = append(l.Matches, m)
		}
	}
	return rows.Err()
}

// openInvoices: invoices with money still owing, leaving out flagged
// duplicates (as open_items in ai/recon/tools.py).
func openInvoices(docs map[string]*doc) []OpenInvoice {
	out := []OpenInvoice{}
	for _, d := range docs {
		if d.Type != "invoice" || d.open == nil || d.open.Cmp(cent) <= 0 || slices.Contains(d.flags, "duplicate_document") {
			continue
		}
		out = append(out, OpenInvoice{ID: d.ID, Vendor: d.Vendor, Number: d.Number, Due: d.due,
			Currency: d.Currency, Total: d.Total, OpenBalance: d.openT})
	}
	slices.SortFunc(out, func(a, b OpenInvoice) int {
		return cmp.Or(cmp.Compare(deref(a.Due), deref(b.Due)), cmp.Compare(a.ID, b.ID))
	})
	return out
}

func loadFlags(ctx context.Context, q querier, userID string) ([]Flag, error) {
	rows, err := q.Query(ctx,
		`SELECT id::text, document_id::text, kind, detail, related_document_id::text, status,
		        coalesce(note, '')
		 FROM document_flags WHERE user_id = $1 ORDER BY created_at, id`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	flags := []Flag{}
	for rows.Next() {
		var f Flag
		if err := rows.Scan(&f.ID, &f.DocumentID, &f.Kind, &f.Detail, &f.RelatedDocumentID,
			&f.Status, &f.Note); err != nil {
			return nil, err
		}
		flags = append(flags, f)
	}
	return flags, rows.Err()
}

func lastRun(ctx context.Context, q querier, userID string) (*Run, error) {
	var r Run
	var cost *string
	err := q.QueryRow(ctx,
		`SELECT id::text, status, started_at, finished_at, trim_scale(cost_usd)::text, summary,
		        turns, tool_calls
		 FROM recon_runs WHERE user_id = $1 ORDER BY started_at DESC LIMIT 1`, userID,
	).Scan(&r.ID, &r.Status, &r.StartedAt, &r.FinishedAt, &cost, &r.Summary, &r.Turns, &r.ToolCalls)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	r.CostUSD = amount(cost)
	return &r, err
}

func nextRun(ctx context.Context, q querier, userID string) (*time.Time, error) {
	var at time.Time
	err := q.QueryRow(ctx,
		`SELECT run_after FROM jobs WHERE user_id = $1 AND kind = 'reconcile' AND status = 'queued'`,
		userID).Scan(&at)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	at = at.UTC()
	return &at, err
}

// --- decisions ---------------------------------------------------------

func (s *PGStore) Confirm(ctx context.Context, userID string, ids []string) (int, error) {
	var confirmed int
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		// Which lines the matches are on, plus the other side of any transfer.
		rows, err := tx.Query(ctx,
			`SELECT transaction_id::text, related_transaction_id::text FROM matches
			 WHERE user_id = $1 AND id = ANY($2::uuid[])`, userID, ids)
		if err != nil {
			return err
		}
		given, all := map[string]bool{}, []string{}
		n, err := collect(rows, func(r pgx.Rows) error {
			var tid string
			var related *string
			if err := r.Scan(&tid, &related); err != nil {
				return err
			}
			given[tid] = true
			all = append(all, tid)
			if related != nil {
				all = append(all, *related)
			}
			return nil
		})
		if err != nil {
			return err
		}
		if n != len(ids) {
			return ErrMatchesChanged // some were replaced by a newer agent run
		}

		if _, err := lockLines(ctx, tx, userID, all); err != nil {
			return err
		}

		// Now that nobody else can change these lines: the ids must be exactly
		// what is proposed on them (the person confirms what they saw).
		rows, err = tx.Query(ctx,
			`SELECT id::text, transaction_id::text, kind, related_transaction_id::text FROM matches
			 WHERE user_id = $1 AND transaction_id = ANY($2::uuid[]) AND status = 'proposed'`,
			userID, all)
		if err != nil {
			return err
		}
		type proposal struct {
			line, kind string
			related    *string
		}
		proposed := map[string]proposal{}
		if _, err := collect(rows, func(r pgx.Rows) error {
			var id string
			var p proposal
			if err := r.Scan(&id, &p.line, &p.kind, &p.related); err != nil {
				return err
			}
			proposed[id] = p
			return nil
		}); err != nil {
			return err
		}
		wanted := map[string]bool{}
		for _, id := range ids {
			if _, ok := proposed[id]; !ok {
				return ErrMatchesChanged
			}
			wanted[id] = true
		}
		toConfirm := []string{}
		for id, p := range proposed {
			if given[p.line] {
				if !wanted[id] {
					return ErrMatchesChanged // the line has a proposed match the person didn't see
				}
				toConfirm = append(toConfirm, id)
			}
		}
		// A transfer takes its other side along, but only the mirrored transfer
		// row: anything else proposed on the partner line wasn't reviewed.
		for id := range wanted {
			p := proposed[id]
			if p.kind != "transfer" || p.related == nil || given[*p.related] {
				continue
			}
			mirror := ""
			for mid, m := range proposed {
				if m.line == *p.related && m.kind == "transfer" && m.related != nil && *m.related == p.line {
					mirror = mid
				}
			}
			if mirror == "" {
				return ErrMatchesChanged // the partner line no longer agrees it's this transfer
			}
			toConfirm = append(toConfirm, mirror)
		}

		if _, err := tx.Exec(ctx,
			`UPDATE matches SET status = 'confirmed', reviewed_at = now()
			 WHERE id = ANY($1::uuid[])`, toConfirm); err != nil {
			return err
		}
		confirmed = len(given)
		return nil
	})
	return confirmed, err
}

func (s *PGStore) Reject(ctx context.Context, userID, lineID, note string) error {
	return pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		ids, err := lineAndPartners(ctx, tx, userID, lineID, "status = 'proposed'")
		if err != nil {
			return err
		}
		tag, err := tx.Exec(ctx,
			`UPDATE matches SET status = 'rejected', note = nullif($4, ''), reviewed_at = now()
			 WHERE `+lineOrMirror+` AND status = 'proposed'`,
			userID, lineID, ids[1:], note)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return ErrNothingProposed
		}
		return scheduleReconcile(ctx, tx, userID)
	})
}

func (s *PGStore) Reset(ctx context.Context, userID, lineID string) error {
	return pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		ids, err := lineAndPartners(ctx, tx, userID, lineID, "status <> 'proposed'")
		if err != nil {
			return err
		}
		// The agent's confirmed proposals go back to proposed; a person's own
		// matches and rejections are removed.
		back, err := tx.Exec(ctx,
			`UPDATE matches SET status = 'proposed', reviewed_at = NULL, note = NULL
			 WHERE `+lineOrMirror+` AND status = 'confirmed' AND method <> 'manual'`,
			userID, lineID, ids[1:])
		if err != nil {
			return err
		}
		gone, err := tx.Exec(ctx,
			`DELETE FROM matches WHERE `+lineOrMirror+`
			   AND (method = 'manual' OR status = 'rejected')`, userID, lineID, ids[1:])
		if err != nil {
			return err
		}
		if back.RowsAffected()+gone.RowsAffected() == 0 {
			return nil // nothing to undo
		}
		return scheduleReconcile(ctx, tx, userID)
	})
}

// lineOrMirror selects the matches on line $2, plus the mirrored transfer rows
// on its partner lines $3 (and nothing else there). $1 is the user.
const lineOrMirror = `user_id = $1 AND (transaction_id = $2 OR (transaction_id = ANY($3::uuid[])
	AND kind = 'transfer' AND related_transaction_id = $2))`

// lineAndPartners locks the line and the other side of any transfer recorded
// on it (matches selected by cond), and returns their ids, the line first.
func lineAndPartners(ctx context.Context, tx pgx.Tx, userID, lineID, cond string) ([]string, error) {
	rows, err := tx.Query(ctx,
		`SELECT DISTINCT related_transaction_id::text FROM matches
		 WHERE user_id = $1 AND transaction_id = $2 AND related_transaction_id IS NOT NULL AND `+cond,
		userID, lineID)
	if err != nil {
		return nil, err
	}
	ids := []string{lineID}
	if _, err := collect(rows, func(r pgx.Rows) error {
		var id string
		err := r.Scan(&id)
		ids = append(ids, id)
		return err
	}); err != nil {
		return nil, err
	}
	found, err := lockLines(ctx, tx, userID, ids)
	if err != nil {
		return nil, err
	}
	if !found[lineID] {
		return nil, ErrNotFound
	}
	return ids, nil
}

// lockWithMirrors locks the lines and every line holding a proposed transfer
// that points at one of them (its mirrored row is about to be replaced).
func lockWithMirrors(ctx context.Context, tx pgx.Tx, userID string, ids []string) error {
	locked := map[string]bool{}
	for {
		rows, err := tx.Query(ctx,
			`SELECT DISTINCT transaction_id::text FROM matches
			 WHERE user_id = $1 AND status = 'proposed' AND kind = 'transfer'
			   AND related_transaction_id = ANY($2::uuid[])`, userID, ids)
		if err != nil {
			return err
		}
		all := append([]string{}, ids...)
		if _, err := collect(rows, func(r pgx.Rows) error {
			var id string
			err := r.Scan(&id)
			all = append(all, id)
			return err
		}); err != nil {
			return err
		}
		fresh := false
		for _, id := range all {
			fresh = fresh || !locked[id]
		}
		if !fresh {
			return nil // nothing new appeared while we waited for the locks
		}
		if _, err := lockLines(ctx, tx, userID, all); err != nil {
			return err
		}
		for _, id := range all {
			locked[id] = true
		}
	}
}

// lockLines locks the user's statement lines (transactions rows) for the rest
// of the transaction, in id order so two writers can't deadlock. The agent's
// record_match takes the same locks. Returns which ids exist.
func lockLines(ctx context.Context, tx pgx.Tx, userID string, ids []string) (map[string]bool, error) {
	rows, err := tx.Query(ctx,
		`SELECT id::text FROM transactions WHERE user_id = $1 AND id = ANY($2::uuid[])
		 ORDER BY id FOR UPDATE`, userID, ids)
	if err != nil {
		return nil, err
	}
	found := map[string]bool{}
	_, err = collect(rows, func(r pgx.Rows) error {
		var id string
		err := r.Scan(&id)
		found[id] = true
		return err
	})
	return found, err
}

func scheduleReconcile(ctx context.Context, q querier, userID string) error {
	_, err := q.Exec(ctx, fmt.Sprintf(
		`INSERT INTO jobs (kind, user_id, max_attempts, run_after)
		 VALUES ('reconcile', $1, 3, now() + interval '%[1]d seconds')
		 ON CONFLICT (user_id) WHERE kind = 'reconcile' AND status = 'queued'
		 DO UPDATE SET run_after = least(now() + interval '%[1]d seconds',
		                                 jobs.created_at + interval '%[2]d seconds')`,
		int(reconcileDelay.Seconds()), int(reconcileMaxWait.Seconds())), userID)
	return err
}

// --- manual match ------------------------------------------------------

var cent = big.NewRat(1, 100)

// Match records a person's own match. Only structure and money are checked
// (the documents exist, amounts add up, nothing is paid beyond what is owed);
// otherwise the person's judgment stands.
func (s *PGStore) Match(ctx context.Context, userID, lineID string, m ManualMatch) error {
	return pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		ids := []string{lineID}
		if m.Kind == "transfer" {
			ids = append(ids, *m.RelatedTransactionID)
		}
		if err := lockWithMirrors(ctx, tx, userID, ids); err != nil {
			return err
		}
		// Read the lines only now, under the locks, so a statement re-extracted
		// meanwhile can't leave the match on a line that is no longer current.
		_, lines, err := loadLines(ctx, tx, userID)
		if err != nil {
			return err
		}
		l, ok := lines[lineID]
		if !ok {
			return ErrNotFound
		}
		if m.Kind == "transfer" {
			other, ok := lines[ids[1]]
			if !ok || other.Account == l.Account || other.TransactionID == lineID {
				return invalid("a transfer needs related_transaction_id: the matching line on your other account")
			}
		}
		var confirmed bool
		if err := tx.QueryRow(ctx,
			`SELECT EXISTS (SELECT 1 FROM matches WHERE user_id = $1
			   AND transaction_id = ANY($2::uuid[]) AND status = 'confirmed')`, userID, ids,
		).Scan(&confirmed); err != nil {
			return err
		}
		if confirmed {
			return ErrAlreadyConfirmed
		}
		// The person's match replaces what the agent proposed, including the
		// mirrored row of a proposed transfer on another line (rejections stay as
		// history). Deleted first, so open balances don't count it.
		if _, err := tx.Exec(ctx,
			`DELETE FROM matches WHERE user_id = $1 AND status = 'proposed'
			   AND (transaction_id = ANY($2::uuid[])
			        OR (kind = 'transfer' AND related_transaction_id = ANY($2::uuid[])))`,
			userID, ids); err != nil {
			return err
		}

		var rows []matchRow
		switch {
		case m.Kind == "transfer":
			rows = []matchRow{{tid: lineID, related: &ids[1]}, {tid: ids[1], related: &ids[0]}}
		case documentKinds[m.Kind]:
			docs, err := loadDocs(ctx, tx, userID)
			if err != nil {
				return err
			}
			if rows, err = checkAllocations(l, m, docs); err != nil {
				return err
			}
		default:
			rows = []matchRow{{tid: lineID}}
		}
		for _, r := range rows {
			kind := m.Kind
			if r.appliedTo != nil {
				kind = "credit_applied"
			}
			if _, err := tx.Exec(ctx,
				`INSERT INTO matches (user_id, transaction_id, document_id, applied_to_document_id,
				        related_transaction_id, kind, amount, method, status, reason, note, reviewed_at)
				 VALUES ($1, $2, $3, $4, $5, $6, $7::numeric, 'manual', 'confirmed',
				         'Matched by hand', nullif($8, ''), now())`,
				userID, r.tid, r.doc, r.appliedTo, r.related, kind, r.amount, m.Note); err != nil {
				return err
			}
		}
		return nil
	})
}

type matchRow struct {
	tid       string
	doc       *string
	appliedTo *string
	related   *string
	amount    *string
}

// checkAllocations validates a manual payment against the documents, as the
// agent's _check_allocations does, but leaves the choice of kind to the person.
func checkAllocations(l *line, m ManualMatch, docs map[string]*doc) ([]matchRow, error) {
	if l.amount.Sign() >= 0 {
		return nil, invalid("money in can't pay a bill; payments are money out")
	}
	get := func(id string) (*doc, error) {
		d, ok := docs[id]
		if !ok {
			return nil, invalid("no document %s", id)
		}
		return d, nil
	}

	var rows []matchRow
	reduced := map[string]*big.Rat{}
	for _, a := range m.Allocations {
		if a.AppliesToInvoiceID == nil {
			continue
		}
		cn, err := get(a.DocumentID)
		if err != nil {
			return nil, err
		}
		inv, err := get(*a.AppliesToInvoiceID)
		if err != nil {
			return nil, err
		}
		if cn.Type != "credit_note" || inv.Type != "invoice" {
			return nil, invalid("applies_to_invoice_id is for a credit note reducing an invoice")
		}
		amt := rat(a.Amount)
		if cn.open != nil && amt.Cmp(add(cn.open, cent)) > 0 {
			return nil, invalid("credit note %s has only %s left", name(cn), cn.openT)
		}
		if reduced[inv.ID] == nil {
			reduced[inv.ID] = new(big.Rat)
		}
		reduced[inv.ID].Add(reduced[inv.ID], amt)
		rows = append(rows, matchRow{tid: l.TransactionID, doc: ptr(cn.ID), appliedTo: ptr(inv.ID),
			amount: ptr(string(a.Amount))})
	}

	total, foreign := new(big.Rat), false
	for _, a := range m.Allocations {
		if a.AppliesToInvoiceID != nil {
			continue
		}
		d, err := get(a.DocumentID)
		if err != nil {
			return nil, err
		}
		if d.Type != "invoice" && d.Type != "receipt" {
			return nil, invalid("%s is a %s; only invoices and receipts are paid", name(d), d.Type)
		}
		amt := rat(a.Amount)
		if d.open != nil && m.Kind != "duplicate_payment" {
			owed := new(big.Rat).Set(d.open)
			if r := reduced[d.ID]; r != nil {
				owed.Sub(owed, r)
			}
			if amt.Cmp(add(owed, cent)) > 0 {
				return nil, invalid("%s has only %s owed (after credits); you allocated %s",
					name(d), owed.FloatString(2), a.Amount)
			}
		}
		if d.Currency != nil && l.Currency != "" && *d.Currency != l.Currency {
			foreign = true
		} else {
			total.Add(total, amt)
		}
		rows = append(rows, matchRow{tid: l.TransactionID, doc: ptr(d.ID), amount: ptr(string(a.Amount))})
	}

	lineAmount := new(big.Rat).Abs(l.amount)
	if diff := new(big.Rat).Sub(total, lineAmount); !foreign && diff.Abs(diff).Cmp(cent) > 0 {
		return nil, invalid("allocations add up to %s but the line is %s",
			total.FloatString(2), lineAmount.FloatString(2))
	}
	return rows, nil
}

func (s *PGStore) SetFlagStatus(ctx context.Context, userID, flagID, status, note string) error {
	tag, err := s.db.Exec(ctx,
		`UPDATE document_flags
		 SET status = $3, note = nullif($4, ''),
		     dismissed_at = CASE WHEN $3 = 'dismissed' THEN now() END
		 WHERE id = $2 AND user_id = $1`, userID, flagID, status, note)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// --- small helpers -----------------------------------------------------

func collect(rows pgx.Rows, scan func(pgx.Rows) error) (int, error) {
	defer rows.Close()
	n := 0
	for rows.Next() {
		if err := scan(rows); err != nil {
			return n, err
		}
		n++
	}
	return n, rows.Err()
}

func amount(s *string) Amount {
	if s == nil {
		return ""
	}
	return Amount(*s)
}

func rat(a Amount) *big.Rat {
	r, ok := new(big.Rat).SetString(string(a))
	if !ok {
		return new(big.Rat)
	}
	return r
}

func add(a, b *big.Rat) *big.Rat { return new(big.Rat).Add(a, b) }

func name(d *doc) string {
	if d.Number != nil && *d.Number != "" {
		return *d.Number
	}
	return d.ID
}

func ptr[T any](v T) *T { return &v }

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
