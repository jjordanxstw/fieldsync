// Command fieldsync-server runs the fieldsync sync API.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/jjordanxstw/fieldsync/server/internal/auth"
	"github.com/jjordanxstw/fieldsync/server/internal/config"
	"github.com/jjordanxstw/fieldsync/server/internal/hlc"
	"github.com/jjordanxstw/fieldsync/server/internal/httpapi"
	"github.com/jjordanxstw/fieldsync/server/internal/ratelimit"
	"github.com/jjordanxstw/fieldsync/server/internal/store"
	"github.com/jjordanxstw/fieldsync/server/internal/telemetry"
)

// version is the server version, set at build time with
// -ldflags "-X main.version=...".
var version = "dev"

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	err := run(logger, os.Args[1:])
	switch {
	case errors.Is(err, errUsage):
		os.Exit(2)
	case err != nil:
		logger.Error("server stopped", "error", err)
		os.Exit(1)
	}
}

func run(logger *slog.Logger, args []string) error {
	if len(args) > 0 && (args[0] == "help" || args[0] == "-h" || args[0] == "--help") {
		_, _ = fmt.Fprintln(os.Stdout, usage)
		return nil
	}
	serve := len(args) == 0 || (len(args) == 1 && args[0] == "serve")
	if !serve && !isAdminCommand(args) {
		_, _ = fmt.Fprintf(os.Stderr, "unknown command %q\n\n%s\n", strings.Join(args, " "), usage)
		return errUsage
	}
	cfg, err := config.FromEnv()
	if err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	db, err := store.Open(ctx, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	defer db.Close()
	if err := db.Migrate(ctx); err != nil {
		return err
	}
	if isAdminCommand(args) {
		return runAdmin(ctx, db, args, os.Stdout, os.Stderr, time.Now)
	}

	if cfg.TokenKey == nil {
		return config.ErrNoTokenKey
	}
	shutdownTracing, err := telemetry.Setup(ctx, cfg.TracingEnabled, version)
	if err != nil {
		return err
	}
	defer func() {
		flushCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := shutdownTracing(flushCtx); err != nil {
			logger.Warn("flush traces", "error", err)
		}
	}()
	if cfg.TracingEnabled {
		logger.Info("tracing enabled", "exporter", "otlp/http")
	}
	tokens, err := auth.NewSigner(cfg.TokenKey, cfg.TokenTTL, nil)
	if err != nil {
		return err
	}
	clock, err := hlc.NewClock("server", hlc.WithMaxDrift(cfg.MaxClockDrift))
	if err != nil {
		return err
	}

	srv := &http.Server{
		Addr:              cfg.Addr,
		Handler:           httpapi.NewHandler(logger, db, clock, tokens, handlerOptions(cfg)...),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      15 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		logger.Info("listening", "addr", cfg.Addr)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
		close(errCh)
	}()

	select {
	case err := <-errCh:
		return err
	case <-ctx.Done():
	}

	logger.Info("shutting down", "timeout", cfg.ShutdownTimeout)
	shutdownCtx, cancel := context.WithTimeout(context.Background(), cfg.ShutdownTimeout)
	defer cancel()
	return srv.Shutdown(shutdownCtx)
}

// handlerOptions turns the configuration into options for the HTTP handler.
func handlerOptions(cfg config.Config) []httpapi.Option {
	if cfg.AuthRatePerMinute == 0 {
		return nil
	}
	limiter := ratelimit.New(cfg.AuthRatePerMinute, nil)
	return []httpapi.Option{httpapi.WithAuthRateLimit(limiter, cfg.TrustedProxies)}
}
