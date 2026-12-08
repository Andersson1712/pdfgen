package pdfgen

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"testing"
	"time"

	"github.com/chromedp/cdproto/page"
)

func TestPrintOptions(t *testing.T) {
	opts := Options{
		Name:              "Comprobante.pdf",
		PaperSize:         A4,
		Orientation:       Landscape,
		Margins:           Margins{Top: 0.5, Right: 0.25, Bottom: 0.5, Left: 0.25},
		PrintBackground:   true,
		PreferCSSPageSize: true,
		Scale:             0.9,
	}

	var params page.PrintToPDFParams
	for _, apply := range printOptions(opts) {
		apply(&params)
	}

	if params.PaperWidth != A4.Width || params.PaperHeight != A4.Height {
		t.Errorf("paper = %.2fx%.2f, want %.2fx%.2f", params.PaperWidth, params.PaperHeight, A4.Width, A4.Height)
	}
	if params.Landscape == nil || !*params.Landscape {
		t.Errorf("landscape = %v, want true", params.Landscape)
	}
	if params.PrintBackground == nil || !*params.PrintBackground {
		t.Errorf("printBackground = %v, want true", params.PrintBackground)
	}
	if params.PreferCSSPageSize == nil || !*params.PreferCSSPageSize {
		t.Errorf("preferCSSPageSize = %v, want true", params.PreferCSSPageSize)
	}
	if params.Scale != 0.9 {
		t.Errorf("scale = %v, want 0.9", params.Scale)
	}
	for name, got := range map[string]*float64{
		"top":    params.MarginTop,
		"right":  params.MarginRight,
		"bottom": params.MarginBottom,
		"left":   params.MarginLeft,
	} {
		if got == nil {
			t.Errorf("%s margin = nil, want a value", name)
		}
	}
	if params.MarginTop == nil || *params.MarginTop != 0.5 {
		t.Errorf("top margin = %v, want 0.5", params.MarginTop)
	}
	if params.MarginLeft == nil || *params.MarginLeft != 0.25 {
		t.Errorf("left margin = %v, want 0.25", params.MarginLeft)
	}
}

func TestPrintOptionsDefaults(t *testing.T) {
	var params page.PrintToPDFParams
	for _, apply := range printOptions(DefaultOptions()) {
		apply(&params)
	}

	if params.PaperWidth != Letter.Width || params.PaperHeight != Letter.Height {
		t.Errorf("paper = %.2fx%.2f, want Letter %.2fx%.2f", params.PaperWidth, params.PaperHeight, Letter.Width, Letter.Height)
	}
	if params.Landscape != nil && *params.Landscape {
		t.Error("landscape = true, want false")
	}
	if params.PrintBackground != nil && *params.PrintBackground {
		t.Error("printBackground = true, want false")
	}
	if params.PreferCSSPageSize != nil && *params.PreferCSSPageSize {
		t.Error("preferCSSPageSize = true, want false")
	}
	if params.Scale != 0 {
		t.Errorf("scale = %v, want the browser default 0", params.Scale)
	}
	// Zero margins must be sent explicitly: the browser default is 1cm.
	if params.MarginTop == nil || *params.MarginTop != 0 {
		t.Errorf("top margin = %v, want an explicit 0", params.MarginTop)
	}
}

func TestRenderRejectsBadInputWithoutABrowser(t *testing.T) {
	engine := NewEngine(context.Background(), EngineConfig{}, nil)
	t.Cleanup(func() { engine.Close() })

	if _, err := engine.Render(context.Background(), "   ", DefaultOptions()); err == nil {
		t.Error("Render with empty HTML: want an error")
	}

	bad := DefaultOptions()
	bad.PaperSize = PaperSize{}
	if _, err := engine.Render(context.Background(), "<html></html>", bad); err == nil {
		t.Error("Render with an invalid paper size: want an error")
	}
}

func TestRenderAfterClose(t *testing.T) {
	engine := NewEngine(context.Background(), EngineConfig{}, nil)
	if err := engine.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if engine.Healthy() {
		t.Error("Healthy() = true after Close")
	}
	if _, err := engine.Render(context.Background(), "<html></html>", DefaultOptions()); !errors.Is(err, ErrEngineClosed) {
		t.Errorf("Render after Close = %v, want ErrEngineClosed", err)
	}
}

// requireChromium skips the test unless a real render was asked for and a
// Chromium binary is available.
func requireChromium(t *testing.T) string {
	t.Helper()
	if testing.Short() {
		t.Skip("rendering with Chromium is skipped in short mode")
	}
	if env := os.Getenv("PDFGEN_INTEGRATION"); env != "1" {
		t.Skip("set PDFGEN_INTEGRATION=1 to render with a real Chromium")
	}
	if path := os.Getenv("PDFGEN_CHROME_PATH"); path != "" {
		return path
	}
	for _, candidate := range []string{"chromium", "chromium-browser", "google-chrome", "google-chrome-stable", "chrome"} {
		if path, err := exec.LookPath(candidate); err == nil {
			return path
		}
	}
	t.Skip("no Chromium found: set PDFGEN_CHROME_PATH")
	return ""
}

func newTestEngine(t *testing.T, chromePath string) *Engine {
	t.Helper()
	engine := NewEngine(context.Background(), EngineConfig{
		ChromePath:    chromePath,
		NoSandbox:     true,
		RenderTimeout: 60 * time.Second,
		AssetWait:     3 * time.Second,
	}, nil)
	t.Cleanup(func() {
		if err := engine.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	})
	if err := engine.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	if !engine.Healthy() {
		t.Fatal("Healthy() = false right after Start")
	}
	return engine
}

func TestRenderIntegrationSimpleDocument(t *testing.T) {
	engine := newTestEngine(t, requireChromium(t))

	pdf, err := engine.Render(context.Background(),
		`<!DOCTYPE html><html><body><h1>Hola</h1><p>Comprobante</p></body></html>`,
		DefaultOptions())
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	assertPDF(t, pdf)
}

func TestRenderIntegrationRectangleOptions(t *testing.T) {
	engine := newTestEngine(t, requireChromium(t))

	landscape := DefaultOptions()
	landscape.PaperSize = A4
	landscape.Orientation = Landscape

	pdf, err := engine.Render(context.Background(),
		`<!DOCTYPE html><html><body><h1>Apaisado</h1></body></html>`, landscape)
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	assertPDF(t, pdf)

	width, height := mediaBox(t, pdf)
	if width <= height {
		t.Errorf("media box = %.2fx%.2f, want a wider than tall A4 landscape page", width, height)
	}
	// A4 is 8.27x11.69 inches, which is 595x842 points.
	if !nearly(width, 841.9, 3) || !nearly(height, 595.3, 3) {
		t.Errorf("media box = %.2fx%.2f, want about 841.9x595.3 points", width, height)
	}
}

func TestRenderIntegrationReceiptTemplate(t *testing.T) {
	engine := newTestEngine(t, requireChromium(t))

	fixture := filepath.Join("..", "..", "testdata", "comprobante-pago.html")
	html := readFile(t, fixture)

	opts := DefaultOptions()
	opts.Name = "Comprobante de Pago.pdf"
	opts.Margins = Margins{5.0 / 96, 5.0 / 96, 5.0 / 96, 5.0 / 96}
	opts.PrintBackground = true

	pdf, err := engine.Render(context.Background(), html, opts)
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	assertPDF(t, pdf)

	if len(pdf) < 8<<10 {
		t.Errorf("PDF is %d bytes, want the styled receipt (at least 8 KiB)", len(pdf))
	}
	if pages := pageCount(t, pdf); pages != 1 {
		t.Errorf("page count = %d, want the receipt on one page", pages)
	}
	width, height := mediaBox(t, pdf)
	if !nearly(width, 612, 3) || !nearly(height, 792, 3) {
		t.Errorf("media box = %.2fx%.2f, want Letter 612x792 points", width, height)
	}
}

func assertPDF(t *testing.T, pdf []byte) {
	t.Helper()
	if len(pdf) < 5 || string(pdf[:5]) != "%PDF-" {
		t.Fatalf("output does not start with the PDF header: %q", pdf[:min(len(pdf), 20)])
	}
	if string(pdf[len(pdf)-6:]) != "%%EOF\n" {
		t.Errorf("output does not end with the PDF trailer: %q", pdf[max(0, len(pdf)-20):])
	}
}

var mediaBoxPattern = regexp.MustCompile(`/MediaBox\s*\[\s*0\s+0\s+([0-9.]+)\s+([0-9.]+)\s*\]`)

func mediaBox(t *testing.T, pdf []byte) (width, height float64) {
	t.Helper()
	match := mediaBoxPattern.FindSubmatch(pdf)
	if match == nil {
		t.Fatal("the PDF has no MediaBox")
	}
	width, err := strconv.ParseFloat(string(match[1]), 64)
	if err != nil {
		t.Fatalf("parsing the MediaBox width: %v", err)
	}
	height, err = strconv.ParseFloat(string(match[2]), 64)
	if err != nil {
		t.Fatalf("parsing the MediaBox height: %v", err)
	}
	return width, height
}

var pageCountPattern = regexp.MustCompile(`/Type\s*/Pages[^>]*?/Count\s+(\d+)`)

func pageCount(t *testing.T, pdf []byte) int {
	t.Helper()
	match := pageCountPattern.FindSubmatch(pdf)
	if match == nil {
		t.Fatal("the PDF has no page tree count")
	}
	n, err := strconv.Atoi(string(match[1]))
	if err != nil {
		t.Fatalf("parsing the page count: %v", err)
	}
	return n
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("reading %s: %v", path, err)
	}
	return string(data)
}

func nearly(got, want, tolerance float64) bool {
	diff := got - want
	return diff <= tolerance && diff >= -tolerance
}
