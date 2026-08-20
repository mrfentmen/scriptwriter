//go:build !js

package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"
)

// main is the native entrypoint: a plain HTTP server with graceful shutdown.
// The Workers build (worker_main.go, js+wasm) is the Cloudflare equivalent.
func main() {
	if err := run(); err != nil {
		fmt.Fprintf(os.Stderr, "Fatal: %v\n", err)
		os.Exit(1)
	}
}

func run() error {
	// Fail fast on a missing signing secret — a silently-defaulted secret is
	// how sessions get forged.
	secret := getenv("SCRIPTWRITER_SESSION_SECRET")
	if secret == "" {
		return errors.New("SCRIPTWRITER_SESSION_SECRET is required (set it to a long random string)")
	}
	sessionSecret = secret

	dbPath := getenv("SCRIPTWRITER_DB")
	if dbPath == "" {
		dbPath = "scriptwriter.db"
	}
	var err error
	store, err = openStore(dbPath)
	if err != nil {
		return err
	}
	defer store.Close()

	port := getenv("PORT")
	if port == "" {
		port = "8080"
	}

	logger := slog.New(slog.NewTextHandler(os.Stderr, nil))
	slog.SetDefault(logger)
	logger.Info("scriptwriter starting", "port", port, "db", dbPath,
		"version", appVersion(),
	)

	mux := newMux()
	server := &http.Server{
		Addr:              ":" + port,
		Handler:           withLogging(logger, mux),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	// Graceful shutdown: on SIGINT/SIGTERM (Ctrl+C, docker stop, systemd
	// stop) stop accepting connections and give in-flight saves up to 10s
	// to finish — never cut a writer's autosave mid-write.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	errCh := make(chan error, 1)
	go func() {
		errCh <- server.ListenAndServe()
	}()

	select {
	case err := <-errCh:
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			return err
		}
		return nil
	case <-ctx.Done():
		logger.Info("shutdown signal received, draining connections")
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := server.Shutdown(shutdownCtx); err != nil {
			return fmt.Errorf("graceful shutdown: %w", err)
		}
		return nil
	}
}
