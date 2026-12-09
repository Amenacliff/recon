package events

import (
	"bufio"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Amenacliff/recon/platform/internal/auth"
	"github.com/Amenacliff/recon/platform/internal/db"
)

func TestParse(t *testing.T) {
	if e, ok := Parse(`{"user_id":"u1","type":"matches"}`); !ok || e.UserID != "u1" {
		t.Errorf("parse = %+v, %v", e, ok)
	}
	for _, bad := range []string{``, `nope`, `{"type":"matches"}`} {
		if _, ok := Parse(bad); ok {
			t.Errorf("parse(%q) succeeded", bad)
		}
	}
}

func TestHubFansOutByUser(t *testing.T) {
	h := NewHub()
	a1, a2, b := h.Subscribe("a"), h.Subscribe("a"), h.Subscribe("b")
	h.Publish(Event{UserID: "a", Payload: []byte("x")})
	for _, s := range []*Sub{a1, a2} {
		if got := string(<-s.C); got != "x" {
			t.Errorf("a got %q", got)
		}
	}
	select {
	case m := <-b.C:
		t.Errorf("b got someone else's event %q", m)
	default:
	}

	h.Unsubscribe(a1)
	h.Unsubscribe(a1) // twice is fine
	defer func() {
		h.CloseAll()
		if h.Subscribers() != 0 {
			t.Error("CloseAll left subscribers")
		}
	}()
	if _, ok := <-a1.C; ok {
		t.Error("unsubscribed channel still open")
	}
	if n := h.Subscribers(); n != 2 {
		t.Errorf("subscribers = %d, want 2", n)
	}
}

func TestHubDropsSlowSubscriber(t *testing.T) {
	h := NewHub()
	s := h.Subscribe("a")
	for i := 0; i <= subBuffer; i++ {
		h.Publish(Event{UserID: "a", Payload: []byte("x")})
	}
	if h.Subscribers() != 0 {
		t.Fatal("slow subscriber was not dropped")
	}
	n := 0
	for range s.C {
		n++
	}
	if n != subBuffer {
		t.Errorf("drained %d buffered events, want %d", n, subBuffer)
	}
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

// openStream connects to /v1/events as user and returns a line reader.
func openStream(t *testing.T, srv *httptest.Server, user string) (*bufio.Reader, context.CancelFunc) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	req, _ := http.NewRequestWithContext(ctx, "GET", srv.URL+"/v1/events", nil)
	req.Header.Set("X-Test-User", user)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { resp.Body.Close() })
	if resp.StatusCode != 200 || resp.Header.Get("Content-Type") != "text/event-stream" {
		t.Fatalf("stream = %d %s", resp.StatusCode, resp.Header.Get("Content-Type"))
	}
	return bufio.NewReader(resp.Body), cancel
}

// next returns the next non-blank line, or fails after a timeout.
func next(t *testing.T, r *bufio.Reader) string {
	t.Helper()
	got := make(chan string, 1)
	go func() {
		for {
			line, err := r.ReadString('\n')
			if err != nil {
				got <- "EOF"
				return
			}
			if line = strings.TrimSpace(line); line != "" {
				got <- line
				return
			}
		}
	}()
	select {
	case l := <-got:
		return l
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for the stream")
		return ""
	}
}

func newServer(hub *Hub, heartbeat time.Duration) *httptest.Server {
	mux := http.NewServeMux()
	h := NewHandler(hub)
	h.heartbeat = heartbeat
	h.Register(mux, fakeAuth)
	return httptest.NewServer(mux)
}

func TestStream(t *testing.T) {
	hub := NewHub()
	srv := newServer(hub, 50*time.Millisecond)
	defer srv.Close()

	r, cancel := openStream(t, srv, "u1")
	for _, want := range []string{"retry: 3000", "event: ready", "data: {}"} {
		if got := next(t, r); got != want {
			t.Fatalf("got %q, want %q", got, want)
		}
	}
	if got := next(t, r); got != ": ping" {
		t.Errorf("heartbeat = %q", got)
	}

	hub.Publish(Event{UserID: "u2", Payload: []byte(`{"type":"other"}`)})
	hub.Publish(Event{UserID: "u1", Payload: []byte(`{"type":"matches"}`)})
	for {
		got := next(t, r)
		if got == ": ping" {
			continue
		}
		if got != `data: {"type":"matches"}` {
			t.Errorf("event = %q", got)
		}
		break
	}

	cancel()
	deadline := time.Now().Add(2 * time.Second)
	for hub.Subscribers() != 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if hub.Subscribers() != 0 {
		t.Error("subscriber not removed after the client left")
	}

	resp, _ := http.Get(srv.URL + "/v1/events")
	if resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("unauthenticated = %d", resp.StatusCode)
	}
}

// TestListener runs against a migrated Postgres: a change to a user's data
// reaches that user's stream, through the triggers from migration 00016.
func TestListener(t *testing.T) {
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("TEST_DATABASE_URL not set")
	}
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	pool, err := db.Connect(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()

	users := make([]string, 2)
	for i := range users {
		email := fmt.Sprintf("events-%d-%d@example.com", i, time.Now().UnixNano())
		if err := pool.QueryRow(ctx,
			`INSERT INTO users (email, password_hash) VALUES ($1, 'x') RETURNING id::text`, email,
		).Scan(&users[i]); err != nil {
			t.Fatal(err)
		}
		uid := users[i]
		t.Cleanup(func() { pool.Exec(context.Background(), `DELETE FROM users WHERE id = $1`, uid) })
	}

	hub := NewHub()
	go NewListener(url, hub).Run(ctx)
	srv := newServer(hub, time.Hour)
	defer srv.Close()
	mine, cancel := openStream(t, srv, users[0])
	defer cancel()
	for range 3 { // retry, ready, data
		next(t, mine)
	}

	// Wait for the listener to be LISTENing: poke until an event arrives.
	var docID string
	if err := pool.QueryRow(ctx,
		`INSERT INTO documents (user_id, storage_key, original_filename, content_hash)
		 VALUES ($1, 'k', 'a.pdf', 'h') RETURNING id::text`, users[0]).Scan(&docID); err != nil {
		t.Fatal(err)
	}
	got := make(chan string, 64)
	go func() { // read data lines without t: t.Fatal belongs to the test goroutine
		for {
			line, err := mine.ReadString('\n')
			if err != nil {
				return
			}
			if strings.HasPrefix(line, "data: ") {
				got <- strings.TrimSpace(line)
			}
		}
	}()
	deadline := time.After(10 * time.Second)
	for seen := false; !seen; {
		pool.Exec(ctx, `UPDATE documents SET status = CASE status WHEN 'uploaded' THEN 'extracting' ELSE 'uploaded' END WHERE id = $1`, docID)
		select {
		case l := <-got:
			if !strings.Contains(l, `"type" : "documents"`) || !strings.Contains(l, users[0]) {
				t.Fatalf("event = %q", l)
			}
			seen = true
		case <-time.After(200 * time.Millisecond):
		case <-deadline:
			t.Fatal("no event from the listener")
		}
	}
	// Drain anything the polling produced.
	for drained := false; !drained; {
		select {
		case <-got:
		case <-time.After(300 * time.Millisecond):
			drained = true
		}
	}

	// A reconcile job for the other user doesn't reach this stream; one for
	// this user does, with the job's user found through its document.
	if _, err := pool.Exec(ctx, `INSERT INTO jobs (kind, user_id) VALUES ('reconcile', $1)`, users[1]); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO jobs (kind, document_id) VALUES ('extract', $1)`, docID); err != nil {
		t.Fatal(err)
	}
	select {
	case l := <-got:
		if !strings.Contains(l, `"type" : "jobs"`) || !strings.Contains(l, users[0]) {
			t.Errorf("event = %q, want this user's job", l)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no job event")
	}
}
