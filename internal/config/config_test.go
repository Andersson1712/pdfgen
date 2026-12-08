package config

import (
	"log/slog"
	"strings"
	"testing"
	"time"
)

func envFrom(values map[string]string) func(string) string {
	return func(name string) string { return values[name] }
}

func TestLoadDefaults(t *testing.T) {
	c, err := load(envFrom(map[string]string{"PDFGEN_API_KEY": "k"}))
	if err != nil {
		t.Fatalf("load: %v", err)
	}

	if c.Addr != ":8080" {
		t.Errorf("Addr = %q, want %q", c.Addr, ":8080")
	}
	if c.APIKey != "k" {
		t.Errorf("APIKey = %q, want %q", c.APIKey, "k")
	}
	if c.AllowNoAuth {
		t.Error("AllowNoAuth = true, want false")
	}
	if !c.ChromeNoSandbox {
		t.Error("ChromeNoSandbox = false, want true in containers")
	}
	if c.MaxConcurrency < 1 {
		t.Errorf("MaxConcurrency = %d, want at least 1", c.MaxConcurrency)
	}
	if c.RenderTimeout != 30*time.Second {
		t.Errorf("RenderTimeout = %s, want 30s", c.RenderTimeout)
	}
	if c.AssetWait != 5*time.Second {
		t.Errorf("AssetWait = %s, want 5s", c.AssetWait)
	}
	if c.MaxBodyBytes != 5<<20 {
		t.Errorf("MaxBodyBytes = %d, want %d", c.MaxBodyBytes, 5<<20)
	}
	if c.FileTTL != 15*time.Minute {
		t.Errorf("FileTTL = %s, want 15m", c.FileTTL)
	}
	if c.FileMaxBytes != 256<<20 {
		t.Errorf("FileMaxBytes = %d, want %d", c.FileMaxBytes, 256<<20)
	}
	if c.LogLevel != slog.LevelInfo {
		t.Errorf("LogLevel = %s, want INFO", c.LogLevel)
	}
	if len(c.ChromeFlags) != 0 {
		t.Errorf("ChromeFlags = %v, want empty", c.ChromeFlags)
	}
}

func TestLoadOverrides(t *testing.T) {
	c, err := load(envFrom(map[string]string{
		"PDFGEN_ADDR":              "127.0.0.1:9999",
		"PDFGEN_API_KEY":           "  secret  ",
		"PDFGEN_CHROME_PATH":       "/usr/bin/chromium",
		"PDFGEN_CHROME_FLAGS":      "--lang=es --font-render-hinting=none",
		"PDFGEN_CHROME_NO_SANDBOX": "false",
		"PDFGEN_MAX_CONCURRENCY":   "2",
		"PDFGEN_RENDER_TIMEOUT":    "45s",
		"PDFGEN_ASSET_WAIT":        "2s",
		"PDFGEN_MAX_BODY_BYTES":    "1048576",
		"PDFGEN_FILE_TTL":          "1h",
		"PDFGEN_FILE_MAX_BYTES":    "10485760",
		"PDFGEN_PUBLIC_BASE_URL":   "https://pdf.example.com",
		"PDFGEN_LOG_LEVEL":         "debug",
	}))
	if err != nil {
		t.Fatalf("load: %v", err)
	}

	if c.Addr != "127.0.0.1:9999" {
		t.Errorf("Addr = %q", c.Addr)
	}
	if c.APIKey != "secret" {
		t.Errorf("APIKey = %q, want trimmed %q", c.APIKey, "secret")
	}
	if c.ChromePath != "/usr/bin/chromium" {
		t.Errorf("ChromePath = %q", c.ChromePath)
	}
	if got, want := strings.Join(c.ChromeFlags, " "), "--lang=es --font-render-hinting=none"; got != want {
		t.Errorf("ChromeFlags = %q, want %q", got, want)
	}
	if c.ChromeNoSandbox {
		t.Error("ChromeNoSandbox = true, want false")
	}
	if c.MaxConcurrency != 2 {
		t.Errorf("MaxConcurrency = %d, want 2", c.MaxConcurrency)
	}
	if c.RenderTimeout != 45*time.Second {
		t.Errorf("RenderTimeout = %s, want 45s", c.RenderTimeout)
	}
	if c.AssetWait != 2*time.Second {
		t.Errorf("AssetWait = %s, want 2s", c.AssetWait)
	}
	if c.MaxBodyBytes != 1<<20 {
		t.Errorf("MaxBodyBytes = %d, want %d", c.MaxBodyBytes, 1<<20)
	}
	if c.FileTTL != time.Hour {
		t.Errorf("FileTTL = %s, want 1h", c.FileTTL)
	}
	if c.FileMaxBytes != 10<<20 {
		t.Errorf("FileMaxBytes = %d, want %d", c.FileMaxBytes, 10<<20)
	}
	if c.PublicBaseURL != "https://pdf.example.com" {
		t.Errorf("PublicBaseURL = %q", c.PublicBaseURL)
	}
	if c.LogLevel != slog.LevelDebug {
		t.Errorf("LogLevel = %s, want DEBUG", c.LogLevel)
	}
}

func TestLoadRequiresAPIKeyUnlessAllowed(t *testing.T) {
	if _, err := load(envFrom(nil)); err == nil {
		t.Fatal("load without PDFGEN_API_KEY: want an error")
	} else if !strings.Contains(err.Error(), "PDFGEN_API_KEY") {
		t.Errorf("error = %v, want it to name PDFGEN_API_KEY", err)
	}

	if _, err := load(envFrom(map[string]string{"PDFGEN_ALLOW_NO_AUTH": "true"})); err != nil {
		t.Fatalf("load with PDFGEN_ALLOW_NO_AUTH=true: %v", err)
	}
}

func TestLoadRejectsInvalidValues(t *testing.T) {
	tests := []struct {
		name string
		env  map[string]string
		want string
	}{
		{"non boolean", map[string]string{"PDFGEN_ALLOW_NO_AUTH": "yes please"}, "PDFGEN_ALLOW_NO_AUTH"},
		{"non integer", map[string]string{"PDFGEN_MAX_CONCURRENCY": "two"}, "PDFGEN_MAX_CONCURRENCY"},
		{"concurrency zero", map[string]string{"PDFGEN_MAX_CONCURRENCY": "0"}, "PDFGEN_MAX_CONCURRENCY"},
		{"concurrency too large", map[string]string{"PDFGEN_MAX_CONCURRENCY": "5000"}, "PDFGEN_MAX_CONCURRENCY"},
		{"non duration", map[string]string{"PDFGEN_RENDER_TIMEOUT": "30"}, "PDFGEN_RENDER_TIMEOUT"},
		{"render timeout too small", map[string]string{"PDFGEN_RENDER_TIMEOUT": "100ms"}, "PDFGEN_RENDER_TIMEOUT"},
		{"asset wait above render timeout", map[string]string{"PDFGEN_ASSET_WAIT": "60s", "PDFGEN_RENDER_TIMEOUT": "30s"}, "PDFGEN_ASSET_WAIT"},
		{"negative asset wait", map[string]string{"PDFGEN_ASSET_WAIT": "-1s"}, "PDFGEN_ASSET_WAIT"},
		{"body too small", map[string]string{"PDFGEN_MAX_BODY_BYTES": "10"}, "PDFGEN_MAX_BODY_BYTES"},
		{"file ttl too small", map[string]string{"PDFGEN_FILE_TTL": "1s"}, "PDFGEN_FILE_TTL"},
		{"file max bytes too small", map[string]string{"PDFGEN_FILE_MAX_BYTES": "10"}, "PDFGEN_FILE_MAX_BYTES"},
		{"base url without scheme", map[string]string{"PDFGEN_PUBLIC_BASE_URL": "pdf.example.com"}, "PDFGEN_PUBLIC_BASE_URL"},
		{"base url with ftp scheme", map[string]string{"PDFGEN_PUBLIC_BASE_URL": "ftp://pdf.example.com"}, "PDFGEN_PUBLIC_BASE_URL"},
		{"ws url with http scheme", map[string]string{"PDFGEN_CHROME_WS_URL": "http://chrome:9222"}, "PDFGEN_CHROME_WS_URL"},
		{"log level unknown", map[string]string{"PDFGEN_LOG_LEVEL": "verbose"}, "PDFGEN_LOG_LEVEL"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.env["PDFGEN_API_KEY"] = "k"
			_, err := load(envFrom(tt.env))
			if err == nil {
				t.Fatalf("load(%v): want an error", tt.env)
			}
			if tt.want != "" && !strings.Contains(err.Error(), tt.want) {
				t.Errorf("error = %v, want it to name %s", err, tt.want)
			}
		})
	}
}

func TestLoadReportsEveryError(t *testing.T) {
	_, err := load(envFrom(map[string]string{
		"PDFGEN_MAX_CONCURRENCY": "0",
		"PDFGEN_FILE_TTL":        "1s",
	}))
	if err == nil {
		t.Fatal("load: want an error")
	}
	for _, want := range []string{"PDFGEN_API_KEY", "PDFGEN_MAX_CONCURRENCY", "PDFGEN_FILE_TTL"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error = %v, want it to name %s", err, want)
		}
	}
}

func TestLogValueHidesAPIKey(t *testing.T) {
	c := Config{Addr: ":8080", APIKey: "super-secret"}
	if got := c.LogValue().String(); strings.Contains(got, "super-secret") {
		t.Errorf("LogValue() = %s, must not contain the API key", got)
	}
}
