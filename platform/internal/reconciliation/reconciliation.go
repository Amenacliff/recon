// Package reconciliation lets a person review what the reconciliation agent
// (ai/recon) proposed: see each statement line with its proposed match,
// confirm or reject it, match a line by hand, undo a decision, and dismiss
// flags.
//
// The unit of a decision is a statement line. One line's decision can span
// several match rows (a payment plus the credit notes applied to it, or both
// sides of a transfer), so confirm, reject and undo act on whole lines. Every
// write locks the line's transactions row first, and the agent's record_match
// does the same, so a person and the agent never interleave on one line.
package reconciliation

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"time"
)

// Amount is an exact decimal from Postgres (numeric::text), written to JSON as
// a number without going through float64.
type Amount string

func (a Amount) MarshalJSON() ([]byte, error) {
	if a == "" {
		return []byte("null"), nil
	}
	return []byte(a), nil
}

// plainDecimal is what fits the numeric(19,4) columns: no fractions like
// "1/3", no exponents, at most 4 decimal places.
var plainDecimal = regexp.MustCompile(`^-?\d{1,15}(\.\d{1,4})?$`)

// UnmarshalJSON accepts a JSON number or a numeric string ("120.50") that
// fits the database: up to 15 digits and 4 decimal places.
func (a *Amount) UnmarshalJSON(b []byte) error {
	s := string(b)
	if s == "null" {
		*a = ""
		return nil
	}
	if len(s) >= 2 && s[0] == '"' && s[len(s)-1] == '"' {
		s = s[1 : len(s)-1]
	}
	if !plainDecimal.MatchString(s) {
		return fmt.Errorf("%s is not an amount (a plain number with at most 4 decimal places)", b)
	}
	*a = Amount(s)
	return nil
}

// View is everything the review screen shows.
type View struct {
	Summary      Summary       `json:"summary"`
	Lines        []Line        `json:"lines"`
	OpenInvoices []OpenInvoice `json:"open_invoices"`
	Flags        []Flag        `json:"flags"`
	LastRun      *Run          `json:"last_run"`
	// NextRunAt is when the queued agent run starts, if one is queued.
	NextRunAt *time.Time `json:"next_run_at"`
}

type Summary struct {
	Lines        int `json:"lines"`
	Confirmed    int `json:"confirmed"`
	Proposed     int `json:"proposed"`
	Unresolved   int `json:"unresolved"`
	OpenInvoices int `json:"open_invoices"`
	OpenFlags    int `json:"open_flags"`
}

// Line states.
const (
	StateUnresolved = "unresolved" // nothing proposed or confirmed yet
	StateProposed   = "proposed"   // the agent proposed something; waiting for a person
	StateConfirmed  = "confirmed"  // a person confirmed it (or matched it by hand)
)

// Line is one bank or card statement line, from the latest extraction of its
// statement.
type Line struct {
	TransactionID       string  `json:"transaction_id"`
	StatementDocumentID string  `json:"statement_document_id"`
	Account             string  `json:"account"` // bank | card
	Date                string  `json:"date"`
	Amount              Amount  `json:"amount"` // signed: negative is money out
	Currency            string  `json:"currency"`
	Description         string  `json:"description"`
	Counterparty        string  `json:"counterparty"`
	State               string  `json:"state"`
	Matches             []Match `json:"matches"`  // proposed or confirmed
	Rejected            []Match `json:"rejected"` // what a person turned down
}

type Match struct {
	ID                   string       `json:"id"`
	TransactionID        string       `json:"-"`
	Kind                 string       `json:"kind"`
	Status               string       `json:"status"`
	Method               string       `json:"method"` // agent | manual
	Amount               Amount       `json:"amount"`
	Confidence           Amount       `json:"confidence"`
	Reason               string       `json:"reason"`
	Note                 string       `json:"note,omitempty"`
	Document             *DocumentRef `json:"document"`
	AppliesToDocumentID  *string      `json:"applies_to_document_id"`
	RelatedTransactionID *string      `json:"related_transaction_id"`
}

type DocumentRef struct {
	ID       string  `json:"id"`
	Filename string  `json:"filename"`
	Type     string  `json:"type"`
	Vendor   *string `json:"vendor"`
	Number   *string `json:"number"`
	Date     *string `json:"date"`
	Total    Amount  `json:"total"`
	Currency *string `json:"currency"`
}

type OpenInvoice struct {
	ID          string  `json:"id"`
	Vendor      *string `json:"vendor"`
	Number      *string `json:"number"`
	Due         *string `json:"due"`
	Currency    *string `json:"currency"`
	Total       Amount  `json:"total"`
	OpenBalance Amount  `json:"open_balance"`
}

type Flag struct {
	ID                string  `json:"id"`
	DocumentID        string  `json:"document_id"`
	Kind              string  `json:"kind"`
	Detail            string  `json:"detail"`
	RelatedDocumentID *string `json:"related_document_id"`
	Status            string  `json:"status"` // open | dismissed
	Note              string  `json:"note,omitempty"`
}

// Run is the agent's most recent run for the user.
type Run struct {
	ID         string     `json:"id"`
	Status     string     `json:"status"`
	StartedAt  time.Time  `json:"started_at"`
	FinishedAt *time.Time `json:"finished_at"`
	CostUSD    Amount     `json:"cost_usd"`
	Summary    *string    `json:"summary"`
	Turns      int        `json:"turns"`
	ToolCalls  int        `json:"tool_calls"`
}

// ManualMatch is a person's own decision for a line. It is stored confirmed.
type ManualMatch struct {
	Kind                 string       `json:"kind"`
	Allocations          []Allocation `json:"allocations"`
	RelatedTransactionID *string      `json:"related_transaction_id"`
	Note                 string       `json:"note"`
}

// Allocation pays (part of) a document from the line. With
// AppliesToInvoiceID set, the document is a credit note reducing that invoice,
// which must be paid in the same match.
type Allocation struct {
	DocumentID         string  `json:"document_id"`
	Amount             Amount  `json:"amount"`
	AppliesToInvoiceID *string `json:"applies_to_invoice_id"`
}

// Match kinds, as in the matches table.
var (
	documentKinds   = map[string]bool{"payment": true, "partial_payment": true, "duplicate_payment": true}
	noDocumentKinds = map[string]bool{"income": true, "bank_fee": true, "payroll": true,
		"transfer": true, "missing_document": true}
)

var (
	ErrNotFound         = errors.New("not found")
	ErrMatchesChanged   = errors.New("the proposed matches changed; reload and review again")
	ErrNothingProposed  = errors.New("nothing is proposed on this line")
	ErrAlreadyConfirmed = errors.New("this line is already confirmed; undo it first")
)

// InvalidError rejects a request that is well formed but not allowed, such as
// a manual match whose amounts don't add up.
type InvalidError struct{ Msg string }

func (e *InvalidError) Error() string { return e.Msg }

func invalid(format string, args ...any) error {
	return &InvalidError{Msg: fmt.Sprintf(format, args...)}
}

// Store is the persistence the review needs. PGStore implements it. Every
// method is scoped to userID: another user's ids behave as if they didn't exist.
type Store interface {
	// View loads the user's lines, matches, open invoices, flags and last run.
	// It leaves Summary and the line states for the service to fill in.
	View(ctx context.Context, userID string) (View, error)
	// Confirm confirms the lines the given proposed matches belong to.
	// Returns how many lines it confirmed.
	Confirm(ctx context.Context, userID string, matchIDs []string) (int, error)
	// Reject rejects what is proposed on the line, and schedules a new agent run.
	Reject(ctx context.Context, userID, lineID, note string) error
	// Reset undoes a person's decisions on the line, and schedules a new agent run.
	Reset(ctx context.Context, userID, lineID string) error
	// Match records a person's own match for the line, confirmed.
	Match(ctx context.Context, userID, lineID string, m ManualMatch) error
	// SetFlagStatus dismisses (or reopens) a flag.
	SetFlagStatus(ctx context.Context, userID, flagID, status, note string) error
}
