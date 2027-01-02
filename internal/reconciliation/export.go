package reconciliation

import (
	"encoding/csv"
	"errors"
	"io"
	"strings"
)

// ErrNilCSVWriter indicates that ExportDiscrepanciesCSV was called with a nil writer.
var ErrNilCSVWriter = errors.New("csv writer must not be nil")

// discrepancyCSVHeader is the canonical RFC 4180 column order matching Discrepancy fields.
var discrepancyCSVHeader = []string{
	"category",
	"line_id",
	"document_id",
	"expected",
	"actual",
	"difference",
	"unit_or_currency",
	"explanation",
}

// ExportDiscrepanciesCSV writes reconciliation discrepancies as deterministic
// RFC 4180 CSV with spreadsheet formula-injection neutralization.
//
// Free-text fields (category, line_id, document_id, unit_or_currency, and
// explanation) are always passed through sanitizeCSVCell. Numeric fields
// (expected, actual, and difference) preserve exact signed decimal integers
// verbatim while neutralizing any other string that begins with a dangerous
// spreadsheet trigger character.
func ExportDiscrepanciesCSV(w io.Writer, discrepancies []Discrepancy) error {
	if w == nil {
		return ErrNilCSVWriter
	}

	cw := csv.NewWriter(w)
	cw.UseCRLF = true

	if err := cw.Write(discrepancyCSVHeader); err != nil {
		return err
	}

	for _, d := range discrepancies {
		row := []string{
			sanitizeCSVCell(string(d.Category)),
			sanitizeCSVCell(d.LineID),
			sanitizeCSVCell(d.DocumentID),
			sanitizeCSVNumericCell(d.Expected),
			sanitizeCSVNumericCell(d.Actual),
			sanitizeCSVNumericCell(d.Difference),
			sanitizeCSVCell(d.UnitOrCurrency),
			sanitizeCSVCell(d.Explanation),
		}
		if err := cw.Write(row); err != nil {
			return err
		}
	}

	cw.Flush()
	return cw.Error()
}

// sanitizeCSVCell neutralizes spreadsheet formula-injection triggers by
// prefixing dangerous values (including those preceded by ASCII whitespace)
// with a single quote (').
func sanitizeCSVCell(s string) string {
	if s == "" {
		return ""
	}
	if isDangerousCSVLead(s[0]) {
		return "'" + s
	}
	trimmed := strings.TrimLeft(s, " \f\v")
	if trimmed != "" && isDangerousCSVLead(trimmed[0]) {
		return "'" + s
	}
	return s
}

func sanitizeCSVNumericCell(s string) string {
	if s == "" || isExactSignedInteger(s) {
		return s
	}
	return sanitizeCSVCell(s)
}

func isDangerousCSVLead(b byte) bool {
	switch b {
	case '=', '+', '-', '@', '\t', '\r', '\n':
		return true
	default:
		return false
	}
}

func isExactSignedInteger(s string) bool {
	if s == "" {
		return false
	}
	start := 0
	if s[0] == '-' {
		if len(s) == 1 {
			return false
		}
		start = 1
	}
	for i := start; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}
