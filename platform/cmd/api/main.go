// Command api serves Recon's REST (and later GraphQL) API.
package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/Amenacliff/recon/platform/internal/auth"
	"github.com/Amenacliff/recon/platform/internal/config"
	"github.com/Amenacliff/recon/platform/internal/db"
	"github.com/Amenacliff/recon/platform/internal/httpx"
)

func main() {
	if err := run(); err != nil {
		slog.Error("api failed", "err", err)
		os.Exit(1)
	}
}

func run() error {
	cfg := config.Load()
	if cfg.DatabaseURL == "" {
		return errors.New("DATABASE_URL is not set")
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	pool, err := db.Connect(ctx, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	defer pool.Close()

	authSvc := auth.NewService(auth.NewPGStore(pool), auth.LogMailer{}, auth.Config{
		ResetURL: cfg.AppBaseURL + "/reset-password",
	})
	authHandler := auth.NewHandler(authSvc)

	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", httpx.Health)
	authHandler.Register(mux)
	// Next: /v1/documents routes, wrapped in authHandler.RequireAuth.

	srv := &http.Server{Addr: cfg.APIAddr, Handler: mux, ReadHeaderTimeout: 5 * time.Second}

	errCh := make(chan error, 1)
	go func() {
		slog.Info("api listening", "addr", cfg.APIAddr)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
	}()

	select {
	case err := <-errCh:
		return err
	case <-ctx.Done():
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	slog.Info("api stopping")
	return srv.Shutdown(shutdownCtx)
}
