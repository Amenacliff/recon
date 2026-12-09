package events

import (
	"fmt"
	"net/http"
	"time"

	"github.com/Amenacliff/recon/platform/internal/auth"
)

// Handler serves GET /v1/events: the signed-in user's live events as
// Server-Sent Events. Browsers can't add an Authorization header to
// EventSource, so the web app reads the stream with fetch.
type Handler struct {
	hub       *Hub
	heartbeat time.Duration
}

func NewHandler(hub *Hub) *Handler { return &Handler{hub: hub, heartbeat: 20 * time.Second} }

func (h *Handler) Register(mux *http.ServeMux, requireAuth func(http.Handler) http.Handler) {
	mux.Handle("GET /v1/events", requireAuth(http.HandlerFunc(h.stream)))
}

func (h *Handler) stream(w http.ResponseWriter, r *http.Request) {
	user, _ := auth.UserFromContext(r.Context())
	rc := http.NewResponseController(w)

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Accel-Buffering", "no") // don't let a proxy buffer it
	w.WriteHeader(http.StatusOK)

	sub := h.hub.Subscribe(user.ID)
	defer h.hub.Unsubscribe(sub)

	// Tell the client it's connected (it refetches, in case it missed
	// anything while disconnected) and how soon to retry if cut off.
	if _, err := fmt.Fprint(w, "retry: 3000\nevent: ready\ndata: {}\n\n"); err != nil {
		return
	}
	if err := rc.Flush(); err != nil {
		return
	}

	tick := time.NewTicker(h.heartbeat)
	defer tick.Stop()
	for {
		var err error
		select {
		case <-r.Context().Done():
			return
		case msg, ok := <-sub.C:
			if !ok {
				return // dropped for falling behind; the client reconnects
			}
			_, err = fmt.Fprintf(w, "data: %s\n\n", msg)
		case <-tick.C:
			_, err = fmt.Fprint(w, ": ping\n\n")
		}
		if err == nil {
			err = rc.Flush()
		}
		if err != nil {
			return
		}
	}
}
