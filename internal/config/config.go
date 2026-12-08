// Package config resolves the PDF service configuration from the environment.
package config

import (
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// Config is the runtime configuration of the service. Every value comes from the
// environment, so no credential or machine specific setting lives in the
// repository (spec S7).
type Config struct {
	// Addr is the listen address, for example ":8080".
	Addr string
	// APIKey authenticates callers through the x-api-key header.
	APIKey string
	// AllowNoAuth runs the service without an API key. Development only.
	AllowNoAuth bool
	// ChromePath is the Chromium binary to launch.
	ChromePath string
	// ChromeWSURL attaches to a remote DevTools endpoint instead of launching a
	// local Chromium. It takes precedence over ChromePath.
	ChromeWSURL string
	// ChromeFlags are extra Chromium command line flags.
	ChromeFlags []string
	// ChromeNoSandbox launches Chromium with --no-sandbox, which containers
	// without a usable user namespace sandbox require.
	ChromeNoSandbox bool
	// MaxConcurrency is the number of PDFs rendered at the same time.
	MaxConcurrency int
	// RenderTimeout bounds one render, including page load and printing.
	RenderTimeout time.Duration
	// AssetWait bounds the wait for external images and fonts.
	AssetWait time.Duration
	// MaxBodyBytes bounds the size of one request body.
	MaxBodyBytes int64
	// FileTTL is how long a generated PDF stays downloadable.
	FileTTL time.Duration
	// FileMaxBytes bounds the memory held by generated PDFs.
	FileMaxBytes int64
	// PublicBaseURL is the external base URL used to build download links. When
	// empty, the link is derived from the incoming request.
	PublicBaseURL string
	// LogLevel is the minimum level the service logs.
	LogLevel slog.Level
}

// Limits of the numeric settings, checked by Load.
const (
	minConcurrency     = 1
	maxConcurrency     = 1024
	minRenderTimeout   = time.Second
	maxRenderTimeout   = 5 * time.Minute
	maxAssetWait       = time.Minute
	minBodyBytes       = 1 << 10
	maxBodyBytes       = 64 << 20
	minFileTTL         = time.Minute
	maxFileTTL         = 24 * time.Hour
	minFileMaxBytes    = 1 << 20
	maxFileMaxBytes    = 8 << 30
	defaultConcurrency = 4
)

// Load reads and validates the configuration from the process environment.
func Load() (Config, error) {
	return load(os.Getenv)
}

// load is Load with an injectable environment, so tests do not mutate the
// process environment.
func load(getenv func(string) string) (Config, error) {
	c := Config{
		Addr:            valueOr(getenv, "PDFGEN_ADDR", ":8080"),
		APIKey:          strings.TrimSpace(getenv("PDFGEN_API_KEY")),
		ChromePath:      strings.TrimSpace(getenv("PDFGEN_CHROME_PATH")),
		ChromeWSURL:     strings.TrimSpace(getenv("PDFGEN_CHROME_WS_URL")),
		ChromeFlags:     strings.Fields(getenv("PDFGEN_CHROME_FLAGS")),
		ChromeNoSandbox: true,
		MaxConcurrency:  min(runtime.NumCPU(), defaultConcurrency),
		RenderTimeout:   30 * time.Second,
		AssetWait:       5 * time.Second,
		MaxBodyBytes:    5 << 20,
		FileTTL:         15 * time.Minute,
		FileMaxBytes:    256 << 20,
		PublicBaseURL:   strings.TrimSpace(getenv("PDFGEN_PUBLIC_BASE_URL")),
		LogLevel:        slog.LevelInfo,
	}

	var errs []error
	collect := func(err error) {
		if err != nil {
			errs = append(errs, err)
		}
	}
	collect(envBool(getenv, "PDFGEN_ALLOW_NO_AUTH", &c.AllowNoAuth))
	collect(envBool(getenv, "PDFGEN_CHROME_NO_SANDBOX", &c.ChromeNoSandbox))
	collect(envInt(getenv, "PDFGEN_MAX_CONCURRENCY", &c.MaxConcurrency))
	collect(envDuration(getenv, "PDFGEN_RENDER_TIMEOUT", &c.RenderTimeout))
	collect(envDuration(getenv, "PDFGEN_ASSET_WAIT", &c.AssetWait))
	collect(envInt64(getenv, "PDFGEN_MAX_BODY_BYTES", &c.MaxBodyBytes))
	collect(envDuration(getenv, "PDFGEN_FILE_TTL", &c.FileTTL))
	collect(envInt64(getenv, "PDFGEN_FILE_MAX_BYTES", &c.FileMaxBytes))
	collect(envLevel(getenv, "PDFGEN_LOG_LEVEL", &c.LogLevel))
	collect(c.validate())
	return c, joinErrors(errs)
}

func (c Config) validate() error {
	var errs []error
	if c.Addr == "" {
		errs = append(errs, fmt.Errorf("PDFGEN_ADDR must not be empty"))
	}
	if c.APIKey == "" && !c.AllowNoAuth {
		errs = append(errs, fmt.Errorf("PDFGEN_API_KEY is required: set it, or set PDFGEN_ALLOW_NO_AUTH=true for development"))
	}
	if c.MaxConcurrency < minConcurrency || c.MaxConcurrency > maxConcurrency {
		errs = append(errs, fmt.Errorf("PDFGEN_MAX_CONCURRENCY=%d: want %d..%d", c.MaxConcurrency, minConcurrency, maxConcurrency))
	}
	if c.RenderTimeout < minRenderTimeout || c.RenderTimeout > maxRenderTimeout {
		errs = append(errs, fmt.Errorf("PDFGEN_RENDER_TIMEOUT=%s: want %s..%s", c.RenderTimeout, minRenderTimeout, maxRenderTimeout))
	}
	if c.AssetWait < 0 || c.AssetWait > maxAssetWait {
		errs = append(errs, fmt.Errorf("PDFGEN_ASSET_WAIT=%s: want 0..%s", c.AssetWait, maxAssetWait))
	}
	if c.AssetWait > c.RenderTimeout {
		errs = append(errs, fmt.Errorf("PDFGEN_ASSET_WAIT=%s must not exceed PDFGEN_RENDER_TIMEOUT=%s", c.AssetWait, c.RenderTimeout))
	}
	if c.MaxBodyBytes < minBodyBytes || c.MaxBodyBytes > maxBodyBytes {
		errs = append(errs, fmt.Errorf("PDFGEN_MAX_BODY_BYTES=%d: want %d..%d", c.MaxBodyBytes, minBodyBytes, maxBodyBytes))
	}
	if c.FileTTL < minFileTTL || c.FileTTL > maxFileTTL {
		errs = append(errs, fmt.Errorf("PDFGEN_FILE_TTL=%s: want %s..%s", c.FileTTL, minFileTTL, maxFileTTL))
	}
	if c.FileMaxBytes < minFileMaxBytes || c.FileMaxBytes > maxFileMaxBytes {
		errs = append(errs, fmt.Errorf("PDFGEN_FILE_MAX_BYTES=%d: want %d..%d", c.FileMaxBytes, minFileMaxBytes, maxFileMaxBytes))
	}
	if c.PublicBaseURL != "" {
		u, err := url.Parse(c.PublicBaseURL)
		switch {
		case err != nil:
			errs = append(errs, fmt.Errorf("PDFGEN_PUBLIC_BASE_URL=%q: %w", c.PublicBaseURL, err))
		case u.Scheme != "http" && u.Scheme != "https":
			errs = append(errs, fmt.Errorf("PDFGEN_PUBLIC_BASE_URL=%q: want an http or https URL", c.PublicBaseURL))
		case u.Host == "":
			errs = append(errs, fmt.Errorf("PDFGEN_PUBLIC_BASE_URL=%q: want a host", c.PublicBaseURL))
		}
	}
	if c.ChromeWSURL != "" {
		if !strings.HasPrefix(c.ChromeWSURL, "ws://") && !strings.HasPrefix(c.ChromeWSURL, "wss://") {
			errs = append(errs, fmt.Errorf("PDFGEN_CHROME_WS_URL=%q: want a ws:// or wss:// URL", c.ChromeWSURL))
		}
	}
	return joinErrors(errs)
}

// LogValue keeps the API key out of the logs.
func (c Config) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("addr", c.Addr),
		slog.Bool("auth_enabled", c.APIKey != ""),
		slog.String("chrome_path", c.ChromePath),
		slog.Bool("chrome_remote", c.ChromeWSURL != ""),
		slog.Bool("chrome_no_sandbox", c.ChromeNoSandbox),
		slog.Int("max_concurrency", c.MaxConcurrency),
		slog.Duration("render_timeout", c.RenderTimeout),
		slog.Duration("asset_wait", c.AssetWait),
		slog.Int64("max_body_bytes", c.MaxBodyBytes),
		slog.Duration("file_ttl", c.FileTTL),
		slog.Int64("file_max_bytes", c.FileMaxBytes),
		slog.String("public_base_url", c.PublicBaseURL),
		slog.String("log_level", c.LogLevel.String()),
	)
}

func valueOr(getenv func(string) string, name, fallback string) string {
	if v := strings.TrimSpace(getenv(name)); v != "" {
		return v
	}
	return fallback
}

func envBool(getenv func(string) string, name string, dst *bool) error {
	raw := strings.TrimSpace(getenv(name))
	if raw == "" {
		return nil
	}
	v, err := strconv.ParseBool(strings.ToLower(raw))
	if err != nil {
		return fmt.Errorf("%s=%q: want a boolean", name, raw)
	}
	*dst = v
	return nil
}

func envInt(getenv func(string) string, name string, dst *int) error {
	raw := strings.TrimSpace(getenv(name))
	if raw == "" {
		return nil
	}
	v, err := strconv.Atoi(raw)
	if err != nil {
		return fmt.Errorf("%s=%q: want an integer", name, raw)
	}
	*dst = v
	return nil
}

func envInt64(getenv func(string) string, name string, dst *int64) error {
	raw := strings.TrimSpace(getenv(name))
	if raw == "" {
		return nil
	}
	v, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		return fmt.Errorf("%s=%q: want an integer", name, raw)
	}
	*dst = v
	return nil
}

func envDuration(getenv func(string) string, name string, dst *time.Duration) error {
	raw := strings.TrimSpace(getenv(name))
	if raw == "" {
		return nil
	}
	v, err := time.ParseDuration(raw)
	if err != nil {
		return fmt.Errorf("%s=%q: want a duration such as 30s or 15m", name, raw)
	}
	*dst = v
	return nil
}

func envLevel(getenv func(string) string, name string, dst *slog.Level) error {
	raw := strings.TrimSpace(getenv(name))
	if raw == "" {
		return nil
	}
	var level slog.Level
	if err := level.UnmarshalText([]byte(strings.ToUpper(raw))); err != nil {
		return fmt.Errorf("%s=%q: want debug, info, warn or error", name, raw)
	}
	*dst = level
	return nil
}

func joinErrors(errs []error) error {
	switch len(errs) {
	case 0:
		return nil
	case 1:
		return errs[0]
	}
	msgs := make([]string, len(errs))
	for i, err := range errs {
		msgs[i] = err.Error()
	}
	return fmt.Errorf("invalid configuration: %s", strings.Join(msgs, "; "))
}
