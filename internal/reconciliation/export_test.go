package reconciliation

import (
	"bytes"
	"encoding/csv"
	"errors"
	"strings"
	"testing"
)

type errWriter struct {
	err error
}

func (e errWriter) Write([]byte) (int, error) {
	return 0, e.err
}

func TestExportDiscrepanciesCSV_EmptyAndNilWriter(t *testing.T) {
	if err := ExportDiscrepanciesCSV(nil, nil); !errors.Is(err, ErrNilCSVWriter) {
		t.Fatalf("expected ErrNilCSVWriter, got %v", err)
	}

	var buf bytes.Buffer
	if err := ExportDiscrepanciesCSV(&buf, nil); err != nil {
		t.Fatalf("unexpected error for nil slice: %v", err)
	}
	want := "category,line_id,document_id,expected,actual,difference,unit_or_currency,explanation\r\n"
	if buf.String() != want {
		t.Fatalf("got %q, want %q", buf.String(), want)
	}

	buf.Reset()
	if err := ExportDiscrepanciesCSV(&buf, []Discrepancy{}); err != nil {
		t.Fatalf("unexpected error for empty slice: %v", err)
	}
	if buf.String() != want {
		t.Fatalf("got %q, want %q", buf.String(), want)
	}
}

func TestExportDiscrepanciesCSV_MultiRowQuotingAndPreservedIntegers(t *testing.T) {
	items := []Discrepancy{
		{
			Category:       CategoryUnitPriceMismatch,
			LineID:         "line-1",
			DocumentID:     `INV-"42",A`,
			Expected:       "1000",
			Actual:         "850",
			Difference:     "-150",
			UnitOrCurrency: "USD",
			Explanation:    "Line 1\ncontains \"quotes\", commas",
		},
		{
			Category:       CategoryCurrencyMismatch,
			LineID:         "line-2",
			DocumentID:     "INV-43",
			Expected:       "USD",
			Actual:         "EUR",
			Difference:     "",
			UnitOrCurrency: "USD",
			Explanation:    "currency differs",
		},
	}

	var buf bytes.Buffer
	if err := ExportDiscrepanciesCSV(&buf, items); err != nil {
		t.Fatalf("ExportDiscrepanciesCSV failed: %v", err)
	}

	if !strings.Contains(buf.String(), "\r\n") {
		t.Fatalf("expected CRLF line endings per RFC 4180, got %q", buf.String())
	}

	records, err := csv.NewReader(bytes.NewReader(buf.Bytes())).ReadAll()
	if err != nil {
		t.Fatalf("output must be valid RFC 4180 CSV: %v", err)
	}
	if len(records) != 3 {
		t.Fatalf("expected 3 records (header + 2 rows), got %d", len(records))
	}

	row1 := records[1]
	if row1[2] != `INV-"42",A` {
		t.Fatalf("document_id mismatch: got %q", row1[2])
	}
	if row1[5] != "-150" {
		t.Fatalf("expected genuine signed integer difference '-150' preserved, got %q", row1[5])
	}
	if row1[7] != "Line 1\ncontains \"quotes\", commas" {
		t.Fatalf("explanation mismatch: got %q", row1[7])
	}

	row2 := records[2]
	if row2[3] != "USD" || row2[4] != "EUR" || row2[5] != "" {
		t.Fatalf("unexpected row2 numeric/currency cells: %#v", row2)
	}
}

func TestExportDiscrepanciesCSV_FormulaInjectionNeutralization(t *testing.T) {
	payloads := []struct {
		in   string
		want string
	}{
		{"=1+1", "'=1+1"},
		{"=CMD|' /C calc'!A0", "'=CMD|' /C calc'!A0"},
		{"@SUM(A1:A2)", "'@SUM(A1:A2)"},
		{"+cmd|'/c dir'", "'+cmd|'/c dir'"},
		{"-2+3", "'-2+3"},
		{"\t=1+1", "'\t=1+1"},
		{"\r=1+1", "'\r=1+1"},
		{"\n=1+1", "'\n=1+1"},
		{"  =1+1", "'  =1+1"},
		{"   @SUM(1,2)", "'   @SUM(1,2)"},
		{"safe text", "safe text"},
		{"", ""},
	}

	for _, tc := range payloads {
		if got := sanitizeCSVCell(tc.in); got != tc.want {
			t.Errorf("sanitizeCSVCell(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}

	discrepancies := []Discrepancy{
		{
			Category:       CategoryInvoiceTotalMismatch,
			LineID:         "=1+1",
			DocumentID:     "@SUM(A1)",
			Expected:       "+cmd",
			Actual:         "-2+3",
			Difference:     "\t=1",
			UnitOrCurrency: "  =1",
			Explanation:    "  =HYPERLINK(\"http://evil.example\")",
		},
	}

	var buf bytes.Buffer
	if err := ExportDiscrepanciesCSV(&buf, discrepancies); err != nil {
		t.Fatalf("ExportDiscrepanciesCSV failed: %v", err)
	}

	records, err := csv.NewReader(bytes.NewReader(buf.Bytes())).ReadAll()
	if err != nil {
		t.Fatalf("invalid CSV output: %v", err)
	}
	wantRow := []string{
		string(CategoryInvoiceTotalMismatch),
		"'=1+1",
		"'@SUM(A1)",
		"'+cmd",
		"'-2+3",
		"'\t=1",
		"'  =1",
		"'  =HYPERLINK(\"http://evil.example\")",
	}
	for i, want := range wantRow {
		if records[1][i] != want {
			t.Errorf("col %d: got %q, want %q", i, records[1][i], want)
		}
	}
}

func TestExportDiscrepanciesCSV_PropagatesWriteError(t *testing.T) {
	sentinel := errors.New("disk full")
	err := ExportDiscrepanciesCSV(errWriter{err: sentinel}, []Discrepancy{{Explanation: "x"}})
	if !errors.Is(err, sentinel) {
		t.Fatalf("expected %v, got %v", sentinel, err)
	}
}
