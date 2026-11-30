package auth

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"
)

func newTestService(t *testing.T) (*Service, *memStore, *captureMailer) {
	t.Helper()
	store, mailer := newMemStore(), newCaptureMailer()
	svc := NewService(store, mailer, Config{
		ResetURL:   "http://app.test/reset-password",
		BcryptCost: bcrypt.MinCost, // fast tests; production uses 12
	})
	return svc, store, mailer
}

func TestSignupAndLogin(t *testing.T) {
	svc, _, _ := newTestService(t)
	ctx := context.Background()

	user, sess, err := svc.Signup(ctx, "  Ann@Example.com ", "correct-horse", "Ann")
	if err != nil {
		t.Fatalf("signup: %v", err)
	}
	if user.Email != "ann@example.com" {
		t.Errorf("email = %q, want normalised ann@example.com", user.Email)
	}
	if user.Name == nil || *user.Name != "Ann" {
		t.Errorf("name = %v, want Ann", user.Name)
	}
	if sess.Token == "" {
		t.Fatal("signup returned no session token")
	}

	if _, _, err := svc.Login(ctx, "ANN@example.com", "correct-horse"); err != nil {
		t.Fatalf("login with right password: %v", err)
	}
}

func TestSignupValidation(t *testing.T) {
	svc, _, _ := newTestService(t)
	ctx := context.Background()

	cases := []struct {
		name, email, password, field string
	}{
		{"bad email", "not-an-email", "correct-horse", "email"},
		{"display-name email", "Ann <ann@example.com>", "correct-horse", "email"},
		{"short password", "ann@example.com", "short", "password"},
		{"password over 72 bytes", "ann@example.com", strings.Repeat("a", 73), "password"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, _, err := svc.Signup(ctx, tc.email, tc.password, "")
			var vErr *ValidationError
			if !errors.As(err, &vErr) || vErr.Field != tc.field {
				t.Fatalf("err = %v, want validation error on %q", err, tc.field)
			}
		})
	}
}

func TestSignupDuplicateEmail(t *testing.T) {
	svc, _, _ := newTestService(t)
	ctx := context.Background()

	if _, _, err := svc.Signup(ctx, "ann@example.com", "correct-horse", ""); err != nil {
		t.Fatal(err)
	}
	_, _, err := svc.Signup(ctx, "ANN@example.com", "another-pass", "")
	if !errors.Is(err, ErrEmailTaken) {
		t.Fatalf("err = %v, want ErrEmailTaken", err)
	}
}

func TestLoginFailuresLookTheSame(t *testing.T) {
	svc, _, _ := newTestService(t)
	ctx := context.Background()
	if _, _, err := svc.Signup(ctx, "ann@example.com", "correct-horse", ""); err != nil {
		t.Fatal(err)
	}

	for name, email := range map[string]string{
		"wrong password": "ann@example.com",
		"unknown email":  "nobody@example.com",
		"malformed":      "nope",
	} {
		t.Run(name, func(t *testing.T) {
			_, _, err := svc.Login(ctx, email, "wrong-password")
			if !errors.Is(err, ErrInvalidCredentials) {
				t.Fatalf("err = %v, want ErrInvalidCredentials", err)
			}
		})
	}
}

func TestSessionLifecycle(t *testing.T) {
	svc, _, _ := newTestService(t)
	ctx := context.Background()

	user, sess, err := svc.Signup(ctx, "ann@example.com", "correct-horse", "")
	if err != nil {
		t.Fatal(err)
	}

	got, err := svc.Authenticate(ctx, sess.Token)
	if err != nil || got.ID != user.ID {
		t.Fatalf("authenticate = %v, %v; want user %s", got, err, user.ID)
	}

	if _, err := svc.Authenticate(ctx, "made-up-token"); !errors.Is(err, ErrInvalidToken) {
		t.Errorf("unknown token: err = %v, want ErrInvalidToken", err)
	}

	if err := svc.Logout(ctx, sess.Token); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Authenticate(ctx, sess.Token); !errors.Is(err, ErrInvalidToken) {
		t.Errorf("after logout: err = %v, want ErrInvalidToken", err)
	}
}

func TestSessionExpires(t *testing.T) {
	svc, _, _ := newTestService(t)
	ctx := context.Background()
	_, sess, err := svc.Signup(ctx, "ann@example.com", "correct-horse", "")
	if err != nil {
		t.Fatal(err)
	}

	svc.now = func() time.Time { return time.Now().Add(8 * 24 * time.Hour) } // past the 7-day TTL
	if _, err := svc.Authenticate(ctx, sess.Token); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("err = %v, want ErrInvalidToken for expired session", err)
	}
}

func TestForgotPasswordUnknownEmailSendsNothing(t *testing.T) {
	svc, _, mailer := newTestService(t)
	if err := svc.ForgotPassword(context.Background(), "nobody@example.com"); err != nil {
		t.Fatalf("err = %v, want nil (must not reveal unknown emails)", err)
	}
	if len(mailer.links) != 0 {
		t.Fatalf("sent %d emails, want 0", len(mailer.links))
	}
}

func TestPasswordReset(t *testing.T) {
	svc, _, mailer := newTestService(t)
	ctx := context.Background()

	_, oldSess, err := svc.Signup(ctx, "ann@example.com", "old-password", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.ForgotPassword(ctx, "Ann@Example.com"); err != nil {
		t.Fatal(err)
	}
	token := mailer.tokenFor("ann@example.com")
	if token == "" {
		t.Fatal("no reset email sent")
	}

	if err := svc.ResetPassword(ctx, token, "new-password"); err != nil {
		t.Fatalf("reset: %v", err)
	}

	if _, _, err := svc.Login(ctx, "ann@example.com", "old-password"); !errors.Is(err, ErrInvalidCredentials) {
		t.Errorf("old password still works: err = %v", err)
	}
	if _, _, err := svc.Login(ctx, "ann@example.com", "new-password"); err != nil {
		t.Errorf("new password: %v", err)
	}
	if _, err := svc.Authenticate(ctx, oldSess.Token); !errors.Is(err, ErrInvalidToken) {
		t.Errorf("session from before the reset still valid: err = %v", err)
	}
	if err := svc.ResetPassword(ctx, token, "third-password"); !errors.Is(err, ErrInvalidToken) {
		t.Errorf("token reused: err = %v, want ErrInvalidToken", err)
	}
}

func TestPasswordResetTokenExpires(t *testing.T) {
	svc, _, mailer := newTestService(t)
	ctx := context.Background()
	if _, _, err := svc.Signup(ctx, "ann@example.com", "old-password", ""); err != nil {
		t.Fatal(err)
	}
	if err := svc.ForgotPassword(ctx, "ann@example.com"); err != nil {
		t.Fatal(err)
	}

	svc.now = func() time.Time { return time.Now().Add(2 * time.Hour) } // past the 1-hour TTL
	err := svc.ResetPassword(ctx, mailer.tokenFor("ann@example.com"), "new-password")
	if !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("err = %v, want ErrInvalidToken", err)
	}
}
