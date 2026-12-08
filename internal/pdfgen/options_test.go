package pdfgen

import (
	"math"
	"strings"
	"testing"
)

func TestParsePaperSize(t *testing.T) {
	tests := []struct {
		in   string
		want PaperSize
	}{
		{"Letter", Letter},
		{"letter", Letter},
		{"  LEGAL ", Legal},
		{"Tabloid", Tabloid},
		{"Ledger", Tabloid},
		{"A4", A4},
		{"a3", A3},
		{"A5", A5},
	}
	for _, tt := range tests {
		got, err := ParsePaperSize(tt.in)
		if err != nil {
			t.Errorf("ParsePaperSize(%q): %v", tt.in, err)
			continue
		}
		if got != tt.want {
			t.Errorf("ParsePaperSize(%q) = %v, want %v", tt.in, got, tt.want)
		}
	}

	if _, err := ParsePaperSize("A2"); err == nil {
		t.Error(`ParsePaperSize("A2"): want an error`)
	}
}

func TestParseOrientation(t *testing.T) {
	for _, in := range []string{"Portrait", "portrait", " PORTRAIT "} {
		got, err := ParseOrientation(in)
		if err != nil || got != Portrait {
			t.Errorf("ParseOrientation(%q) = %q, %v; want %q", in, got, err, Portrait)
		}
	}
	for _, in := range []string{"Landscape", "landscape"} {
		got, err := ParseOrientation(in)
		if err != nil || got != Landscape {
			t.Errorf("ParseOrientation(%q) = %q, %v; want %q", in, got, err, Landscape)
		}
	}
	if _, err := ParseOrientation("sideways"); err == nil {
		t.Error(`ParseOrientation("sideways"): want an error`)
	}
}

func TestParseMargins(t *testing.T) {
	near := func(t *testing.T, got, want float64, label string) {
		t.Helper()
		if math.Abs(got-want) > 1e-9 {
			t.Errorf("%s = %.6f, want %.6f", label, got, want)
		}
	}

	tests := []struct {
		in   string
		want Margins
	}{
		// 5px is the value the n8n workflow sends today.
		{"5px", Margins{5.0 / 96, 5.0 / 96, 5.0 / 96, 5.0 / 96}},
		{"0px", Margins{}},
		{"0", Margins{}},
		{"1in", Margins{1, 1, 1, 1}},
		{"25.4mm", Margins{1, 1, 1, 1}},
		{"2.54cm", Margins{1, 1, 1, 1}},
		{"72pt", Margins{1, 1, 1, 1}},
		{"10px 20px", Margins{10.0 / 96, 20.0 / 96, 10.0 / 96, 20.0 / 96}},
		{"10px, 20px", Margins{10.0 / 96, 20.0 / 96, 10.0 / 96, 20.0 / 96}},
		{"1px 2px 3px", Margins{1.0 / 96, 2.0 / 96, 3.0 / 96, 2.0 / 96}},
		{"1px 2px 3px 4px", Margins{1.0 / 96, 2.0 / 96, 3.0 / 96, 4.0 / 96}},
	}

	for _, tt := range tests {
		got, err := ParseMargins(tt.in)
		if err != nil {
			t.Errorf("ParseMargins(%q): %v", tt.in, err)
			continue
		}
		near(t, got.Top, tt.want.Top, "ParseMargins("+tt.in+").Top")
		near(t, got.Right, tt.want.Right, "ParseMargins("+tt.in+").Right")
		near(t, got.Bottom, tt.want.Bottom, "ParseMargins("+tt.in+").Bottom")
		near(t, got.Left, tt.want.Left, "ParseMargins("+tt.in+").Left")
	}

	for _, in := range []string{"", "   ", "abc", "-5px", "5lightyears", "1px 2px 3px 4px 5px", "px"} {
		if _, err := ParseMargins(in); err == nil {
			t.Errorf("ParseMargins(%q): want an error", in)
		}
	}
}

func TestParseBool(t *testing.T) {
	for _, in := range []string{"true", "TRUE", "1", "yes", "on"} {
		if got, err := ParseBool(in); err != nil || !got {
			t.Errorf("ParseBool(%q) = %v, %v; want true", in, got, err)
		}
	}
	for _, in := range []string{"false", "FALSE", "0", "no", "off"} {
		if got, err := ParseBool(in); err != nil || got {
			t.Errorf("ParseBool(%q) = %v, %v; want false", in, got, err)
		}
	}
	if _, err := ParseBool("maybe"); err == nil {
		t.Error(`ParseBool("maybe"): want an error`)
	}
}

func TestParseScale(t *testing.T) {
	if got, err := ParseScale(""); err != nil || got != 0 {
		t.Errorf("ParseScale(%q) = %v, %v; want 0 (browser default)", "", got, err)
	}
	if got, err := ParseScale("0"); err != nil || got != 0 {
		t.Errorf("ParseScale(%q) = %v, %v; want 0 (browser default)", "0", got, err)
	}
	if got, err := ParseScale("0.9"); err != nil || got != 0.9 {
		t.Errorf(`ParseScale("0.9") = %v, %v; want 0.9`, got, err)
	}
	for _, in := range []string{"0.05", "2.5", "big"} {
		if _, err := ParseScale(in); err == nil {
			t.Errorf("ParseScale(%q): want an error", in)
		}
	}
}

func TestDefaultOptionsValidate(t *testing.T) {
	o := DefaultOptions()
	if err := o.Validate(); err != nil {
		t.Fatalf("DefaultOptions().Validate(): %v", err)
	}
	if o.PaperSize != Letter || o.Orientation != Portrait {
		t.Errorf("DefaultOptions() = %+v, want Letter portrait", o)
	}
	if o.PrintBackground || o.PreferCSSPageSize || o.Scale != 0 {
		t.Errorf("DefaultOptions() = %+v, want background, CSS page size and scale off", o)
	}
}

func TestOptionsValidateRejectsBadValues(t *testing.T) {
	tests := []struct {
		name string
		opts Options
	}{
		{"empty name", func() Options { o := DefaultOptions(); o.Name = "  "; return o }()},
		{"zero paper", func() Options { o := DefaultOptions(); o.PaperSize = PaperSize{}; return o }()},
		{"unknown orientation", func() Options { o := DefaultOptions(); o.Orientation = "Sideways"; return o }()},
		{"negative margin", func() Options { o := DefaultOptions(); o.Margins.Left = -0.1; return o }()},
		{"scale too small", func() Options { o := DefaultOptions(); o.Scale = 0.01; return o }()},
		{"scale too large", func() Options { o := DefaultOptions(); o.Scale = 3; return o }()},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := tt.opts.Validate(); err == nil {
				t.Fatalf("Validate() = nil, want an error")
			}
		})
	}
}

func TestOptionsFileName(t *testing.T) {
	tests := []struct {
		name string
		opts Options
	}{
		{"adds the pdf suffix", Options{Name: "Comprobante de Pago"}},
		{"keeps the pdf suffix", Options{Name: "Comprobante de Pago.pdf"}},
		{"keeps the upper case suffix", Options{Name: "Comprobante.PDF"}},
		{"drops the directory", Options{Name: "../../etc/passwd"}},
		{"drops a header injection", Options{Name: "a\"b\r\nc.pdf"}},
		{"falls back when empty", Options{Name: "   "}},
		{"falls back for a bare suffix", Options{Name: ".pdf"}},
	}
	want := map[string]string{
		"adds the pdf suffix":          "Comprobante de Pago.pdf",
		"keeps the pdf suffix":         "Comprobante de Pago.pdf",
		"keeps the upper case suffix":  "Comprobante.PDF",
		"drops the directory":          "passwd.pdf",
		"drops a header injection":     "a_b__c.pdf",
		"falls back when empty":        DefaultName,
		"falls back for a bare suffix": DefaultName,
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := tt.opts.FileName()
			if got != want[tt.name] {
				t.Errorf("FileName() = %q, want %q", got, want[tt.name])
			}
			for _, bad := range []string{"\r", "\n", `"`, "/", `\`} {
				if strings.Contains(got, bad) {
					t.Errorf("FileName() = %q, must not contain %q", got, bad)
				}
			}
		})
	}
}
