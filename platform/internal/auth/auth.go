// Package auth handles sign-up, login, sessions and password resets.
//
// Passwords are hashed with bcrypt. Session and reset tokens are random
// 256-bit values; only their SHA-256 hashes are stored.
package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"time"
)

type User struct {
	ID        string    `json:"id"`
	Email     string    `json:"email"`
	Name      *string   `json:"name"`
	CreatedAt time.Time `json:"created_at"`
}

type Session struct {
	Token     string    `json:"token"`
	ExpiresAt time.Time `json:"expires_at"`
}

var (
	ErrEmailTaken         = errors.New("email already registered")
	ErrInvalidCredentials = errors.New("invalid email or password")
	ErrInvalidToken       = errors.New("invalid or expired token")
	ErrNotFound           = errors.New("not found")
)

// ValidationError is a problem with one input field.
type ValidationError struct {
	Field   string
	Message string
}

func (e *ValidationError) Error() string { return e.Field + ": " + e.Message }

// Store is the persistence the auth service needs. PGStore implements it
// against Postgres; tests use an in-memory fake.
type Store interface {
	// CreateUser returns ErrEmailTaken if the email is already registered.
	CreateUser(ctx context.Context, email, passwordHash string, name *string) (User, error)
	// GetUserByEmail returns the user and their password hash, or ErrNotFound.
	GetUserByEmail(ctx context.Context, email string) (User, string, error)

	CreateSession(ctx context.Context, tokenHash []byte, userID string, expiresAt time.Time) error
	// GetSessionUser returns the session's user, or ErrNotFound if the
	// session doesn't exist or expired before now.
	GetSessionUser(ctx context.Context, tokenHash []byte, now time.Time) (User, error)
	DeleteSession(ctx context.Context, tokenHash []byte) error

	CreatePasswordReset(ctx context.Context, tokenHash []byte, userID string, expiresAt time.Time) error
	// ResetPassword atomically consumes the reset token, sets the new
	// password hash, voids the user's other reset tokens and deletes all
	// their sessions. Returns ErrInvalidToken if the token is unknown,
	// used or expired.
	ResetPassword(ctx context.Context, tokenHash []byte, newPasswordHash string, now time.Time) error
}

// Mailer sends auth emails.
type Mailer interface {
	SendPasswordReset(ctx context.Context, to, resetLink string) error
}

// newToken returns a random URL-safe token and the hash to store for it.
func newToken() (token string, hash []byte, err error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", nil, err
	}
	token = base64.RawURLEncoding.EncodeToString(b)
	return token, hashToken(token), nil
}

func hashToken(token string) []byte {
	sum := sha256.Sum256([]byte(token))
	return sum[:]
}
