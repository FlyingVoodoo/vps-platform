package main

import (
	"context"
	"errors"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/FlyingVoodoo/vps-platform/backend/internal/auth"
	"github.com/FlyingVoodoo/vps-platform/backend/internal/config"
	"github.com/FlyingVoodoo/vps-platform/backend/internal/database"
	"github.com/FlyingVoodoo/vps-platform/backend/internal/httpapi"
)

func main() {
	if err := run(); err != nil {
		log.Print(err)
		os.Exit(1)
	}
}

func run() error {
	cfg, err := config.Load(os.Getenv)
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	pool, err := database.Open(ctx, cfg.DatabaseURL, cfg.DBMaxConns, cfg.DBTimeout)
	if err != nil {
		return err
	}
	defer pool.Close()
	tokens, err := auth.NewTokens(cfg.JWTSecret, nil)
	if err != nil {
		return err
	}
	service, err := auth.NewService(database.AuthStore{DB: pool}, tokens)
	if err != nil {
		return errors.New("cannot initialize authentication")
	}
	authHTTP := httpapi.Auth{Service: service, Timeout: cfg.DBTimeout}
	srv := &http.Server{
		Addr: cfg.HTTPAddr, Handler: httpapi.NewRouter(pool, authHTTP, cfg.DBTimeout, database.Catalog{DB: pool}),
		ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second,
		WriteTimeout: 40 * time.Second, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 16 << 10,
	}
	done := make(chan error, 1)
	go func() { done <- srv.ListenAndServe() }()
	select {
	case err := <-done:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return errors.New("HTTP server failed")
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := srv.Shutdown(shutdownCtx); err != nil {
			_ = srv.Close()
			return errors.New("HTTP shutdown timed out")
		}
		return nil
	}
}
