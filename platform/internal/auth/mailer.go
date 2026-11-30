package auth

import (
	"context"
	"log/slog"
)

// LogMailer writes emails to the log instead of sending them. Development
// only: anyone who can read the logs can use the reset links.
type LogMailer struct{}

func (LogMailer) SendPasswordReset(_ context.Context, to, resetLink string) error {
	slog.Info("password reset email (not sent: LogMailer)", "to", to, "link", resetLink)
	return nil
}
