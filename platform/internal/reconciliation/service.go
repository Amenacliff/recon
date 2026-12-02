package reconciliation

import (
	"context"
	"math/big"
	"strings"
)

const (
	maxNoteLen      = 2000
	maxConfirmBatch = 500
)

type Service struct {
	store Store
}

func NewService(store Store) *Service { return &Service{store: store} }

// View returns the review screen. With needsReview, only lines a person still
// has to look at (unresolved or proposed) and open flags; the summary always
// counts everything.
func (s *Service) View(ctx context.Context, userID string, needsReview bool) (View, error) {
	v, err := s.store.View(ctx, userID)
	if err != nil {
		return View{}, err
	}

	v.Summary = Summary{Lines: len(v.Lines), OpenInvoices: len(v.OpenInvoices)}
	kept := make([]Line, 0, len(v.Lines))
	for _, l := range v.Lines {
		l.State = lineState(l.Matches)
		switch l.State {
		case StateConfirmed:
			v.Summary.Confirmed++
		case StateProposed:
			v.Summary.Proposed++
		default:
			v.Summary.Unresolved++
		}
		if !needsReview || l.State != StateConfirmed {
			kept = append(kept, l)
		}
	}
	v.Lines = kept

	flags := make([]Flag, 0, len(v.Flags))
	for _, f := range v.Flags {
		if f.Status == "open" {
			v.Summary.OpenFlags++
		}
		if !needsReview || f.Status == "open" {
			flags = append(flags, f)
		}
	}
	v.Flags = flags
	return v, nil
}

func lineState(matches []Match) string {
	if len(matches) == 0 {
		return StateUnresolved
	}
	for _, m := range matches {
		if m.Status != "confirmed" {
			return StateProposed
		}
	}
	return StateConfirmed
}

func (s *Service) Confirm(ctx context.Context, userID string, matchIDs []string) (int, error) {
	if len(matchIDs) == 0 {
		return 0, invalid("match_ids is empty")
	}
	if len(matchIDs) > maxConfirmBatch {
		return 0, invalid("at most %d match_ids at once", maxConfirmBatch)
	}
	seen := make(map[string]bool, len(matchIDs))
	ids := make([]string, 0, len(matchIDs))
	for _, id := range matchIDs {
		if !isUUID(id) {
			return 0, invalid("%q is not a match id", id)
		}
		if id = normID(id); !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	return s.store.Confirm(ctx, userID, ids)
}

// Ids are compared with Postgres's id::text, which is lower case.
func normID(id string) string { return strings.ToLower(id) }

func (s *Service) Reject(ctx context.Context, userID, lineID, note string) error {
	lineID = normID(lineID)
	if !isUUID(lineID) {
		return ErrNotFound
	}
	note, err := cleanNote(note)
	if err != nil {
		return err
	}
	return s.store.Reject(ctx, userID, lineID, note)
}

func (s *Service) Reset(ctx context.Context, userID, lineID string) error {
	lineID = normID(lineID)
	if !isUUID(lineID) {
		return ErrNotFound
	}
	return s.store.Reset(ctx, userID, lineID)
}

// Match checks the shape of a manual match; the store checks it against the
// data (the line, the documents, what is still owed).
func (s *Service) Match(ctx context.Context, userID, lineID string, m ManualMatch) error {
	lineID = normID(lineID)
	if !isUUID(lineID) {
		return ErrNotFound
	}
	allocations := make([]Allocation, len(m.Allocations))
	for i, a := range m.Allocations {
		a.DocumentID = normID(a.DocumentID)
		if a.AppliesToInvoiceID != nil {
			a.AppliesToInvoiceID = ptr(normID(*a.AppliesToInvoiceID))
		}
		allocations[i] = a
	}
	m.Allocations = allocations
	if m.RelatedTransactionID != nil {
		m.RelatedTransactionID = ptr(normID(*m.RelatedTransactionID))
	}
	note, err := cleanNote(m.Note)
	if err != nil {
		return err
	}
	m.Note = note

	switch {
	case documentKinds[m.Kind]:
		paid := map[string]bool{}
		for _, a := range m.Allocations {
			if a.AppliesToInvoiceID == nil {
				paid[a.DocumentID] = true
			}
		}
		if len(paid) == 0 {
			return invalid("kind %s needs at least one invoice or receipt in allocations", m.Kind)
		}
		for _, a := range m.Allocations {
			if !isUUID(a.DocumentID) {
				return invalid("%q is not a document id", a.DocumentID)
			}
			if !positive(a.Amount) {
				return invalid("allocation amounts must be positive numbers")
			}
			if a.AppliesToInvoiceID != nil && !paid[*a.AppliesToInvoiceID] {
				return invalid("a credit note must reduce an invoice paid in the same match")
			}
		}
	case noDocumentKinds[m.Kind]:
		if len(m.Allocations) > 0 {
			return invalid("kind %s takes no documents", m.Kind)
		}
	default:
		return invalid("unknown kind %q", m.Kind)
	}

	if m.Kind == "transfer" {
		if m.RelatedTransactionID == nil || !isUUID(*m.RelatedTransactionID) {
			return invalid("a transfer needs related_transaction_id: the matching line on your other account")
		}
	} else if m.RelatedTransactionID != nil {
		return invalid("related_transaction_id is only for transfers")
	}
	return s.store.Match(ctx, userID, lineID, m)
}

func (s *Service) DismissFlag(ctx context.Context, userID, flagID, note string) error {
	flagID = normID(flagID)
	if !isUUID(flagID) {
		return ErrNotFound
	}
	note, err := cleanNote(note)
	if err != nil {
		return err
	}
	return s.store.SetFlagStatus(ctx, userID, flagID, "dismissed", note)
}

func (s *Service) ReopenFlag(ctx context.Context, userID, flagID string) error {
	flagID = normID(flagID)
	if !isUUID(flagID) {
		return ErrNotFound
	}
	return s.store.SetFlagStatus(ctx, userID, flagID, "open", "")
}

func cleanNote(note string) (string, error) {
	note = strings.TrimSpace(note)
	if len(note) > maxNoteLen {
		return "", invalid("note is longer than %d characters", maxNoteLen)
	}
	return note, nil
}

func positive(a Amount) bool {
	r, ok := new(big.Rat).SetString(string(a))
	return ok && r.Sign() > 0
}

func isUUID(s string) bool {
	if len(s) != 36 {
		return false
	}
	for i, c := range []byte(s) {
		switch i {
		case 8, 13, 18, 23:
			if c != '-' {
				return false
			}
		default:
			if !strings.ContainsRune("0123456789abcdefABCDEF", rune(c)) {
				return false
			}
		}
	}
	return true
}
