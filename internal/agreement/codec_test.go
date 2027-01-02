package agreement

import (
	"bytes"
	"encoding/json"
	"errors"
	"math"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Raizeo/AccordRail/internal/platform/money"
)

func buildCodecTestVersion(t *testing.T, currencyCode string, items []LineItem, expiresAt time.Time) AgreementVersion {
	t.Helper()
	terms, err := NewTerms(currencyCode, items, "Signed delivery receipt required", 30)
	if err != nil {
		t.Fatalf("NewTerms: %v", err)
	}
	agreement, err := NewAgreement(
		"agr-codec-1",
		"buyer-1",
		"seller-1",
		VersionInput{
			EffectiveAt: time.Date(2027, 1, 1, 10, 0, 0, 0, time.UTC),
			ExpiresAt:   expiresAt,
			Terms:       terms,
		},
	)
	if err != nil {
		t.Fatalf("New agreement: %v", err)
	}
	version, err := agreement.CurrentVersion()
	if err != nil {
		t.Fatalf("CurrentVersion: %v", err)
	}
	return version
}

func TestExportImportVersion_RoundTripMultiCurrencyAndMaxInt64(t *testing.T) {
	deadline := time.Date(2027, 2, 15, 18, 30, 0, 0, time.UTC)
	expires := time.Date(2027, 12, 31, 23, 59, 59, 0, time.UTC)

	cases := []struct {
		name     string
		currency string
		amount   int64
		quantity int64
	}{
		{"usd_2_decimals", "USD", 125050, 42},
		{"jpy_0_decimals", "JPY", 950000, 10},
		{"kwd_3_decimals", "KWD", 1234567, 7},
		{"usd_max_int64", "USD", math.MaxInt64, math.MaxInt64},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cur, err := money.ParseCurrency(tc.currency)
			if err != nil {
				t.Fatalf("ParseCurrency: %v", err)
			}
			price, err := money.New(tc.amount, cur)
			if err != nil {
				t.Fatalf("money.New: %v", err)
			}
			line1, err := NewLineItem("line-1", "Industrial Sensor", tc.quantity, "unit", price, deadline)
			if err != nil {
				t.Fatalf("NewLineItem 1: %v", err)
			}
			line2, err := NewLineItem("line-2", "Calibration Pack", 2, "box", price, time.Time{})
			if err != nil {
				t.Fatalf("NewLineItem 2: %v", err)
			}

			orig := buildCodecTestVersion(t, tc.currency, []LineItem{line1, line2}, expires)
			encoded, err := ExportVersion(orig)
			if err != nil {
				t.Fatalf("ExportVersion: %v", err)
			}

			// Exact int64 values must be serialized as JSON strings.
			wantAmountStr := `"` + strconv.FormatInt(tc.amount, 10) + `"`
			if !strings.Contains(string(encoded), `"amount_minor":`+wantAmountStr) {
				t.Fatalf("expected amount_minor serialized as string %s in %s", wantAmountStr, encoded)
			}

			got, digest, err := ImportVersion(encoded)
			if err != nil {
				t.Fatalf("ImportVersion: %v", err)
			}
			if !digest.Equal(orig.Digest()) {
				t.Fatalf("digest mismatch: got %s, want %s", digest, orig.Digest())
			}
			if got.VersionNumber() != orig.VersionNumber() {
				t.Fatalf("version mismatch: got %d, want %d", got.VersionNumber(), orig.VersionNumber())
			}
			gotItems := got.Terms().LineItems()
			if len(gotItems) != 2 {
				t.Fatalf("expected 2 items, got %d", len(gotItems))
			}
			if gotItems[0].UnitPrice().Amount() != tc.amount || gotItems[0].Quantity() != tc.quantity {
				t.Fatalf("item[0] precision lost: %#v", gotItems[0])
			}
			if !gotItems[0].DeliveryDeadline().Equal(deadline) {
				t.Fatalf("deadline mismatch: got %v, want %v", gotItems[0].DeliveryDeadline(), deadline)
			}
			if !gotItems[1].DeliveryDeadline().IsZero() {
				t.Fatalf("expected zero deadline for item[1], got %v", gotItems[1].DeliveryDeadline())
			}
		})
	}
}

func TestImportVersion_TamperReturnsErrDigestMismatch(t *testing.T) {
	usd, _ := money.ParseCurrency("USD")
	price, _ := money.New(500, usd)
	deadline := time.Date(2027, 3, 1, 0, 0, 0, 0, time.UTC)
	item, _ := NewLineItem("line-1", "Widget", 10, "unit", price, deadline)
	orig := buildCodecTestVersion(t, "USD", []LineItem{item}, time.Time{})
	encoded, err := ExportVersion(orig)
	if err != nil {
		t.Fatalf("ExportVersion: %v", err)
	}

	tampers := []struct {
		name   string
		mutate func(m map[string]any)
	}{
		{
			"quantity",
			func(m map[string]any) {
				m["line_items"].([]any)[0].(map[string]any)["quantity"] = "11"
			},
		},
		{
			"amount_minor",
			func(m map[string]any) {
				m["line_items"].([]any)[0].(map[string]any)["amount_minor"] = "501"
			},
		},
		{
			"currency_code",
			func(m map[string]any) {
				m["currency_code"] = "EUR"
				m["line_items"].([]any)[0].(map[string]any)["currency_code"] = "EUR"
			},
		},
		{
			"unit",
			func(m map[string]any) {
				m["line_items"].([]any)[0].(map[string]any)["unit"] = "kg"
			},
		},
		{
			"description",
			func(m map[string]any) {
				m["line_items"].([]any)[0].(map[string]any)["description"] = "Widget "
			},
		},
		{
			"deadline",
			func(m map[string]any) {
				m["line_items"].([]any)[0].(map[string]any)["delivery_deadline"] = "2027-03-02T00:00:00Z"
			},
		},
	}

	for _, tc := range tampers {
		t.Run(tc.name, func(t *testing.T) {
			var doc map[string]any
			if err := json.Unmarshal(encoded, &doc); err != nil {
				t.Fatalf("unmarshal: %v", err)
			}
			tc.mutate(doc)
			mutated, err := json.Marshal(doc)
			if err != nil {
				t.Fatalf("marshal: %v", err)
			}
			if _, _, err := ImportVersion(mutated); !errors.Is(err, ErrDigestMismatch) {
				t.Fatalf("expected ErrDigestMismatch for %s tamper, got %v", tc.name, err)
			}
		})
	}
}

func TestImportVersion_StrictValidationErrors(t *testing.T) {
	usd, _ := money.ParseCurrency("USD")
	price, _ := money.New(100, usd)
	item, _ := NewLineItem("line-1", "Bolt", 1, "unit", price, time.Time{})
	orig := buildCodecTestVersion(t, "USD", []LineItem{item}, time.Time{})
	encoded, err := ExportVersion(orig)
	if err != nil {
		t.Fatalf("ExportVersion: %v", err)
	}

	if _, _, err := ImportVersion([]byte("  ")); !errors.Is(err, ErrInvalidVersion) {
		t.Fatalf("expected ErrInvalidVersion on empty input, got %v", err)
	}

	// Trailing JSON token rejected.
	trailing := append(bytes.Clone(encoded), []byte(" {}")...)
	if _, _, err := ImportVersion(trailing); !errors.Is(err, ErrInvalidVersion) {
		t.Fatalf("expected ErrInvalidVersion on trailing token, got %v", err)
	}

	// Unknown JSON field rejected.
	var withExtra map[string]any
	_ = json.Unmarshal(encoded, &withExtra)
	withExtra["extra"] = "unexpected"
	extraBytes, _ := json.Marshal(withExtra)
	if _, _, err := ImportVersion(extraBytes); !errors.Is(err, ErrInvalidVersion) {
		t.Fatalf("expected ErrInvalidVersion on unknown field, got %v", err)
	}

	// Missing digest rejected.
	var noDigest map[string]any
	_ = json.Unmarshal(encoded, &noDigest)
	delete(noDigest, "digest")
	noDigestBytes, _ := json.Marshal(noDigest)
	if _, _, err := ImportVersion(noDigestBytes); !errors.Is(err, ErrInvalidDigest) {
		t.Fatalf("expected ErrInvalidDigest on missing digest, got %v", err)
	}

	// Invalid digest format rejected.
	var badDigest map[string]any
	_ = json.Unmarshal(encoded, &badDigest)
	badDigest["digest"] = "not-a-digest"
	badDigestBytes, _ := json.Marshal(badDigest)
	if _, _, err := ImportVersion(badDigestBytes); !errors.Is(err, ErrInvalidDigest) {
		t.Fatalf("expected ErrInvalidDigest on malformed digest, got %v", err)
	}

	// Export rejects invalid zero-value version.
	if _, err := ExportVersion(AgreementVersion{}); !errors.Is(err, ErrInvalidVersion) {
		t.Fatalf("expected ErrInvalidVersion when exporting zero version, got %v", err)
	}
}
