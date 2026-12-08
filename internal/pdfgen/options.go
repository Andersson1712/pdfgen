// Package pdfgen renders HTML into PDF through headless Chromium.
package pdfgen

import (
	"errors"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
)

// Paper sizes in inches, portrait orientation.
var (
	Letter  = PaperSize{Width: 8.5, Height: 11}
	Legal   = PaperSize{Width: 8.5, Height: 14}
	Tabloid = PaperSize{Width: 11, Height: 17}
	A3      = PaperSize{Width: 11.69, Height: 16.54}
	A4      = PaperSize{Width: 8.27, Height: 11.69}
	A5      = PaperSize{Width: 5.83, Height: 8.27}
)

// PaperSize is a sheet of paper measured in inches.
type PaperSize struct {
	Width  float64
	Height float64
}

// ParsePaperSize resolves a paper size name, ignoring case and surrounding
// blanks. "Ledger" is accepted as another name for Tabloid.
func ParsePaperSize(s string) (PaperSize, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "letter":
		return Letter, nil
	case "legal":
		return Legal, nil
	case "tabloid", "ledger":
		return Tabloid, nil
	case "a3":
		return A3, nil
	case "a4":
		return A4, nil
	case "a5":
		return A5, nil
	}
	return PaperSize{}, fmt.Errorf("unknown paper size %q: want Letter, Legal, Tabloid, A3, A4 or A5", s)
}

// Orientation is the page orientation.
type Orientation string

// Supported orientations.
const (
	Portrait  Orientation = "Portrait"
	Landscape Orientation = "Landscape"
)

// ParseOrientation resolves a page orientation, ignoring case and surrounding
// blanks.
func ParseOrientation(s string) (Orientation, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "portrait":
		return Portrait, nil
	case "landscape":
		return Landscape, nil
	}
	return "", fmt.Errorf("unknown orientation %q: want Portrait or Landscape", s)
}

// Margins are page margins measured in inches.
type Margins struct {
	Top    float64
	Right  float64
	Bottom float64
	Left   float64
}

// ParseMargins parses a CSS margin shorthand of one, two, three or four
// lengths, separated by spaces or commas. A length is a number with an optional
// unit: px (used when the unit is omitted), mm, cm, in or pt.
func ParseMargins(s string) (Margins, error) {
	fields := strings.FieldsFunc(strings.TrimSpace(s), func(r rune) bool {
		return r == ' ' || r == '\t' || r == '\n' || r == '\r' || r == ','
	})
	if len(fields) == 0 {
		return Margins{}, errors.New("margins are empty")
	}
	if len(fields) > 4 {
		return Margins{}, fmt.Errorf("margins %q: want one to four lengths", s)
	}

	lengths := make([]float64, len(fields))
	for i, token := range fields {
		v, err := lengthInches(token)
		if err != nil {
			return Margins{}, fmt.Errorf("margins %q: %w", s, err)
		}
		lengths[i] = v
	}

	switch len(lengths) {
	case 1:
		return Margins{Top: lengths[0], Right: lengths[0], Bottom: lengths[0], Left: lengths[0]}, nil
	case 2:
		return Margins{Top: lengths[0], Right: lengths[1], Bottom: lengths[0], Left: lengths[1]}, nil
	case 3:
		return Margins{Top: lengths[0], Right: lengths[1], Bottom: lengths[2], Left: lengths[1]}, nil
	default:
		return Margins{Top: lengths[0], Right: lengths[1], Bottom: lengths[2], Left: lengths[3]}, nil
	}
}

// lengthInches converts one CSS length to inches. A CSS pixel is 1/96 inch.
func lengthInches(token string) (float64, error) {
	token = strings.TrimSpace(token)
	end := 0
	for end < len(token) {
		r := token[end]
		if (r >= '0' && r <= '9') || r == '.' || r == '+' || r == '-' || r == 'e' || r == 'E' {
			end++
			continue
		}
		break
	}
	number, unit := token[:end], strings.ToLower(strings.TrimSpace(token[end:]))

	v, err := strconv.ParseFloat(number, 64)
	if err != nil {
		return 0, fmt.Errorf("unknown length %q", token)
	}
	if v < 0 {
		return 0, fmt.Errorf("negative length %q", token)
	}

	switch unit {
	case "", "px":
		return v / 96, nil
	case "mm":
		return v / 25.4, nil
	case "cm":
		return v / 2.54, nil
	case "in":
		return v, nil
	case "pt":
		return v / 72, nil
	}
	return 0, fmt.Errorf("unknown unit %q in %q: want px, mm, cm, in or pt", unit, token)
}

// Scale limits accepted by Chromium.
const (
	MinScale = 0.1
	MaxScale = 2.0
)

// Options are the render options of one PDF.
type Options struct {
	// Name is the file name callers see when they download the PDF.
	Name string
	// PaperSize is the sheet size in portrait orientation.
	PaperSize PaperSize
	// Orientation swaps width and height when it is Landscape.
	Orientation Orientation
	// Margins are the page margins.
	Margins Margins
	// PrintBackground keeps background colours and images.
	PrintBackground bool
	// PreferCSSPageSize gives the CSS @page rule precedence over PaperSize.
	PreferCSSPageSize bool
	// Scale scales the page content. Zero means the Chromium default.
	Scale float64
}

// DefaultName is the file name used when a caller sends none.
const DefaultName = "document.pdf"

// DefaultOptions returns the options of a PDF printed without further
// parameters: Letter paper, portrait, no margins, no background.
func DefaultOptions() Options {
	return Options{
		Name:        DefaultName,
		PaperSize:   Letter,
		Orientation: Portrait,
	}
}

// Validate reports whether the options can be rendered.
func (o Options) Validate() error {
	if strings.TrimSpace(o.Name) == "" {
		return errors.New("name is empty")
	}
	if o.PaperSize.Width <= 0 || o.PaperSize.Height <= 0 {
		return fmt.Errorf("paper size %.2fx%.2f inches is not positive", o.PaperSize.Width, o.PaperSize.Height)
	}
	switch o.Orientation {
	case Portrait, Landscape:
	default:
		return fmt.Errorf("unknown orientation %q", o.Orientation)
	}
	for _, m := range []struct {
		name  string
		value float64
	}{
		{"top", o.Margins.Top},
		{"right", o.Margins.Right},
		{"bottom", o.Margins.Bottom},
		{"left", o.Margins.Left},
	} {
		if m.value < 0 {
			return fmt.Errorf("%s margin %.3f inches is negative", m.name, m.value)
		}
	}
	if o.Scale != 0 && (o.Scale < MinScale || o.Scale > MaxScale) {
		return fmt.Errorf("scale %.2f: want %.1f to %.1f", o.Scale, MinScale, MaxScale)
	}
	return nil
}

// FileName returns the name to advertise for the generated PDF, made safe for a
// Content-Disposition header and ending in .pdf.
func (o Options) FileName() string {
	raw := strings.TrimSpace(o.Name)
	if raw == "" {
		return DefaultName
	}
	// Keep only the last path element, whichever separator the caller used, so a
	// name can never point outside the download directory.
	if i := strings.LastIndexAny(raw, `/\`); i >= 0 {
		raw = raw[i+1:]
	}

	name := strings.Map(func(r rune) rune {
		switch r {
		case '\r', '\n', '"', '\\', '/', 0:
			return '_'
		}
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, raw)

	name = strings.TrimSpace(name)
	if name == "" || name == "." || name == ".." {
		return DefaultName
	}
	if !strings.EqualFold(filepath.Ext(name), ".pdf") {
		name += ".pdf"
	}
	if name == ".pdf" {
		return DefaultName
	}
	return name
}

// ParseBool parses the boolean spellings callers send: true, false, 1, 0, yes,
// no, on and off, ignoring case and surrounding blanks.
func ParseBool(s string) (bool, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "true", "1", "yes", "on":
		return true, nil
	case "false", "0", "no", "off":
		return false, nil
	}
	return false, fmt.Errorf("unknown boolean %q: want true or false", s)
}

// ParseScale parses a scale percentage-free factor such as "0.9". An empty
// value, or "0", means the Chromium default and returns zero.
func ParseScale(s string) (float64, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, nil
	}
	v, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return 0, fmt.Errorf("unknown scale %q: want a number between %.1f and %.1f", s, MinScale, MaxScale)
	}
	if v == 0 {
		return 0, nil
	}
	if v < MinScale || v > MaxScale {
		return 0, fmt.Errorf("scale %q: want a number between %.1f and %.1f", s, MinScale, MaxScale)
	}
	return v, nil
}
