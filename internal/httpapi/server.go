package httpapi

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"runtime/debug"
	"strconv"
	"strings"
	"time"

	"pdfgen/internal/filestore"
	"pdfgen/internal/pdfgen"
)

// Config is the HTTP layer configuration.
type Config struct {
	// APIKey is the value callers must send in x-api-key. Empty disables the
	// check, which is a development mode only.
	APIKey string
	// MaxConcurrency is the number of renders allowed at the same time. One
	// more request gets 503 instead of queueing and exhausting memory.
	MaxConcurrency int
	// MaxBodyBytes bounds the request body.
	MaxBodyBytes int64
	// PublicBaseURL is the external base URL used to build download links.
	// When it is empty the link is derived from the request.
	PublicBaseURL string
	// Version is reported by the health endpoint.
	Version string
}

// healthChecker is implemented by the Chromium engine.
type healthChecker interface {
	Healthy() bool
}

// Server serves the pdf.co compatible API.
type Server struct {
	cfg      Config
	renderer pdfgen.Renderer
	store    *filestore.Store
	log      *slog.Logger
	sem      chan struct{}
}

// New builds a server. A nil logger falls back to the discard logger.
func New(cfg Config, renderer pdfgen.Renderer, store *filestore.Store, log *slog.Logger) *Server {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	if cfg.MaxConcurrency < 1 {
		cfg.MaxConcurrency = 1
	}
	return &Server{
		cfg:      cfg,
		renderer: renderer,
		store:    store,
		log:      log,
		sem:      make(chan struct{}, cfg.MaxConcurrency),
	}
}

// Handler returns the routes wrapped in the recovery and logging middleware.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.Handle("POST /v1/pdf/convert/from/html", s.requireAPIKey(http.HandlerFunc(s.convertHTML)))
	mux.Handle("GET /files/{id}", http.HandlerFunc(s.serveFile))
	mux.Handle("GET /healthz", http.HandlerFunc(s.health))
	return s.withRecovery(s.withLogging(mux))
}

// convertHTML handles the pdf.co endpoint: HTML in, a download link out.
func (s *Server) convertHTML(w http.ResponseWriter, r *http.Request) {
	started := time.Now()
	r.Body = http.MaxBytesReader(w, r.Body, s.cfg.MaxBodyBytes)

	req, err := parseConvert(r)
	if err != nil {
		s.writeRequestError(w, r, err)
		return
	}
	if req.Async {
		writeError(w, r, http.StatusBadRequest, "async_not_supported",
			"async=true is not supported: send async=false and read the pdf from the returned url")
		return
	}

	select {
	case s.sem <- struct{}{}:
		defer func() { <-s.sem }()
	case <-r.Context().Done():
		return
	default:
		w.Header().Set("Retry-After", "5")
		writeError(w, r, http.StatusServiceUnavailable, "busy",
			"the service is rendering the maximum number of PDFs at the same time: retry shortly")
		return
	}

	pdf, err := s.renderer.Render(r.Context(), req.HTML, req.Options)
	if err != nil {
		s.writeRenderError(w, r, err)
		return
	}

	entry, err := s.store.Put(req.Options.FileName(), pdf)
	if err != nil {
		s.log.Error("storing a generated pdf", "error", err, "request_id", requestIDFrom(r))
		writeError(w, r, http.StatusInternalServerError, "store_failed",
			"the PDF was rendered but could not be published for download")
		return
	}

	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	if err := json.NewEncoder(w).Encode(convertResponse{
		URL:       s.fileURL(r, entry.ID),
		Name:      entry.Name,
		Status:    http.StatusOK,
		Duration:  time.Since(started).Milliseconds(),
		ExpiresIn: int64(s.store.TTL().Seconds()),
	}); err != nil {
		s.log.Warn("writing the convert response", "error", err, "request_id", requestIDFrom(r))
	}
}

// serveFile returns a generated PDF. The identifier is a 128 bit random value
// and expires, which is the same protection pdf.co gives its download links.
func (s *Server) serveFile(w http.ResponseWriter, r *http.Request) {
	entry, err := s.store.Get(r.PathValue("id"))
	if err != nil {
		if !errors.Is(err, filestore.ErrNotFound) {
			s.log.Error("reading a stored pdf", "error", err, "request_id", requestIDFrom(r))
		}
		writeError(w, r, http.StatusNotFound, "file_not_found",
			"the PDF is not available: the link expired or was never issued")
		return
	}

	header := w.Header()
	header.Set("Content-Type", "application/pdf")
	header.Set("Content-Disposition", "inline; filename="+quoteFilename(entry.Name))
	header.Set("Cache-Control", "private, max-age="+strconv.Itoa(int(s.store.TTL().Seconds())))
	header.Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)
	if _, err := w.Write(entry.Data); err != nil {
		s.log.Warn("writing a stored pdf", "error", err, "request_id", requestIDFrom(r))
	}
}

// health reports whether the service could render right now.
func (s *Server) health(w http.ResponseWriter, r *http.Request) {
	status := http.StatusOK
	browser := "ok"
	if checker, ok := s.renderer.(healthChecker); ok && !checker.Healthy() {
		status = http.StatusServiceUnavailable
		browser = "unavailable"
		writeError(w, r, status, "browser_unavailable", "the PDF engine is not attached to a browser")
		return
	}

	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{
		"status":  "ok",
		"browser": browser,
		"version": s.cfg.Version,
	})
}

func (s *Server) writeRequestError(w http.ResponseWriter, r *http.Request, err error) {
	var reqErr *requestError
	if errors.As(err, &reqErr) {
		writeError(w, r, reqErr.status, reqErr.code, reqErr.message)
		return
	}
	s.log.Error("reading the request", "error", err, "request_id", requestIDFrom(r))
	writeError(w, r, http.StatusBadRequest, "invalid_request", "the request could not be read")
}

func (s *Server) writeRenderError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, context.Canceled):
		// The caller went away; nothing useful can be written.
		return
	case errors.Is(err, context.DeadlineExceeded):
		writeError(w, r, http.StatusGatewayTimeout, "render_timeout",
			"rendering took longer than the configured timeout")
		return
	}
	s.log.Error("rendering a pdf", "error", err, "request_id", requestIDFrom(r))
	writeError(w, r, http.StatusInternalServerError, "render_failed", "the PDF could not be rendered")
}

// fileURL builds the download link, from the configured public base URL when it
// exists and from the request otherwise.
func (s *Server) fileURL(r *http.Request, id string) string {
	base := strings.TrimRight(s.cfg.PublicBaseURL, "/")
	if base == "" {
		scheme := "http"
		if r.TLS != nil {
			scheme = "https"
		}
		if forwarded := r.Header.Get("X-Forwarded-Proto"); forwarded != "" {
			first, _, _ := strings.Cut(forwarded, ",")
			first = strings.TrimSpace(strings.ToLower(first))
			if first == "http" || first == "https" {
				scheme = first
			}
		}
		base = scheme + "://" + r.Host
	}
	return base + "/files/" + id + ".pdf"
}

// requireAPIKey rejects callers that do not present the configured key.
func (s *Server) requireAPIKey(next http.Handler) http.Handler {
	if s.cfg.APIKey == "" {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got := r.Header.Get("x-api-key")
		if got == "" {
			got = r.Header.Get("api-key")
		}
		if subtle.ConstantTimeCompare([]byte(got), []byte(s.cfg.APIKey)) != 1 {
			w.Header().Set("WWW-Authenticate", `x-api-key realm="pdfgen"`)
			writeError(w, r, http.StatusUnauthorized, "unauthorized",
				"a valid x-api-key header is required")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) withLogging(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		started := time.Now()
		id := requestID(r)
		w.Header().Set("X-Request-Id", id)
		rec := &recorder{ResponseWriter: w}
		r = r.WithContext(contextWithRequestID(r.Context(), id))

		next.ServeHTTP(rec, r)

		if rec.status == 0 {
			rec.status = http.StatusOK
		}
		s.log.Log(r.Context(), levelForStatus(rec.status), "request",
			"request_id", id,
			"method", r.Method,
			"path", r.URL.Path,
			"status", rec.status,
			"bytes", rec.bytes,
			"duration_ms", time.Since(started).Milliseconds(),
		)
	})
}

func (s *Server) withRecovery(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if recovered := recover(); recovered != nil {
				if recovered == http.ErrAbortHandler {
					panic(recovered)
				}
				s.log.Error("panic while serving a request",
					"panic", recovered,
					"path", r.URL.Path,
					"request_id", requestIDFrom(r),
					"stack", string(debug.Stack()),
				)
				writeError(w, r, http.StatusInternalServerError, "internal_error",
					"the service failed while handling the request")
			}
		}()
		next.ServeHTTP(w, r)
	})
}

func levelForStatus(status int) slog.Level {
	switch {
	case status >= 500:
		return slog.LevelError
	case status >= 400:
		return slog.LevelWarn
	}
	return slog.LevelInfo
}

// requestError is a caller mistake, answered with a status and a code.
type requestError struct {
	status  int
	code    string
	message string
}

func (e *requestError) Error() string { return e.message }

type convertResponse struct {
	URL       string `json:"url"`
	Name      string `json:"name"`
	Error     bool   `json:"error"`
	Status    int    `json:"status"`
	Duration  int64  `json:"duration"`
	ExpiresIn int64  `json:"expiresIn"`
}

type errorResponse struct {
	Error   bool   `json:"error"`
	Status  int    `json:"status"`
	Code    string `json:"code"`
	Message string `json:"message"`
}

func writeError(w http.ResponseWriter, r *http.Request, status int, code, message string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(errorResponse{
		Error:   true,
		Status:  status,
		Code:    code,
		Message: message,
	})
}

// recorder remembers the status and the size of a response for the log line.
type recorder struct {
	http.ResponseWriter
	status int
	bytes  int64
}

func (r *recorder) WriteHeader(status int) {
	if r.status == 0 {
		r.status = status
	}
	r.ResponseWriter.WriteHeader(status)
}

func (r *recorder) Write(b []byte) (int, error) {
	if r.status == 0 {
		r.status = http.StatusOK
	}
	n, err := r.ResponseWriter.Write(b)
	r.bytes += int64(n)
	return n, err
}

// Unwrap lets http.ResponseController reach the underlying writer.
func (r *recorder) Unwrap() http.ResponseWriter { return r.ResponseWriter }

// quoteFilename quotes a file name for Content-Disposition, replacing the
// characters a quoted string cannot hold.
func quoteFilename(name string) string {
	safe := strings.Map(func(r rune) rune {
		switch r {
		case '"', '\\', '\r', '\n', 0:
			return '_'
		}
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, name)
	return `"` + safe + `"`
}

// requestID returns the caller identifier or a fresh random one.
func requestID(r *http.Request) string {
	if id := sanitizeID(r.Header.Get("X-Request-Id")); id != "" {
		return id
	}
	buf := make([]byte, 8)
	if _, err := rand.Read(buf); err != nil {
		return "unknown"
	}
	return hex.EncodeToString(buf)
}

func sanitizeID(id string) string {
	id = strings.TrimSpace(id)
	if len(id) > 64 {
		id = id[:64]
	}
	for _, r := range id {
		if r < 0x20 || r > 0x7e {
			return ""
		}
	}
	return id
}

type requestIDKey struct{}

func contextWithRequestID(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, requestIDKey{}, id)
}

func requestIDFrom(r *http.Request) string {
	if id, ok := r.Context().Value(requestIDKey{}).(string); ok {
		return id
	}
	return ""
}
