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

	"github.com/Amenacliff/recon/platform/internal/ask"
	"github.com/Amenacliff/recon/platform/internal/auth"
	"github.com/Amenacliff/recon/platform/internal/config"
	"github.com/Amenacliff/recon/platform/internal/db"
	"github.com/Amenacliff/recon/platform/internal/documents"
	"github.com/Amenacliff/recon/platform/internal/events"
	"github.com/Amenacliff/recon/platform/internal/httpx"
	"github.com/Amenacliff/recon/platform/internal/reconciliation"
	"github.com/Amenacliff/recon/platform/internal/storage"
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
	if cfg.SupabaseURL == "" || cfg.SupabaseSecretKey == "" {
		return errors.New("SUPABASE_URL and SUPABASE_SECRET_KEY must be set")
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

	docSvc := documents.NewService(
		documents.NewPGStore(pool),
		storage.NewSupabase(cfg.SupabaseURL, cfg.SupabaseSecretKey, cfg.StorageBucket),
	)
	documents.NewHandler(docSvc).Register(mux, authHandler.RequireAuth)

	reviewSvc := reconciliation.NewService(reconciliation.NewPGStore(pool))
	reconciliation.NewHandler(reviewSvc).Register(mux, authHandler.RequireAuth)

	// Live updates: one LISTEN connection, fanned out to each user's tabs.
	ask.NewHandler(cfg.AskURL, cfg.InternalToken, 20).Register(mux, authHandler.RequireAuth)

	hub := events.NewHub()
	go events.NewListener(cfg.DatabaseURL, hub).Run(ctx)
	events.NewHandler(hub).Register(mux, authHandler.RequireAuth)

	srv := &http.Server{Addr: cfg.APIAddr, Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	srv.RegisterOnShutdown(hub.CloseAll)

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
