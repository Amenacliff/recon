package ask

import (
	"bufio"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Amenacliff/recon/platform/internal/auth"
)

// fakeAuth stands in for auth.RequireAuth: header X-Test-User is the user.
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

// upstream fakes the Python ask service: it checks what the API sends, then
// streams two events with a pause between them.
func upstream(t *testing.T, release <-chan struct{}) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/ask" || r.Header.Get("X-Internal-Token") != "secret" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		var body map[string]string
		_ = json.NewDecoder(r.Body).Decode(&body)
		w.Header().Set("Content-Type", "application/x-ndjson")
		_, _ = io.WriteString(w, `{"type":"step","summary":"for `+r.Header.Get("X-User-Id")+
			`: `+body["question"]+`"}`+"\n")
		w.(http.Flusher).Flush()
		<-release
		_, _ = io.WriteString(w, `{"type":"answer","text":"42"}`+"\n")
	}))
}

func server(t *testing.T, up string, token string, perMinute int) *httptest.Server {
	mux := http.NewServeMux()
	NewHandler(up, token, perMinute).Register(mux, fakeAuth)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func post(t *testing.T, url, user, body string) *http.Response {
	req, _ := http.NewRequest(http.MethodPost, url+"/v1/ask", strings.NewReader(body))
	if user != "" {
		req.Header.Set("X-Test-User", user)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

func TestAskStreamsEachEventAsItArrives(t *testing.T) {
	release := make(chan struct{})
	up := upstream(t, release)
	defer up.Close()
	srv := server(t, up.URL, "secret", 20)

	resp := post(t, srv.URL, "u-1", `{"question":"  how much?  "}`)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != "application/x-ndjson" {
		t.Fatalf("status %d, type %q", resp.StatusCode, resp.Header.Get("Content-Type"))
	}
	lines := bufio.NewReader(resp.Body)
	// The first event arrives while the upstream is still working.
	first, err := lines.ReadString('\n')
	if err != nil || first != `{"type":"step","summary":"for u-1: how much?"}`+"\n" {
		t.Fatalf("first event %q, %v", first, err)
	}
	close(release)
	second, _ := lines.ReadString('\n')
	if second != `{"type":"answer","text":"42"}`+"\n" {
		t.Fatalf("second event %q", second)
	}
}

func TestAskRejects(t *testing.T) {
	up := upstream(t, nil)
	defer up.Close()
	srv := server(t, up.URL, "secret", 20)
	cases := []struct {
		name, user, body string
		status           int
	}{
		{"signed out", "", `{"question":"hi"}`, http.StatusUnauthorized},
		{"bad json", "u-1", `{"q":`, http.StatusBadRequest},
		{"unknown field", "u-1", `{"question":"hi","user_id":"someone-else"}`, http.StatusBadRequest},
		{"empty", "u-1", `{"question":"   "}`, http.StatusUnprocessableEntity},
		{"too long", "u-1", `{"question":"` + strings.Repeat("x", 1001) + `"}`,
			http.StatusUnprocessableEntity},
	}
	for _, c := range cases {
		resp := post(t, srv.URL, c.user, c.body)
		resp.Body.Close()
		if resp.StatusCode != c.status {
			t.Errorf("%s: status %d, want %d", c.name, resp.StatusCode, c.status)
		}
	}
}

func TestAskUpstreamDownOrMisconfigured(t *testing.T) {
	down := server(t, "http://127.0.0.1:1", "secret", 20)
	resp := post(t, down.URL, "u-1", `{"question":"hi"}`)
	resp.Body.Close()
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Errorf("upstream down: status %d", resp.StatusCode)
	}

	release := make(chan struct{})
	close(release)
	up := upstream(t, release)
	defer up.Close()
	wrongToken := server(t, up.URL, "not-the-secret", 20)
	resp = post(t, wrongToken.URL, "u-1", `{"question":"hi"}`)
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadGateway {
		t.Errorf("upstream refused: status %d", resp.StatusCode)
	}
	noToken := server(t, up.URL, "", 20)
	resp = post(t, noToken.URL, "u-1", `{"question":"hi"}`)
	resp.Body.Close()
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Errorf("no token: status %d", resp.StatusCode)
	}
}

func TestLimiterIsPerUserAndPerWindow(t *testing.T) {
	l := newLimiter(2, time.Minute)
	now := time.Now()
	if !l.allow("a", now) || !l.allow("a", now) || l.allow("a", now) {
		t.Fatal("a: want 2 allowed then refused")
	}
	if !l.allow("b", now) {
		t.Fatal("b has its own budget")
	}
	if !l.allow("a", now.Add(time.Minute)) {
		t.Fatal("a: a new window starts fresh")
	}
}
