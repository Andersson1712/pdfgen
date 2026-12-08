// Command pdfgen serves the HTML to PDF conversion API that replaces the pdf.co
// call in the n8n workflow.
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

	"pdfgen/internal/config"
	"pdfgen/internal/filestore"
	"pdfgen/internal/httpapi"
	"pdfgen/internal/pdfgen"
)

// version is set at build time with -ldflags "-X main.version=...".
var version = "dev"

func main() {
	if err := run(); err != nil {
		slog.Error("pdfgen failed", "error", err)
		os.Exit(1)
	}
}

func run() error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}

	log := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: cfg.LogLevel}))
	slog.SetDefault(log)
	log.Info("starting pdfgen", "version", version, "config", cfg)

	if cfg.APIKey == "" {
		log.Warn("PDFGEN_ALLOW_NO_AUTH is set: anyone who can reach this port can render arbitrary HTML")
	}
	if cfg.ChromeNoSandbox {
		log.Warn("chromium runs with --no-sandbox: set PDFGEN_CHROME_NO_SANDBOX=false when the platform allows the sandbox")
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	engine := pdfgen.NewEngine(ctx, pdfgen.EngineConfig{
		ChromePath:    cfg.ChromePath,
		ChromeWSURL:   cfg.ChromeWSURL,
		ChromeFlags:   cfg.ChromeFlags,
		NoSandbox:     cfg.ChromeNoSandbox,
		RenderTimeout: cfg.RenderTimeout,
		AssetWait:     cfg.AssetWait,
		Debug:         cfg.LogLevel == slog.LevelDebug,
	}, log)
	defer func() {
		if err := engine.Close(); err != nil {
			log.Warn("closing the pdf engine", "error", err)
		}
	}()

	startCtx, cancelStart := context.WithTimeout(ctx, time.Minute)
	err = engine.Start(startCtx)
	cancelStart()
	if err != nil {
		return fmt.Errorf("starting chromium: %w", err)
	}

	store := filestore.New(cfg.FileTTL, cfg.FileMaxBytes)
	go store.RunCleanup(ctx, cfg.FileTTL/2)

	api := httpapi.New(httpapi.Config{
		APIKey:         cfg.APIKey,
		MaxConcurrency: cfg.MaxConcurrency,
		MaxBodyBytes:   cfg.MaxBodyBytes,
		PublicBaseURL:  cfg.PublicBaseURL,
		Version:        version,
	}, engine, store, log)

	server := &http.Server{
		Addr:              cfg.Addr,
		Handler:           api.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      cfg.RenderTimeout + 15*time.Second,
		IdleTimeout:       2 * time.Minute,
		ErrorLog:          slog.NewLogLogger(log.Handler(), slog.LevelWarn),
	}

	serveErr := make(chan error, 1)
	go func() { serveErr <- server.ListenAndServe() }()
	log.Info("listening", "addr", cfg.Addr, "version", version)

	select {
	case err := <-serveErr:
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			return fmt.Errorf("serving on %s: %w", cfg.Addr, err)
		}
	case <-ctx.Done():
		log.Info("shutdown requested")
	}

	shutdownCtx, cancelShutdown := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancelShutdown()
	if err := server.Shutdown(shutdownCtx); err != nil {
		return fmt.Errorf("shutting down: %w", err)
	}
	log.Info("stopped", "version", version)
	return nil
}
