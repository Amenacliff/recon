// Package events streams live changes to the web app.
//
// Postgres sends a NOTIFY on recon_events whenever something a person would
// see changes (migration 00016), and the reconciliation agent sends one per
// step it takes. Listener holds one connection that LISTENs, Hub hands each
// notification to the browser tabs of the user it belongs to, and Handler
// serves them as Server-Sent Events on GET /v1/events.
//
// Events say what changed, not the new data: clients refetch from the API,
// which stays the one source of truth.
package events

import (
	"encoding/json"
	"log/slog"
	"sync"
)

// Channel is the Postgres NOTIFY channel.
const Channel = "recon_events"

// Event is one notification, passed through to the browser as it came.
type Event struct {
	UserID  string
	Payload []byte // JSON: {"user_id", "type", ...}
}

// Parse reads a NOTIFY payload. ok is false for anything without a user.
func Parse(payload string) (Event, bool) {
	var p struct {
		UserID string `json:"user_id"`
	}
	if err := json.Unmarshal([]byte(payload), &p); err != nil || p.UserID == "" {
		return Event{}, false
	}
	return Event{UserID: p.UserID, Payload: []byte(payload)}, true
}

// resync tells clients they may have missed events and should refetch.
var resync = []byte(`{"type":"resync"}`)

// subBuffer is how many events a slow tab may fall behind before it is
// dropped (it reconnects and refetches).
const subBuffer = 64

// Hub fans events out to subscribers, by user.
type Hub struct {
	mu   sync.Mutex
	subs map[string]map[*Sub]struct{}
}

func NewHub() *Hub { return &Hub{subs: map[string]map[*Sub]struct{}{}} }

// Sub is one open stream. C is closed when the hub drops it.
type Sub struct {
	C      chan []byte
	userID string
	closed bool
}

func (h *Hub) Subscribe(userID string) *Sub {
	s := &Sub{C: make(chan []byte, subBuffer), userID: userID}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.subs[userID] == nil {
		h.subs[userID] = map[*Sub]struct{}{}
	}
	h.subs[userID][s] = struct{}{}
	return s
}

func (h *Hub) Unsubscribe(s *Sub) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.remove(s)
}

func (h *Hub) remove(s *Sub) {
	if s.closed {
		return
	}
	s.closed = true
	close(s.C)
	delete(h.subs[s.userID], s)
	if len(h.subs[s.userID]) == 0 {
		delete(h.subs, s.userID)
	}
}

// Publish sends e to its user's subscribers. A subscriber whose buffer is
// full is dropped rather than blocking everyone else.
func (h *Hub) Publish(e Event) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for s := range h.subs[e.UserID] {
		select {
		case s.C <- e.Payload:
		default:
			slog.Warn("events: dropping a slow subscriber", "user", e.UserID)
			h.remove(s)
		}
	}
}

// Resync tells every subscriber to refetch (after the listener reconnects).
func (h *Hub) Resync() {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, subs := range h.subs {
		for s := range subs {
			select {
			case s.C <- resync:
			default:
				h.remove(s)
			}
		}
	}
}

// CloseAll ends every stream, so a server shutdown isn't held up by them.
func (h *Hub) CloseAll() {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, subs := range h.subs {
		for s := range subs {
			h.remove(s)
		}
	}
}

// Subscribers counts open streams (for tests and logs).
func (h *Hub) Subscribers() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	n := 0
	for _, subs := range h.subs {
		n += len(subs)
	}
	return n
}
