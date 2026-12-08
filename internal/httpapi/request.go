// Package httpapi exposes the pdf.co compatible HTTP contract of the service.
package httpapi

import (
	"encoding/json"
	"errors"
	"fmt"
	"mime"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"pdfgen/internal/pdfgen"
)

// convertRequest is one validated HTML to PDF conversion.
type convertRequest struct {
	HTML    string
	Options pdfgen.Options
	Async   bool
}

// readValues turns the request body into url.Values, whichever encoding the
// caller used: the pdf.co form encoding, a multipart form, or JSON.
func readValues(r *http.Request) (url.Values, error) {
	rawType := r.Header.Get("Content-Type")
	mediaType := ""
	if rawType != "" {
		var err error
		mediaType, _, err = mime.ParseMediaType(rawType)
		if err != nil {
			return nil, &requestError{
				status:  http.StatusUnsupportedMediaType,
				code:    "invalid_content_type",
				message: fmt.Sprintf("the Content-Type header %q is not valid", rawType),
			}
		}
	}

	switch mediaType {
	case "", "application/x-www-form-urlencoded":
		if err := r.ParseForm(); err != nil {
			return nil, bodyError(err)
		}
		return r.PostForm, nil
	case "multipart/form-data":
		if err := r.ParseMultipartForm(64 << 10); err != nil {
			return nil, bodyError(err)
		}
		if r.MultipartForm == nil {
			return url.Values{}, nil
		}
		return r.MultipartForm.Value, nil
	case "application/json":
		return jsonValues(r)
	}

	return nil, &requestError{
		status:  http.StatusUnsupportedMediaType,
		code:    "unsupported_media_type",
		message: fmt.Sprintf("%q is not supported: use application/x-www-form-urlencoded, multipart/form-data or application/json", mediaType),
	}
}

// jsonValues normalizes a JSON object into url.Values, so form and JSON bodies
// share one parsing path. Scalars may be strings, numbers or booleans.
func jsonValues(r *http.Request) (url.Values, error) {
	var raw map[string]json.RawMessage
	if err := json.NewDecoder(r.Body).Decode(&raw); err != nil {
		return nil, bodyError(err)
	}

	values := make(url.Values, len(raw))
	for key, value := range raw {
		var text string
		if err := json.Unmarshal(value, &text); err == nil {
			values.Set(key, text)
			continue
		}
		var flag bool
		if err := json.Unmarshal(value, &flag); err == nil {
			values.Set(key, strconv.FormatBool(flag))
			continue
		}
		var number json.Number
		if err := json.Unmarshal(value, &number); err == nil {
			values.Set(key, number.String())
			continue
		}
		if string(value) == "null" {
			continue
		}
		return nil, &requestError{
			status:  http.StatusBadRequest,
			code:    "invalid_json",
			message: fmt.Sprintf("field %q must be a string, a number or a boolean", key),
		}
	}
	return values, nil
}

func bodyError(err error) error {
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		return &requestError{
			status:  http.StatusRequestEntityTooLarge,
			code:    "body_too_large",
			message: fmt.Sprintf("the request body exceeds the limit of %d bytes", tooLarge.Limit),
		}
	}
	return &requestError{
		status:  http.StatusBadRequest,
		code:    "invalid_body",
		message: "the request body could not be parsed",
	}
}

// parseConvert validates a request against the pdf.co parameter subset this
// service supports.
func parseConvert(r *http.Request) (convertRequest, error) {
	values, err := readValues(r)
	if err != nil {
		return convertRequest{}, err
	}

	html := values.Get("html")
	if strings.TrimSpace(html) == "" {
		return convertRequest{}, &requestError{
			status:  http.StatusBadRequest,
			code:    "missing_html",
			message: "the html field is required and must not be empty",
		}
	}

	opts := pdfgen.DefaultOptions()
	if v := strings.TrimSpace(values.Get("name")); v != "" {
		opts.Name = v
	}
	if v := strings.TrimSpace(values.Get("paperSize")); v != "" {
		size, err := pdfgen.ParsePaperSize(v)
		if err != nil {
			return convertRequest{}, fieldError("paperSize", err)
		}
		opts.PaperSize = size
	}
	if v := strings.TrimSpace(values.Get("orientation")); v != "" {
		orientation, err := pdfgen.ParseOrientation(v)
		if err != nil {
			return convertRequest{}, fieldError("orientation", err)
		}
		opts.Orientation = orientation
	}
	if v := strings.TrimSpace(values.Get("margins")); v != "" {
		margins, err := pdfgen.ParseMargins(v)
		if err != nil {
			return convertRequest{}, fieldError("margins", err)
		}
		opts.Margins = margins
	}
	if v := strings.TrimSpace(values.Get("printBackground")); v != "" {
		flag, err := pdfgen.ParseBool(v)
		if err != nil {
			return convertRequest{}, fieldError("printBackground", err)
		}
		opts.PrintBackground = flag
	}
	if v := strings.TrimSpace(values.Get("preferCSSPageSize")); v != "" {
		flag, err := pdfgen.ParseBool(v)
		if err != nil {
			return convertRequest{}, fieldError("preferCSSPageSize", err)
		}
		opts.PreferCSSPageSize = flag
	}
	if v := strings.TrimSpace(values.Get("scale")); v != "" {
		scale, err := pdfgen.ParseScale(v)
		if err != nil {
			return convertRequest{}, fieldError("scale", err)
		}
		opts.Scale = scale
	}
	if err := opts.Validate(); err != nil {
		return convertRequest{}, &requestError{
			status:  http.StatusBadRequest,
			code:    "invalid_options",
			message: err.Error(),
		}
	}

	async := false
	if v := strings.TrimSpace(values.Get("async")); v != "" {
		flag, err := pdfgen.ParseBool(v)
		if err != nil {
			return convertRequest{}, fieldError("async", err)
		}
		async = flag
	}

	return convertRequest{HTML: html, Options: opts, Async: async}, nil
}

func fieldError(field string, err error) error {
	return &requestError{
		status:  http.StatusBadRequest,
		code:    "invalid_" + strings.ToLower(field),
		message: fmt.Sprintf("%s: %v", field, err),
	}
}
