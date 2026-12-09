package events

import (
	"context"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
)

// Listener LISTENs on its own connection (not the pool: a pooled connection
// goes back to others between queries, and LISTEN needs a session) and
// publishes each notification to the hub. It reconnects on failure; after a
// reconnect, clients are told to resync because events may have been missed.
type Listener struct {
	url string
	hub *Hub
}

func NewListener(databaseURL string, hub *Hub) *Listener {
	return &Listener{url: databaseURL, hub: hub}
}

// Run blocks until ctx is done.
func (l *Listener) Run(ctx context.Context) {
	backoff := time.Second
	first := true
	for ctx.Err() == nil {
		err := l.listen(ctx, func() {
			backoff = time.Second
			if !first {
				l.hub.Resync()
			}
			first = false
		})
		if ctx.Err() != nil {
			return
		}
		slog.Warn("events: listener lost its connection; retrying", "err", err, "in", backoff)
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
		backoff = min(backoff*2, 30*time.Second)
	}
}

func (l *Listener) listen(ctx context.Context, connected func()) error {
	conn, err := pgx.Connect(ctx, l.url)
	if err != nil {
		return err
	}
	defer conn.Close(context.WithoutCancel(ctx))
	if _, err := conn.Exec(ctx, "LISTEN "+Channel); err != nil {
		return err
	}
	connected()
	for {
		// Wake up now and then to ping, so a connection a proxy silently
		// dropped is noticed (and replaced) within minutes.
		waitCtx, cancel := context.WithTimeout(ctx, pingEvery)
		n, err := conn.WaitForNotification(waitCtx)
		cancel()
		switch {
		case err == nil:
			if e, ok := Parse(n.Payload); ok {
				l.hub.Publish(e)
			}
		case ctx.Err() == nil && waitCtx.Err() != nil:
			if err := conn.Ping(ctx); err != nil {
				return err
			}
		default:
			return err
		}
	}
}

const pingEvery = 2 * time.Minute
