package auth

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Amenacliff/recon/platform/internal/db"
)

// TestPGStore runs against a real, migrated Postgres. It's skipped unless
// TEST_DATABASE_URL is set. Point it at a throwaway database, never production.
func TestPGStore(t *testing.T) {
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("TEST_DATABASE_URL not set")
	}
	ctx := context.Background()
	pool, err := db.Connect(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close) // registered first so it runs last, after the row cleanup below
	store := NewPGStore(pool)

	email := fmt.Sprintf("pgtest-%d@example.com", time.Now().UnixNano())
	user, err := store.CreateUser(ctx, email, "hash-1", nil)
	if err != nil {
		t.Fatalf("create user: %v", err)
	}
	t.Cleanup(func() { pool.Exec(ctx, `DELETE FROM users WHERE id = $1`, user.ID) })

	if _, err := store.CreateUser(ctx, strings.ToUpper(email), "hash-2", nil); !errors.Is(err, ErrEmailTaken) {
		t.Fatalf("duplicate email (different case): err = %v, want ErrEmailTaken", err)
	}

	got, hash, err := store.GetUserByEmail(ctx, strings.ToUpper(email))
	if err != nil || got.ID != user.ID || hash != "hash-1" {
		t.Fatalf("get by email = %+v, %q, %v", got, hash, err)
	}
	if _, _, err := store.GetUserByEmail(ctx, "missing-"+email); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing user: err = %v", err)
	}

	now := time.Now()
	sessHash := hashToken("session-token-" + email)
	if err := store.CreateSession(ctx, sessHash, user.ID, now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if got, err := store.GetSessionUser(ctx, sessHash, now); err != nil || got.ID != user.ID {
		t.Fatalf("session user = %+v, %v", got, err)
	}
	if _, err := store.GetSessionUser(ctx, sessHash, now.Add(2*time.Hour)); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expired session: err = %v", err)
	}

	resetHash := hashToken("reset-token-" + email)
	if err := store.CreatePasswordReset(ctx, resetHash, user.ID, now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := store.ResetPassword(ctx, resetHash, "hash-new", now); err != nil {
		t.Fatalf("reset: %v", err)
	}
	if _, hash, _ := store.GetUserByEmail(ctx, email); hash != "hash-new" {
		t.Fatalf("password hash after reset = %q", hash)
	}
	if _, err := store.GetSessionUser(ctx, sessHash, now); !errors.Is(err, ErrNotFound) {
		t.Fatalf("session survived reset: err = %v", err)
	}
	if err := store.ResetPassword(ctx, resetHash, "hash-again", now); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("reused reset token: err = %v, want ErrInvalidToken", err)
	}
}
