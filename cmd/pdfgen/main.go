// Command pdfgen serves the HTML to PDF conversion API that replaces the pdf.co
// call in the n8n workflow.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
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
	healthcheck := flag.Bool("healthcheck", false, "probe the local /healthz endpoint and exit")
	flag.Parse()

	if *healthcheck {
		os.Exit(probe())
	}
	if err := run(); err != nil {
		slog.Error("pdfgen failed", "error", err)
		os.Exit(1)
	}
}

// probe asks the local health endpoint, so the container healthcheck needs no
// curl or wget in the image.
func probe() int {
	addr := os.Getenv("PDFGEN_ADDR")
	if addr == "" {
		addr = ":8080"
	}
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		fmt.Fprintf(os.Stderr, "healthcheck: PDFGEN_ADDR=%q: %v\n", addr, err)
		return 1
	}
	if host == "" || host == "0.0.0.0" || host == "::" {
		host = "127.0.0.1"
	}

	client := &http.Client{Timeout: 4 * time.Second}
	resp, err := client.Get("http://" + net.JoinHostPort(host, port) + "/healthz")
	if err != nil {
		fmt.Fprintf(os.Stderr, "healthcheck: %v\n", err)
		return 1
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)

	if resp.StatusCode != http.StatusOK {
		fmt.Fprintf(os.Stderr, "healthcheck: status %d\n", resp.StatusCode)
		return 1
	}
	return 0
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
