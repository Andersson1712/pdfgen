package pdfgen

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/remote"
)

// Renderer turns an HTML document into PDF bytes.
type Renderer interface {
	Render(ctx context.Context, html string, opts Options) ([]byte, error)
}

// ErrEngineClosed is returned by Render when the engine has been closed.
var ErrEngineClosed = errors.New("pdfgen: engine is closed")

// EngineConfig configures the Chromium process behind the engine.
type EngineConfig struct {
	// ChromePath is the Chromium binary to launch. When it is empty the
	// chromedp default lookup runs.
	ChromePath string
	// ChromeWSURL attaches to a remote DevTools endpoint instead of launching a
	// local Chromium.
	ChromeWSURL string
	// ChromeFlags are extra command line flags.
	ChromeFlags []string
	// NoSandbox adds --no-sandbox, which containers without a usable user
	// namespace sandbox need.
	NoSandbox bool
	// RenderTimeout bounds one render, including page load and printing.
	RenderTimeout time.Duration
	// AssetWait bounds the wait for external images and fonts. A timeout is
	// logged and does not fail the render.
	AssetWait time.Duration
	// Debug logs the Chromium DevTools traffic.
	Debug bool
}

func (c EngineConfig) withDefaults() EngineConfig {
	if c.RenderTimeout <= 0 {
		c.RenderTimeout = 30 * time.Second
	}
	if c.AssetWait < 0 {
		c.AssetWait = 0
	}
	return c
}

// Engine renders HTML with one shared Chromium process and one tab per render.
// It is safe for concurrent use; the caller bounds the concurrency.
type Engine struct {
	base context.Context
	cfg  EngineConfig
	log  *slog.Logger

	// mu guards the browser handles, and serializes the (rare) restart of a
	// Chromium process that died.
	mu            sync.Mutex
	allocCtx      context.Context
	allocCancel   context.CancelFunc
	browserCtx    context.Context
	browserCancel context.CancelFunc
	closed        bool
}

// NewEngine prepares an engine. Chromium starts with Start or with the first
// Render, whichever comes first.
func NewEngine(base context.Context, cfg EngineConfig, log *slog.Logger) *Engine {
	if base == nil {
		base = context.Background()
	}
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	return &Engine{base: base, cfg: cfg.withDefaults(), log: log}
}

// Start launches Chromium so the first request does not pay for it, and so a
// broken deployment fails at boot.
func (e *Engine) Start(ctx context.Context) error {
	_, err := e.browser(ctx)
	return err
}

// Healthy reports whether a live browser is attached.
func (e *Engine) Healthy() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return !e.closed && e.browserCtx != nil && e.browserCtx.Err() == nil
}

// Close stops the browser and makes later renders fail with ErrEngineClosed.
func (e *Engine) Close() error {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.closed = true
	e.stopLocked()
	return nil
}

// Render loads the HTML into a fresh tab, waits for its assets and prints it.
func (e *Engine) Render(ctx context.Context, html string, opts Options) ([]byte, error) {
	if err := opts.Validate(); err != nil {
		return nil, err
	}
	if strings.TrimSpace(html) == "" {
		return nil, errors.New("html is empty")
	}
	if ctx == nil {
		ctx = context.Background()
	}

	browserCtx, err := e.browser(ctx)
	if err != nil {
		return nil, err
	}

	tabCtx, tabCancel := chromedp.NewContext(browserCtx)
	defer tabCancel()
	tabCtx, timeoutCancel := context.WithTimeout(tabCtx, e.cfg.RenderTimeout)
	defer timeoutCancel()

	// A blank document guarantees a frame before the content is replaced.
	if _, err := chromedp.Run(tabCtx, chromedp.Navigate("about:blank")); err != nil {
		return nil, fmt.Errorf("opening a blank page: %w", err)
	}
	if err := chromedp.Do(tabCtx, setDocumentContent(html)); err != nil {
		return nil, fmt.Errorf("loading the HTML: %w", err)
	}
	if err := e.waitForAssets(tabCtx); err != nil {
		// A missing logo must not cost the caller its receipt: render anyway.
		e.log.Warn("assets did not load in time, printing the page as it is", "error", err)
	}

	buf, err := chromedp.Run(tabCtx, chromedp.PrintToPDF(printOptions(opts)...))
	if err != nil {
		return nil, fmt.Errorf("printing the page: %w", err)
	}
	if len(buf) == 0 {
		return nil, errors.New("chromium returned an empty PDF")
	}
	return buf, nil
}

// browser returns a live browser context, starting Chromium again when the
// previous process died.
func (e *Engine) browser(ctx context.Context) (context.Context, error) {
	e.mu.Lock()
	defer e.mu.Unlock()

	if e.closed {
		return nil, ErrEngineClosed
	}
	if e.browserCtx != nil && e.browserCtx.Err() == nil {
		return e.browserCtx, nil
	}
	e.stopLocked()

	allocCtx, allocCancel := e.newAllocator()
	browserCtx, browserCancel := chromedp.NewContext(allocCtx, e.contextOptions()...)

	// Any action starts the browser; this one does nothing else.
	if _, err := chromedp.Run(browserCtx, chromedp.Func(func(context.Context, *chromedp.Target) error { return nil })); err != nil {
		browserCancel()
		allocCancel()
		return nil, fmt.Errorf("starting chromium: %w", err)
	}

	e.allocCtx, e.allocCancel = allocCtx, allocCancel
	e.browserCtx, e.browserCancel = browserCtx, browserCancel
	e.log.Info("chromium started", "remote", e.cfg.ChromeWSURL != "", "path", e.cfg.ChromePath)
	return browserCtx, nil
}

func (e *Engine) newAllocator() (context.Context, context.CancelFunc) {
	if e.cfg.ChromeWSURL != "" {
		return remote.NewAllocator(e.base, e.cfg.ChromeWSURL)
	}

	opts := append([]chromedp.ExecAllocatorOption{}, chromedp.DefaultExecAllocatorOptions[:]...)
	opts = append(opts,
		chromedp.Flag("hide-scrollbars", true),
		chromedp.Flag("mute-audio", true),
		chromedp.Flag("disable-gpu", true),
	)
	if e.cfg.NoSandbox {
		opts = append(opts, chromedp.Flag("no-sandbox", true))
	}
	if e.cfg.ChromePath != "" {
		opts = append(opts, chromedp.ExecPath(e.cfg.ChromePath))
	}
	for _, flag := range e.cfg.ChromeFlags {
		if name, value, ok := strings.Cut(strings.TrimLeft(flag, "-"), "="); ok && name != "" {
			opts = append(opts, chromedp.Flag(name, value))
		}
	}
	return chromedp.NewExecAllocator(e.base, opts...)
}

func (e *Engine) contextOptions() []chromedp.ContextOption {
	if !e.cfg.Debug {
		return nil
	}
	return []chromedp.ContextOption{chromedp.WithLogf(func(format string, args ...any) {
		e.log.Debug("chromedp", "message", fmt.Sprintf(format, args...))
	})}
}

func (e *Engine) stopLocked() {
	if e.browserCancel != nil {
		e.browserCancel()
	}
	if e.allocCancel != nil {
		e.allocCancel()
	}
	e.browserCtx, e.browserCancel = nil, nil
	e.allocCtx, e.allocCancel = nil, nil
}

// assetsLoaded is true when the document finished loading, every image settled
// and the web fonts are ready.
const assetsLoaded = `document.readyState === "complete"` +
	` && Array.from(document.images).every(function (img) { return img.complete; })` +
	` && (document.fonts === undefined || document.fonts.status === "loaded")`

func (e *Engine) waitForAssets(ctx context.Context) error {
	if e.cfg.AssetWait <= 0 {
		return nil
	}
	_, err := chromedp.Run(ctx, chromedp.Poll[bool](assetsLoaded,
		chromedp.WithPollingInterval(100*time.Millisecond),
		chromedp.WithPollingTimeout(e.cfg.AssetWait),
	))
	return err
}

// setDocumentContent replaces the document of the main frame with the given
// HTML, which avoids the size limit of a data URL.
func setDocumentContent(html string) chromedp.Action[chromedp.Void] {
	return func(ctx context.Context, t *chromedp.Target) (chromedp.Void, error) {
		var void chromedp.Void

		tree, err := cdp.Call(ctx, t, page.GetFrameTree, cdp.Empty{})
		if err != nil {
			return void, fmt.Errorf("reading the frame tree: %w", err)
		}
		if tree.FrameTree == nil || tree.FrameTree.Frame == nil {
			return void, errors.New("the page has no root frame")
		}
		_, err = cdp.Call(ctx, t, page.SetDocumentContent, page.SetDocumentContentParams{
			FrameID: tree.FrameTree.Frame.ID,
			HTML:    html,
		})
		if err != nil {
			return void, err
		}
		return void, nil
	}
}

// printOptions maps the render options onto the DevTools print parameters.
func printOptions(o Options) []chromedp.PDFOption {
	opts := []chromedp.PDFOption{
		chromedp.PDFPaper(chromedp.PaperSize{Width: o.PaperSize.Width, Height: o.PaperSize.Height}),
		chromedp.PDFMargins(o.Margins.Top, o.Margins.Right, o.Margins.Bottom, o.Margins.Left),
	}
	if o.Scale != 0 {
		opts = append(opts, chromedp.PDFScale(o.Scale))
	}
	if o.Orientation == Landscape {
		opts = append(opts, chromedp.PDFLandscape())
	}
	if o.PrintBackground {
		opts = append(opts, chromedp.PDFPrintBackground())
	}
	if o.PreferCSSPageSize {
		opts = append(opts, chromedp.PDFPreferCSSPageSize())
	}
	return opts
}
