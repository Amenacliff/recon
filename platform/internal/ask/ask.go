// Package ask serves POST /v1/ask: a question about the signed-in user's
// books, answered by the Python ask service (ai/rag/service.py) and streamed
// back as NDJSON, one event per line (steps, then the answer).
//
// The API authenticates the user; the ask service trusts the user id it is
// given only together with the shared internal token, and listens on
// localhost only.
package ask

import (
	"bufio"
	"bytes"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/Amenacliff/recon/platform/internal/auth"
	"github.com/Amenacliff/recon/platform/internal/httpx"
)

const maxQuestion = 1000 // characters

type Handler struct {
	upstream string // e.g. http://127.0.0.1:8001
	token    string
	client   *http.Client
	limit    *limiter
}

// NewHandler: perMinute questions per user (a question costs a few cents at
// most, but nobody needs more than this by hand).
func NewHandler(upstream, token string, perMinute int) *Handler {
	return &Handler{
		upstream: strings.TrimRight(upstream, "/"),
		token:    token,
		// No overall timeout: answers stream for a while. The request's
		// context ends it if the browser goes away.
		client: &http.Client{Transport: &http.Transport{ResponseHeaderTimeout: 30 * time.Second}},
		limit:  newLimiter(perMinute, time.Minute),
	}
}

func (h *Handler) Register(mux *http.ServeMux, requireAuth func(http.Handler) http.Handler) {
	mux.Handle("POST /v1/ask", requireAuth(http.HandlerFunc(h.ask)))
}

func (h *Handler) ask(w http.ResponseWriter, r *http.Request) {
	user, _ := auth.UserFromContext(r.Context())
	var body struct {
		Question string `json:"question"`
	}
	if err := httpx.DecodeJSON(w, r, &body); err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "invalid_body", "send {\"question\": \"...\"}")
		return
	}
	q := strings.TrimSpace(body.Question)
	if q == "" || utf8.RuneCountInString(q) > maxQuestion {
		httpx.WriteError(w, http.StatusUnprocessableEntity, "invalid_question",
			"ask a question of up to 1000 characters")
		return
	}
	if !h.limit.allow(user.ID, time.Now()) {
		httpx.WriteError(w, http.StatusTooManyRequests, "rate_limited",
			"that's a lot of questions; try again in a minute")
		return
	}
	if h.token == "" {
		httpx.WriteError(w, http.StatusServiceUnavailable, "ask_unavailable",
			"Ask isn't set up on this server (INTERNAL_TOKEN is missing)")
		return
	}

	payload, _ := json.Marshal(map[string]string{"question": q})
	req, err := http.NewRequestWithContext(r.Context(), http.MethodPost, h.upstream+"/ask",
		bytes.NewReader(payload))
	if err != nil {
		httpx.WriteError(w, http.StatusInternalServerError, "internal", "couldn't ask")
		return
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Internal-Token", h.token)
	req.Header.Set("X-User-Id", user.ID)
	resp, err := h.client.Do(req)
	if err != nil {
		httpx.WriteError(w, http.StatusServiceUnavailable, "ask_unavailable",
			"Ask isn't available right now; try again shortly")
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		httpx.WriteError(w, http.StatusBadGateway, "ask_failed", "Ask couldn't answer that")
		return
	}

	w.Header().Set("Content-Type", "application/x-ndjson")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	rc := http.NewResponseController(w)
	// Pass each event on as soon as it arrives.
	reader := bufio.NewReader(resp.Body)
	for {
		line, err := reader.ReadBytes('\n')
		if len(line) > 0 {
			if _, werr := w.Write(line); werr != nil {
				return
			}
			_ = rc.Flush()
		}
		if err != nil {
			return // io.EOF at the end, or the upstream went away mid-answer
		}
	}
}

// limiter allows n requests per window per key (a fixed window: simple and
// good enough for one API process).
type limiter struct {
	mu     sync.Mutex
	n      int
	window time.Duration
	seen   map[string]*bucket
}

type bucket struct {
	start time.Time
	count int
}

func newLimiter(n int, window time.Duration) *limiter {
	return &limiter{n: n, window: window, seen: map[string]*bucket{}}
}

func (l *limiter) allow(key string, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	b := l.seen[key]
	if b == nil || now.Sub(b.start) >= l.window {
		if len(l.seen) > 10_000 { // forget old windows now and then
			for k, v := range l.seen {
				if now.Sub(v.start) >= l.window {
					delete(l.seen, k)
				}
			}
		}
		l.seen[key] = &bucket{start: now, count: 1}
		return true
	}
	if b.count >= l.n {
		return false
	}
	b.count++
	return true
}
