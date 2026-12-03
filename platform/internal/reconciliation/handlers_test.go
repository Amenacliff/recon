package reconciliation

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Amenacliff/recon/platform/internal/auth"
)

const (
	lineID  = "11111111-1111-1111-1111-111111111111"
	matchID = "22222222-2222-2222-2222-222222222222"
)

// fakeStore records the last call and returns err.
type fakeStore struct {
	view  View
	err   error
	calls []string
	match ManualMatch
	note  string
}

func (f *fakeStore) View(context.Context, string) (View, error) { return f.view, f.err }
func (f *fakeStore) Confirm(_ context.Context, _ string, ids []string) (int, error) {
	f.calls = append(f.calls, "confirm:"+strings.Join(ids, ","))
	return len(ids), f.err
}
func (f *fakeStore) Reject(_ context.Context, _, line, note string) error {
	f.calls, f.note = append(f.calls, "reject:"+line), note
	return f.err
}
func (f *fakeStore) Reset(_ context.Context, _, line string) error {
	f.calls = append(f.calls, "reset:"+line)
	return f.err
}
func (f *fakeStore) Match(_ context.Context, _, line string, m ManualMatch) error {
	f.calls, f.match = append(f.calls, "match:"+line), m
	return f.err
}
func (f *fakeStore) SetFlagStatus(_ context.Context, _, flag, status, note string) error {
	f.calls, f.note = append(f.calls, status+":"+flag), note
	return f.err
}

func fakeAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := r.Header.Get("X-Test-User")
		if id == "" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		next.ServeHTTP(w, r.WithContext(auth.ContextWithUser(r.Context(), auth.User{ID: id})))
	})
}

func serve(store Store, method, path, body string) *httptest.ResponseRecorder {
	mux := http.NewServeMux()
	NewHandler(NewService(store)).Register(mux, fakeAuth)
	req := httptest.NewRequest(method, path, bytes.NewBufferString(body))
	req.Header.Set("X-Test-User", "user-1")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec
}

func TestViewSummaryAndFilter(t *testing.T) {
	store := &fakeStore{view: View{
		Lines: []Line{
			{TransactionID: "a", Matches: []Match{{Status: "confirmed"}}},
			{TransactionID: "b", Matches: []Match{{Status: "confirmed"}, {Status: "proposed"}}},
			{TransactionID: "c"},
		},
		Flags: []Flag{{ID: "f1", Status: "open"}, {ID: "f2", Status: "dismissed"}},
	}}

	rec := serve(store, "GET", "/v1/reconciliation?status=needs_review", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body)
	}
	var v View
	if err := json.Unmarshal(rec.Body.Bytes(), &v); err != nil {
		t.Fatal(err)
	}
	want := Summary{Lines: 3, Confirmed: 1, Proposed: 1, Unresolved: 1, OpenFlags: 1}
	if v.Summary != want {
		t.Errorf("summary = %+v, want %+v", v.Summary, want)
	}
	if len(v.Lines) != 2 || v.Lines[0].State != StateProposed || v.Lines[1].State != StateUnresolved {
		t.Errorf("needs_review lines = %+v", v.Lines)
	}
	if len(v.Flags) != 1 || v.Flags[0].ID != "f1" {
		t.Errorf("needs_review flags = %+v", v.Flags)
	}

	if rec := serve(store, "GET", "/v1/reconciliation?status=bogus", ""); rec.Code != http.StatusBadRequest {
		t.Errorf("bad status filter: %d", rec.Code)
	}
}

func TestAmountJSON(t *testing.T) {
	b, _ := json.Marshal(struct{ A, B Amount }{A: "-30.5"})
	if string(b) != `{"A":-30.5,"B":null}` {
		t.Errorf("marshal = %s", b)
	}
	var a struct{ X, Y Amount }
	if err := json.Unmarshal([]byte(`{"X": 12.50, "Y": "7"}`), &a); err != nil || a.X != "12.50" || a.Y != "7" {
		t.Errorf("unmarshal = %+v, %v", a, err)
	}
	if err := json.Unmarshal([]byte(`{"X": "lots"}`), &a); err == nil {
		t.Error("unmarshal of a non-number succeeded")
	}
}

func TestRoutes(t *testing.T) {
	cases := []struct {
		name, method, path, body string
		storeErr                 error
		wantCode                 int
		wantCall                 string
	}{
		{"confirm", "POST", "/v1/reconciliation/confirm", `{"match_ids":["` + matchID + `","` + matchID + `"]}`, nil, 200, "confirm:" + matchID},
		{"confirm empty", "POST", "/v1/reconciliation/confirm", `{"match_ids":[]}`, nil, 422, ""},
		{"confirm bad id", "POST", "/v1/reconciliation/confirm", `{"match_ids":["x"]}`, nil, 422, ""},
		{"confirm unknown field", "POST", "/v1/reconciliation/confirm", `{"ids":[]}`, nil, 400, ""},
		{"confirm changed", "POST", "/v1/reconciliation/confirm", `{"match_ids":["` + matchID + `"]}`, ErrMatchesChanged, 409, "confirm:" + matchID},
		{"reject", "POST", "/v1/reconciliation/lines/" + lineID + "/reject", `{"note":" wrong "}`, nil, 204, "reject:" + lineID},
		{"reject no body", "POST", "/v1/reconciliation/lines/" + lineID + "/reject", "", nil, 204, "reject:" + lineID},
		{"reject nothing", "POST", "/v1/reconciliation/lines/" + lineID + "/reject", "", ErrNothingProposed, 409, "reject:" + lineID},
		{"reject bad line", "POST", "/v1/reconciliation/lines/nope/reject", "", nil, 404, ""},
		{"reset", "POST", "/v1/reconciliation/lines/" + lineID + "/reset", "", nil, 204, "reset:" + lineID},
		{"reset missing", "POST", "/v1/reconciliation/lines/" + lineID + "/reset", "", ErrNotFound, 404, "reset:" + lineID},
		{"match", "POST", "/v1/reconciliation/lines/" + lineID + "/match", `{"kind":"bank_fee"}`, nil, 204, "match:" + lineID},
		{"match payment", "POST", "/v1/reconciliation/lines/" + lineID + "/match",
			`{"kind":"payment","allocations":[{"document_id":"` + matchID + `","amount":12.5}]}`, nil, 204, "match:" + lineID},
		{"match confirmed", "POST", "/v1/reconciliation/lines/" + lineID + "/match", `{"kind":"income"}`, ErrAlreadyConfirmed, 409, "match:" + lineID},
		{"match bad kind", "POST", "/v1/reconciliation/lines/" + lineID + "/match", `{"kind":"gift"}`, nil, 422, ""},
		{"match fee with docs", "POST", "/v1/reconciliation/lines/" + lineID + "/match",
			`{"kind":"bank_fee","allocations":[{"document_id":"` + matchID + `","amount":1}]}`, nil, 422, ""},
		{"match payment no docs", "POST", "/v1/reconciliation/lines/" + lineID + "/match", `{"kind":"payment"}`, nil, 422, ""},
		{"match fraction", "POST", "/v1/reconciliation/lines/" + lineID + "/match",
			`{"kind":"payment","allocations":[{"document_id":"` + matchID + `","amount":"1/3"}]}`, nil, 400, ""},
		{"match too precise", "POST", "/v1/reconciliation/lines/" + lineID + "/match",
			`{"kind":"payment","allocations":[{"document_id":"` + matchID + `","amount":0.00001}]}`, nil, 400, ""},
		{"match exponent", "POST", "/v1/reconciliation/lines/" + lineID + "/match",
			`{"kind":"payment","allocations":[{"document_id":"` + matchID + `","amount":1e3}]}`, nil, 400, ""},
		{"reject bad json", "POST", "/v1/reconciliation/lines/" + lineID + "/reject", `{"note":`, nil, 400, ""},
		{"reject upper-case id", "POST", "/v1/reconciliation/lines/" + strings.ToUpper(lineID) + "/reject", "", nil, 204, "reject:" + lineID},
		{"match negative", "POST", "/v1/reconciliation/lines/" + lineID + "/match",
			`{"kind":"payment","allocations":[{"document_id":"` + matchID + `","amount":-3}]}`, nil, 422, ""},
		{"match transfer no partner", "POST", "/v1/reconciliation/lines/" + lineID + "/match", `{"kind":"transfer"}`, nil, 422, ""},
		{"match related not transfer", "POST", "/v1/reconciliation/lines/" + lineID + "/match",
			`{"kind":"income","related_transaction_id":"` + matchID + `"}`, nil, 422, ""},
		{"match invalid from store", "POST", "/v1/reconciliation/lines/" + lineID + "/match", `{"kind":"income"}`, invalid("nope"), 422, "match:" + lineID},
		{"dismiss", "POST", "/v1/reconciliation/flags/" + matchID + "/dismiss", `{"note":"fine"}`, nil, 204, "dismissed:" + matchID},
		{"reopen", "POST", "/v1/reconciliation/flags/" + matchID + "/reopen", "", nil, 204, "open:" + matchID},
		{"store failure", "POST", "/v1/reconciliation/lines/" + lineID + "/reset", "", context.DeadlineExceeded, 500, "reset:" + lineID},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			store := &fakeStore{err: c.storeErr}
			rec := serve(store, c.method, c.path, c.body)
			if rec.Code != c.wantCode {
				t.Errorf("status = %d, want %d: %s", rec.Code, c.wantCode, rec.Body)
			}
			got := strings.Join(store.calls, " ")
			if got != c.wantCall {
				t.Errorf("store calls = %q, want %q", got, c.wantCall)
			}
		})
	}
}

func TestNoteIsTrimmedAndCapped(t *testing.T) {
	store := &fakeStore{}
	serve(store, "POST", "/v1/reconciliation/lines/"+lineID+"/reject", `{"note":"  the March invoice  "}`)
	if store.note != "the March invoice" {
		t.Errorf("note = %q", store.note)
	}
	long := strings.Repeat("x", maxNoteLen+1)
	if rec := serve(&fakeStore{}, "POST", "/v1/reconciliation/lines/"+lineID+"/reject", `{"note":"`+long+`"}`); rec.Code != 422 {
		t.Errorf("long note: status = %d", rec.Code)
	}
}

func TestUnauthenticated(t *testing.T) {
	mux := http.NewServeMux()
	NewHandler(NewService(&fakeStore{})).Register(mux, fakeAuth)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("GET", "/v1/reconciliation", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("status = %d", rec.Code)
	}
}

func TestOptionalBodySentChunked(t *testing.T) {
	store := &fakeStore{}
	mux := http.NewServeMux()
	NewHandler(NewService(store)).Register(mux, fakeAuth)
	req := httptest.NewRequest("POST", "/v1/reconciliation/flags/"+matchID+"/dismiss", strings.NewReader(""))
	req.ContentLength = -1 // unknown length, as with chunked transfer encoding
	req.Header.Set("X-Test-User", "user-1")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusNoContent || len(store.calls) != 1 {
		t.Errorf("status = %d, calls = %v: %s", rec.Code, store.calls, rec.Body)
	}
}
