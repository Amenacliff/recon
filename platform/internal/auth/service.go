package auth

import (
	"context"
	"errors"
	"fmt"
	"net/mail"
	"net/url"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"
)

const (
	minPasswordLen   = 8
	maxPasswordBytes = 72 // bcrypt ignores anything past 72 bytes
)

type Config struct {
	SessionTTL time.Duration // how long a login lasts
	ResetTTL   time.Duration // how long a reset link works
	ResetURL   string        // page the reset email links to; ?token=... is appended
	BcryptCost int
}

type Service struct {
	store     Store
	mailer    Mailer
	cfg       Config
	now       func() time.Time
	dummyHash []byte // compared against when the email is unknown, so timing doesn't reveal it
}

func NewService(store Store, mailer Mailer, cfg Config) *Service {
	if cfg.SessionTTL == 0 {
		cfg.SessionTTL = 7 * 24 * time.Hour
	}
	if cfg.ResetTTL == 0 {
		cfg.ResetTTL = time.Hour
	}
	if cfg.BcryptCost == 0 {
		cfg.BcryptCost = 12
	}
	dummy, err := bcrypt.GenerateFromPassword([]byte("recon-timing-dummy"), cfg.BcryptCost)
	if err != nil {
		panic(fmt.Sprintf("auth: bcrypt setup: %v", err))
	}
	return &Service{store: store, mailer: mailer, cfg: cfg, now: time.Now, dummyHash: dummy}
}

func (s *Service) Signup(ctx context.Context, email, password, name string) (User, Session, error) {
	email, err := normalizeEmail(email)
	if err != nil {
		return User{}, Session{}, err
	}
	if err := validatePassword(password); err != nil {
		return User{}, Session{}, err
	}

	hash, err := bcrypt.GenerateFromPassword([]byte(password), s.cfg.BcryptCost)
	if err != nil {
		return User{}, Session{}, fmt.Errorf("hash password: %w", err)
	}

	var namePtr *string
	if n := strings.TrimSpace(name); n != "" {
		namePtr = &n
	}

	user, err := s.store.CreateUser(ctx, email, string(hash), namePtr)
	if err != nil {
		return User{}, Session{}, err
	}
	sess, err := s.newSession(ctx, user.ID)
	return user, sess, err
}

func (s *Service) Login(ctx context.Context, email, password string) (User, Session, error) {
	email, err := normalizeEmail(email)
	if err != nil {
		return User{}, Session{}, ErrInvalidCredentials
	}

	user, hash, err := s.store.GetUserByEmail(ctx, email)
	if errors.Is(err, ErrNotFound) {
		_ = bcrypt.CompareHashAndPassword(s.dummyHash, []byte(password))
		return User{}, Session{}, ErrInvalidCredentials
	}
	if err != nil {
		return User{}, Session{}, err
	}

	if bcrypt.CompareHashAndPassword([]byte(hash), []byte(password)) != nil {
		return User{}, Session{}, ErrInvalidCredentials
	}
	sess, err := s.newSession(ctx, user.ID)
	return user, sess, err
}

// Authenticate returns the user a session token belongs to.
func (s *Service) Authenticate(ctx context.Context, token string) (User, error) {
	if token == "" {
		return User{}, ErrInvalidToken
	}
	user, err := s.store.GetSessionUser(ctx, hashToken(token), s.now())
	if errors.Is(err, ErrNotFound) {
		return User{}, ErrInvalidToken
	}
	return user, err
}

func (s *Service) Logout(ctx context.Context, token string) error {
	return s.store.DeleteSession(ctx, hashToken(token))
}

// ForgotPassword emails a reset link if the email is registered. It returns
// nil for unknown emails so callers can't use it to discover accounts.
func (s *Service) ForgotPassword(ctx context.Context, email string) error {
	email, err := normalizeEmail(email)
	if err != nil {
		return err
	}

	user, _, err := s.store.GetUserByEmail(ctx, email)
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}

	token, hash, err := newToken()
	if err != nil {
		return err
	}
	if err := s.store.CreatePasswordReset(ctx, hash, user.ID, s.now().Add(s.cfg.ResetTTL)); err != nil {
		return err
	}

	link := s.cfg.ResetURL + "?token=" + url.QueryEscape(token)
	return s.mailer.SendPasswordReset(ctx, user.Email, link)
}

// ResetPassword sets a new password using a token from ForgotPassword, and
// signs the user out everywhere.
func (s *Service) ResetPassword(ctx context.Context, token, newPassword string) error {
	if err := validatePassword(newPassword); err != nil {
		return err
	}
	if token == "" {
		return ErrInvalidToken
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(newPassword), s.cfg.BcryptCost)
	if err != nil {
		return fmt.Errorf("hash password: %w", err)
	}
	return s.store.ResetPassword(ctx, hashToken(token), string(hash), s.now())
}

func (s *Service) newSession(ctx context.Context, userID string) (Session, error) {
	token, hash, err := newToken()
	if err != nil {
		return Session{}, err
	}
	expires := s.now().Add(s.cfg.SessionTTL)
	if err := s.store.CreateSession(ctx, hash, userID, expires); err != nil {
		return Session{}, err
	}
	return Session{Token: token, ExpiresAt: expires}, nil
}

func normalizeEmail(raw string) (string, error) {
	email := strings.ToLower(strings.TrimSpace(raw))
	addr, err := mail.ParseAddress(email)
	if err != nil || addr.Address != email {
		return "", &ValidationError{Field: "email", Message: "must be a valid email address"}
	}
	return email, nil
}

func validatePassword(p string) error {
	if len([]rune(p)) < minPasswordLen {
		return &ValidationError{Field: "password", Message: fmt.Sprintf("must be at least %d characters", minPasswordLen)}
	}
	if len(p) > maxPasswordBytes {
		return &ValidationError{Field: "password", Message: fmt.Sprintf("must be at most %d bytes", maxPasswordBytes)}
	}
	return nil
}
