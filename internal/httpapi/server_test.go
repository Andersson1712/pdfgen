package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"math"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"pdfgen/internal/filestore"
	"pdfgen/internal/pdfgen"
)

// fakeRenderer stands in for the Chromium engine.
type fakeRenderer struct {
	pdf       []byte
	err       error
	panicWith any
	healthy   bool

	started chan struct{}
	release chan struct{}

	mu      sync.Mutex
	calls   int
	gotHTML string
	gotOpts pdfgen.Options
}

func newFakeRenderer() *fakeRenderer {
	return &fakeRenderer{pdf: []byte("%PDF-1.7 fake"), healthy: true}
}

func (f *fakeRenderer) Render(ctx context.Context, html string, opts pdfgen.Options) ([]byte, error) {
	f.mu.Lock()
	f.calls++
	f.gotHTML = html
	f.gotOpts = opts
	f.mu.Unlock()

	if f.started != nil {
		select {
		case f.started <- struct{}{}:
		default:
		}
	}
	if f.release != nil {
		select {
		case <-f.release:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	if f.panicWith != nil {
		panic(f.panicWith)
	}
	if f.err != nil {
		return nil, f.err
	}
	return f.pdf, nil
}

func (f *fakeRenderer) Healthy() bool { return f.healthy }

func (f *fakeRenderer) snapshot() (int, string, pdfgen.Options) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls, f.gotHTML, f.gotOpts
}

type testEnv struct {
	server *httptest.Server
	store  *filestore.Store
	render *fakeRenderer
}

func newTestEnv(t *testing.T, cfg Config, renderer *fakeRenderer) *testEnv {
	t.Helper()
	if cfg.APIKey == "" {
		cfg.APIKey = "test-key"
	}
	if cfg.MaxConcurrency == 0 {
		cfg.MaxConcurrency = 2
	}
	if cfg.MaxBodyBytes == 0 {
		cfg.MaxBodyBytes = 1 << 20
	}
	store := filestore.New(time.Minute, 8<<20)
	server := httptest.NewServer(New(cfg, renderer, store, nil).Handler())
	t.Cleanup(server.Close)
	return &testEnv{server: server, store: store, render: renderer}
}

// post sends a form encoded request, the encoding the n8n workflow uses.
func (e *testEnv) post(t *testing.T, fields url.Values, mutate ...func(*http.Request)) *http.Response {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, e.server.URL+"/v1/pdf/convert/from/html", strings.NewReader(fields.Encode()))
	if err != nil {
		t.Fatalf("building the request: %v", err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("x-api-key", "test-key")
	for _, m := range mutate {
		m(req)
	}
	resp, err := e.server.Client().Do(req)
	if err != nil {
		t.Fatalf("sending the request: %v", err)
	}
	t.Cleanup(func() { resp.Body.Close() })
	return resp
}

func decode[T any](t *testing.T, resp *http.Response) T {
	t.Helper()
	var value T
	if err := json.NewDecoder(resp.Body).Decode(&value); err != nil {
		t.Fatalf("decoding the response: %v", err)
	}
	return value
}

// workflowFields are the parameters the n8n workflow sends to pdf.co today.
func workflowFields() url.Values {
	return url.Values{
		"html":            {`<html><body><h1>Comprobante</h1></body></html>`},
		"name":            {"Comprobante de Pago.pdf"},
		"margins":         {"5px"},
		"paperSize":       {"Letter"},
		"orientation":     {"Portrait"},
		"printBackground": {"true"},
		"async":           {"false"},
	}
}

func TestConvertHTMLReturnsADownloadableURL(t *testing.T) {
	env := newTestEnv(t, Config{}, newFakeRenderer())

	resp := env.post(t, workflowFields())
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	if got := resp.Header.Get("Content-Type"); !strings.HasPrefix(got, "application/json") {
		t.Errorf("Content-Type = %q, want JSON", got)
	}

	body := decode[convertResponse](t, resp)
	if body.Error {
		t.Error("error = true, want false")
	}
	if body.Status != http.StatusOK {
		t.Errorf("status = %d, want 200", body.Status)
	}
	if body.Name != "Comprobante de Pago.pdf" {
		t.Errorf("name = %q", body.Name)
	}
	if body.ExpiresIn <= 0 {
		t.Errorf("expiresIn = %d, want a positive TTL", body.ExpiresIn)
	}
	if !strings.HasPrefix(body.URL, env.server.URL+"/files/") || !strings.HasSuffix(body.URL, ".pdf") {
		t.Fatalf("url = %q, want %s/files/<id>.pdf", body.URL, env.server.URL)
	}

	calls, html, opts := env.render.snapshot()
	if calls != 1 {
		t.Errorf("renderer calls = %d, want 1", calls)
	}
	if html != workflowFields().Get("html") {
		t.Errorf("renderer HTML = %q, want the request HTML", html)
	}
	if opts.PaperSize != pdfgen.Letter || opts.Orientation != pdfgen.Portrait {
		t.Errorf("options = %+v, want Letter portrait", opts)
	}
	if !opts.PrintBackground {
		t.Error("PrintBackground = false, want true")
	}
	if want := 5.0 / 96; math.Abs(opts.Margins.Top-want) > 1e-9 {
		t.Errorf("margin = %.6f inches, want %.6f for 5px", opts.Margins.Top, want)
	}

	// The workflow downloads the PDF from the returned URL next.
	fileResp, err := env.server.Client().Get(body.URL)
	if err != nil {
		t.Fatalf("downloading the pdf: %v", err)
	}
	defer fileResp.Body.Close()

	if fileResp.StatusCode != http.StatusOK {
		t.Fatalf("download status = %d, want 200", fileResp.StatusCode)
	}
	if got := fileResp.Header.Get("Content-Type"); got != "application/pdf" {
		t.Errorf("download Content-Type = %q, want application/pdf", got)
	}
	if got := fileResp.Header.Get("Content-Disposition"); got != `inline; filename="Comprobante de Pago.pdf"` {
		t.Errorf("Content-Disposition = %q", got)
	}
	data, err := io.ReadAll(fileResp.Body)
	if err != nil {
		t.Fatalf("reading the pdf: %v", err)
	}
	if !bytes.Equal(data, env.render.pdf) {
		t.Errorf("downloaded %q, want %q", data, env.render.pdf)
	}
}

func TestConvertHTMLUsesThePublicBaseURL(t *testing.T) {
	env := newTestEnv(t, Config{PublicBaseURL: "https://pdf.example.com/root/"}, newFakeRenderer())

	body := decode[convertResponse](t, env.post(t, workflowFields()))
	if !strings.HasPrefix(body.URL, "https://pdf.example.com/root/files/") {
		t.Errorf("url = %q, want it to start with the public base URL", body.URL)
	}
}

func TestConvertHTMLRequiresTheAPIKey(t *testing.T) {
	env := newTestEnv(t, Config{}, newFakeRenderer())
	fields := workflowFields()

	tests := []struct {
		name string
		key  string
		want int
	}{
		{"missing", "", http.StatusUnauthorized},
		{"wrong", "not-the-key", http.StatusUnauthorized},
		{"correct", "test-key", http.StatusOK},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			resp := env.post(t, fields, func(r *http.Request) {
				if tt.key == "" {
					r.Header.Del("x-api-key")
					return
				}
				r.Header.Set("x-api-key", tt.key)
			})
			if resp.StatusCode != tt.want {
				t.Fatalf("status = %d, want %d", resp.StatusCode, tt.want)
			}
			if tt.want == http.StatusUnauthorized {
				body := decode[errorResponse](t, resp)
				if !body.Error || body.Code != "unauthorized" {
					t.Errorf("body = %+v, want an unauthorized error", body)
				}
			}
		})
	}
}

func TestConvertHTMLAcceptsTheAPIKeyFallbackHeader(t *testing.T) {
	env := newTestEnv(t, Config{}, newFakeRenderer())

	resp := env.post(t, workflowFields(), func(r *http.Request) {
		r.Header.Del("x-api-key")
		r.Header.Set("api-key", "test-key")
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200 through the api-key header alias", resp.StatusCode)
	}
}

func TestConvertHTMLRejectsBadParameters(t *testing.T) {
	env := newTestEnv(t, Config{}, newFakeRenderer())

	tests := []struct {
		name  string
		field string
		value string
		code  string
	}{
		{"missing html", "html", "", "missing_html"},
		{"bad paper size", "paperSize", "A2", "invalid_papersize"},
		{"bad orientation", "orientation", "diagonal", "invalid_orientation"},
		{"bad margins", "margins", "lots", "invalid_margins"},
		{"bad boolean", "printBackground", "maybe", "invalid_printbackground"},
		{"scale out of range", "scale", "5", "invalid_scale"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fields := workflowFields()
			fields.Set(tt.field, tt.value)
			resp := env.post(t, fields)
			if resp.StatusCode != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400", resp.StatusCode)
			}
			body := decode[errorResponse](t, resp)
			if body.Code != tt.code {
				t.Errorf("code = %q, want %q", body.Code, tt.code)
			}
			if !body.Error {
				t.Error("error = false, want true")
			}
		})
	}

	if calls, _, _ := env.render.snapshot(); calls != 0 {
		t.Errorf("renderer calls = %d, want none for rejected requests", calls)
	}
}

func TestConvertHTMLRejectsAsync(t *testing.T) {
	env := newTestEnv(t, Config{}, newFakeRenderer())

	fields := workflowFields()
	fields.Set("async", "true")
	resp := env.post(t, fields)

	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", resp.StatusCode)
	}
	body := decode[errorResponse](t, resp)
	if body.Code != "async_not_supported" {
		t.Errorf("code = %q, want async_not_supported", body.Code)
	}
	if calls, _, _ := env.render.snapshot(); calls != 0 {
		t.Errorf("renderer calls = %d, want none", calls)
	}
}

func TestConvertHTMLReportsRenderFailures(t *testing.T) {
	t.Run("render error", func(t *testing.T) {
		renderer := newFakeRenderer()
		renderer.err = context.DeadlineExceeded
		env := newTestEnv(t, Config{}, renderer)

		resp := env.post(t, workflowFields())
		if resp.StatusCode != http.StatusGatewayTimeout {
			t.Fatalf("status = %d, want 504", resp.StatusCode)
		}
		if body := decode[errorResponse](t, resp); body.Code != "render_timeout" {
			t.Errorf("code = %q, want render_timeout", body.Code)
		}
	})

	t.Run("generic error", func(t *testing.T) {
		renderer := newFakeRenderer()
		renderer.err = io.ErrUnexpectedEOF
		env := newTestEnv(t, Config{}, renderer)

		resp := env.post(t, workflowFields())
		if resp.StatusCode != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", resp.StatusCode)
		}
		body := decode[errorResponse](t, resp)
		if body.Code != "render_failed" {
			t.Errorf("code = %q, want render_failed", body.Code)
		}
		if strings.Contains(body.Message, "unexpected EOF") {
			t.Errorf("message = %q, must not leak the internal error", body.Message)
		}
	})

	t.Run("panic", func(t *testing.T) {
		renderer := newFakeRenderer()
		renderer.panicWith = "boom"
		env := newTestEnv(t, Config{}, renderer)

		resp := env.post(t, workflowFields())
		if resp.StatusCode != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", resp.StatusCode)
		}
		if body := decode[errorResponse](t, resp); body.Code != "internal_error" {
			t.Errorf("code = %q, want internal_error", body.Code)
		}
	})
}

func TestConvertHTMLAcceptsAJSONBody(t *testing.T) {
	env := newTestEnv(t, Config{}, newFakeRenderer())

	payload, err := json.Marshal(map[string]any{
		"html":            "<html><body>json</body></html>",
		"name":            "comprobante",
		"paperSize":       "A4",
		"orientation":     "Landscape",
		"printBackground": true,
		"scale":           0.9,
		"async":           false,
	})
	if err != nil {
		t.Fatalf("encoding the payload: %v", err)
	}

	req, err := http.NewRequest(http.MethodPost, env.server.URL+"/v1/pdf/convert/from/html", bytes.NewReader(payload))
	if err != nil {
		t.Fatalf("building the request: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("x-api-key", "test-key")
	resp, err := env.server.Client().Do(req)
	if err != nil {
		t.Fatalf("sending the request: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	body := decode[convertResponse](t, resp)
	if body.Name != "comprobante.pdf" {
		t.Errorf("name = %q, want comprobante.pdf", body.Name)
	}

	_, html, opts := env.render.snapshot()
	if html != "<html><body>json</body></html>" {
		t.Errorf("renderer HTML = %q", html)
	}
	if opts.PaperSize != pdfgen.A4 || opts.Orientation != pdfgen.Landscape {
		t.Errorf("options = %+v, want A4 landscape", opts)
	}
	if !opts.PrintBackground || opts.Scale != 0.9 {
		t.Errorf("options = %+v, want background printing at scale 0.9", opts)
	}
}

func TestConvertHTMLAcceptsAMultipartBody(t *testing.T) {
	env := newTestEnv(t, Config{}, newFakeRenderer())

	var buf bytes.Buffer
	writer := multipart.NewWriter(&buf)
	for key, value := range map[string]string{"html": "<html>multipart</html>", "name": "m.pdf"} {
		if err := writer.WriteField(key, value); err != nil {
			t.Fatalf("writing the field %q: %v", key, err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("closing the form: %v", err)
	}

	req, err := http.NewRequest(http.MethodPost, env.server.URL+"/v1/pdf/convert/from/html", &buf)
	if err != nil {
		t.Fatalf("building the request: %v", err)
	}
	req.Header.Set("Content-Type", writer.FormDataContentType())
	req.Header.Set("x-api-key", "test-key")
	resp, err := env.server.Client().Do(req)
	if err != nil {
		t.Fatalf("sending the request: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	if _, html, _ := env.render.snapshot(); html != "<html>multipart</html>" {
		t.Errorf("renderer HTML = %q", html)
	}
}

func TestConvertHTMLRejectsAnUnsupportedMediaType(t *testing.T) {
	env := newTestEnv(t, Config{}, newFakeRenderer())

	req, err := http.NewRequest(http.MethodPost, env.server.URL+"/v1/pdf/convert/from/html", strings.NewReader("<html></html>"))
	if err != nil {
		t.Fatalf("building the request: %v", err)
	}
	req.Header.Set("Content-Type", "text/html")
	req.Header.Set("x-api-key", "test-key")
	resp, err := env.server.Client().Do(req)
	if err != nil {
		t.Fatalf("sending the request: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusUnsupportedMediaType {
		t.Fatalf("status = %d, want 415", resp.StatusCode)
	}
}

func TestConvertHTMLRejectsABodyOverTheLimit(t *testing.T) {
	env := newTestEnv(t, Config{MaxBodyBytes: 1024}, newFakeRenderer())

	fields := workflowFields()
	fields.Set("html", strings.Repeat("a", 2048))
	resp := env.post(t, fields)

	if resp.StatusCode != http.StatusRequestEntityTooLarge {
		t.Fatalf("status = %d, want 413", resp.StatusCode)
	}
	if body := decode[errorResponse](t, resp); body.Code != "body_too_large" {
		t.Errorf("code = %q, want body_too_large", body.Code)
	}
}

func TestConvertHTMLRejectsWhenBusy(t *testing.T) {
	renderer := newFakeRenderer()
	renderer.started = make(chan struct{}, 1)
	renderer.release = make(chan struct{})
	env := newTestEnv(t, Config{MaxConcurrency: 1}, renderer)

	firstDone := make(chan struct{})
	go func() {
		defer close(firstDone)
		fields := workflowFields()
		req, err := http.NewRequest(http.MethodPost, env.server.URL+"/v1/pdf/convert/from/html", strings.NewReader(fields.Encode()))
		if err != nil {
			t.Errorf("building the first request: %v", err)
			return
		}
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("x-api-key", "test-key")
		resp, err := env.server.Client().Do(req)
		if err != nil {
			t.Errorf("first request: %v", err)
			return
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Errorf("first request status = %d, want 200", resp.StatusCode)
		}
	}()

	select {
	case <-renderer.started:
	case <-time.After(5 * time.Second):
		t.Fatal("the first request never reached the renderer")
	}

	resp := env.post(t, workflowFields())
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Errorf("status = %d, want 503 while busy", resp.StatusCode)
	}
	if retry := resp.Header.Get("Retry-After"); retry == "" {
		t.Error("Retry-After header is missing")
	}
	if body := decode[errorResponse](t, resp); body.Code != "busy" {
		t.Errorf("code = %q, want busy", body.Code)
	}

	close(renderer.release)
	<-firstDone
}

func TestConvertHTMLUsesTheDefaultName(t *testing.T) {
	env := newTestEnv(t, Config{}, newFakeRenderer())

	fields := workflowFields()
	fields.Del("name")
	body := decode[convertResponse](t, env.post(t, fields))

	if body.Name != pdfgen.DefaultName {
		t.Errorf("name = %q, want %q", body.Name, pdfgen.DefaultName)
	}
}

func TestServeFileUnknownID(t *testing.T) {
	env := newTestEnv(t, Config{}, newFakeRenderer())

	for _, path := range []string{"/files/unknown", "/files/unknown.pdf", "/files/0123456789abcdef0123456789abcdef.pdf"} {
		resp, err := env.server.Client().Get(env.server.URL + path)
		if err != nil {
			t.Fatalf("GET %s: %v", path, err)
		}
		if resp.StatusCode != http.StatusNotFound {
			t.Errorf("GET %s status = %d, want 404", path, resp.StatusCode)
		}
		body := decode[errorResponse](t, resp)
		resp.Body.Close()
		if body.Code != "file_not_found" {
			t.Errorf("GET %s code = %q, want file_not_found", path, body.Code)
		}
	}
}

func TestHealth(t *testing.T) {
	t.Run("healthy", func(t *testing.T) {
		env := newTestEnv(t, Config{Version: "1.2.3"}, newFakeRenderer())
		resp, err := env.server.Client().Get(env.server.URL + "/healthz")
		if err != nil {
			t.Fatalf("GET /healthz: %v", err)
		}
		defer resp.Body.Close()

		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d, want 200", resp.StatusCode)
		}
		body := decode[map[string]string](t, resp)
		if body["status"] != "ok" || body["browser"] != "ok" || body["version"] != "1.2.3" {
			t.Errorf("body = %v", body)
		}
	})

	t.Run("browser down", func(t *testing.T) {
		renderer := newFakeRenderer()
		renderer.healthy = false
		env := newTestEnv(t, Config{}, renderer)

		resp, err := env.server.Client().Get(env.server.URL + "/healthz")
		if err != nil {
			t.Fatalf("GET /healthz: %v", err)
		}
		defer resp.Body.Close()

		if resp.StatusCode != http.StatusServiceUnavailable {
			t.Fatalf("status = %d, want 503", resp.StatusCode)
		}
		if body := decode[errorResponse](t, resp); body.Code != "browser_unavailable" {
			t.Errorf("code = %q, want browser_unavailable", body.Code)
		}
	})
}

func TestMethodNotAllowed(t *testing.T) {
	env := newTestEnv(t, Config{}, newFakeRenderer())

	resp, err := env.server.Client().Get(env.server.URL + "/v1/pdf/convert/from/html")
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Errorf("status = %d, want 405", resp.StatusCode)
	}
}

func TestRequestIDIsEchoed(t *testing.T) {
	env := newTestEnv(t, Config{}, newFakeRenderer())

	resp := env.post(t, workflowFields(), func(r *http.Request) { r.Header.Set("X-Request-Id", "abc-123") })
	if got := resp.Header.Get("X-Request-Id"); got != "abc-123" {
		t.Errorf("X-Request-Id = %q, want abc-123", got)
	}

	resp2 := env.post(t, workflowFields())
	if got := resp2.Header.Get("X-Request-Id"); len(got) != 16 {
		t.Errorf("X-Request-Id = %q, want a generated 16 character id", got)
	}
}

func TestFileURLSanitizesTheForwardedProto(t *testing.T) {
	env := newTestEnv(t, Config{}, newFakeRenderer())

	resp := env.post(t, workflowFields(), func(r *http.Request) {
		r.Header.Set("X-Forwarded-Proto", "javascript,http")
	})
	body := decode[convertResponse](t, resp)
	if !strings.HasPrefix(body.URL, "http://") {
		t.Errorf("url = %q, want it to fall back to http", body.URL)
	}
}
