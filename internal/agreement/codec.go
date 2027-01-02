package agreement

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"strconv"
	"time"

	"github.com/Raizeo/AccordRail/internal/platform/money"
)

type exportedVersionV1 struct {
	Format             string             `json:"format"`
	VersionNumber      string             `json:"version_number"`
	EffectiveAt        string             `json:"effective_at"`
	ExpiresAt          *string            `json:"expires_at"`
	CurrencyCode       string             `json:"currency_code"`
	AcceptanceCriteria string             `json:"acceptance_criteria"`
	PaymentTermDays    string             `json:"payment_term_days"`
	LineItems          []exportedLineItem `json:"line_items"`
	Digest             string             `json:"digest"`
}

type exportedLineItem struct {
	LineID           string  `json:"line_id"`
	Description      string  `json:"description"`
	Quantity         string  `json:"quantity"`
	Unit             string  `json:"unit"`
	AmountMinor      string  `json:"amount_minor"`
	CurrencyCode     string  `json:"currency_code"`
	DeliveryDeadline *string `json:"delivery_deadline"`
}

// ExportVersion encodes an AgreementVersion and its canonical SHA-256 digest
// into a deterministic JSON document. Exact int64 fields are serialized as
// decimal strings to avoid floating-point rounding loss in external systems.
func ExportVersion(v AgreementVersion) ([]byte, error) {
	if !v.valid() {
		return nil, ErrInvalidVersion
	}
	if err := v.VerifyIntegrity(); err != nil {
		return nil, err
	}

	items := make([]exportedLineItem, len(v.terms.lineItems))
	for i, item := range v.terms.lineItems {
		items[i] = exportedLineItem{
			LineID:           item.lineID,
			Description:      item.description,
			Quantity:         strconv.FormatInt(item.quantity, 10),
			Unit:             item.unit,
			AmountMinor:      strconv.FormatInt(item.unitPrice.Amount(), 10),
			CurrencyCode:     item.unitPrice.Currency().Code(),
			DeliveryDeadline: formatOptionalUTC(item.deliveryDeadline),
		}
	}

	payload := exportedVersionV1{
		Format:             DigestFormatV1,
		VersionNumber:      strconv.FormatInt(v.number, 10),
		EffectiveAt:        v.effectiveAt.UTC().Format(time.RFC3339Nano),
		ExpiresAt:          formatOptionalUTC(v.expiresAt),
		CurrencyCode:       v.terms.currency.Code(),
		AcceptanceCriteria: v.terms.acceptanceCriteria,
		PaymentTermDays:    strconv.FormatInt(v.terms.paymentTermDays, 10),
		LineItems:          items,
		Digest:             v.digest.String(),
	}

	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(payload); err != nil {
		return nil, fmt.Errorf("%w: failed to encode exported version", ErrInvalidVersion)
	}
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n")), nil
}

// ImportVersion strictly decodes an exported AgreementVersion JSON document,
// rejects unknown fields and trailing data, parses decimal-string integers
// losslessly, and verifies the embedded VersionDigest in constant time.
func ImportVersion(data []byte) (AgreementVersion, VersionDigest, error) {
	if len(bytes.TrimSpace(data)) == 0 {
		return AgreementVersion{}, VersionDigest{}, fmt.Errorf("%w: empty payload", ErrInvalidVersion)
	}

	var raw exportedVersionV1
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&raw); err != nil {
		return AgreementVersion{}, VersionDigest{}, fmt.Errorf("%w: %w", ErrInvalidVersion, err)
	}
	var trailing any
	if err := dec.Decode(&trailing); !errorsIsEOF(err) {
		return AgreementVersion{}, VersionDigest{}, fmt.Errorf("%w: unexpected trailing data", ErrInvalidVersion)
	}

	if raw.Format != DigestFormatV1 {
		return AgreementVersion{}, VersionDigest{}, fmt.Errorf("%w: unsupported format", ErrInvalidVersion)
	}
	if raw.Digest == "" {
		return AgreementVersion{}, VersionDigest{}, ErrInvalidDigest
	}
	expectedDigest, err := ParseVersionDigest(raw.Digest)
	if err != nil {
		return AgreementVersion{}, VersionDigest{}, err
	}

	number, err := parseStrictInt64(raw.VersionNumber)
	if err != nil {
		return AgreementVersion{}, VersionDigest{}, fmt.Errorf("%w: invalid version_number", ErrInvalidVersion)
	}
	effectiveAt, err := parseStrictUTC(raw.EffectiveAt)
	if err != nil {
		return AgreementVersion{}, VersionDigest{}, fmt.Errorf("%w: invalid effective_at", ErrInvalidVersion)
	}
	expiresAt, err := parseOptionalStrictUTC(raw.ExpiresAt)
	if err != nil {
		return AgreementVersion{}, VersionDigest{}, fmt.Errorf("%w: invalid expires_at", ErrInvalidVersion)
	}
	paymentTermDays, err := parseStrictInt64(raw.PaymentTermDays)
	if err != nil {
		return AgreementVersion{}, VersionDigest{}, fmt.Errorf("%w: invalid payment_term_days", ErrInvalidTerms)
	}

	items := make([]LineItem, len(raw.LineItems))
	for i, ri := range raw.LineItems {
		qty, err := parseStrictInt64(ri.Quantity)
		if err != nil {
			return AgreementVersion{}, VersionDigest{}, fmt.Errorf("%w: invalid line item quantity", ErrInvalidTerms)
		}
		amountMinor, err := parseStrictInt64(ri.AmountMinor)
		if err != nil {
			return AgreementVersion{}, VersionDigest{}, fmt.Errorf("%w: invalid line item amount_minor", ErrInvalidTerms)
		}
		currency, err := money.ParseCurrency(ri.CurrencyCode)
		if err != nil {
			return AgreementVersion{}, VersionDigest{}, err
		}
		unitPrice, err := money.New(amountMinor, currency)
		if err != nil {
			return AgreementVersion{}, VersionDigest{}, err
		}
		deadline, err := parseOptionalStrictUTC(ri.DeliveryDeadline)
		if err != nil {
			return AgreementVersion{}, VersionDigest{}, fmt.Errorf("%w: invalid delivery_deadline", ErrInvalidTerms)
		}
		item, err := NewLineItem(ri.LineID, ri.Description, qty, ri.Unit, unitPrice, deadline)
		if err != nil {
			return AgreementVersion{}, VersionDigest{}, err
		}
		if item.lineID != ri.LineID || item.description != ri.Description || item.unit != ri.Unit {
			return AgreementVersion{}, VersionDigest{}, fmt.Errorf("%w: version %d", ErrDigestMismatch, number)
		}
		items[i] = item
	}

	terms, err := NewTerms(raw.CurrencyCode, items, raw.AcceptanceCriteria, paymentTermDays)
	if err != nil {
		return AgreementVersion{}, VersionDigest{}, err
	}
	if terms.currency.Code() != raw.CurrencyCode || terms.acceptanceCriteria != raw.AcceptanceCriteria {
		return AgreementVersion{}, VersionDigest{}, fmt.Errorf("%w: version %d", ErrDigestMismatch, number)
	}

	version, err := newAgreementVersion(number, VersionInput{
		EffectiveAt: effectiveAt,
		ExpiresAt:   expiresAt,
		Terms:       terms,
	})
	if err != nil {
		return AgreementVersion{}, VersionDigest{}, err
	}
	if err := version.VerifyDigest(expectedDigest); err != nil {
		return AgreementVersion{}, VersionDigest{}, err
	}
	return version, expectedDigest, nil
}

func errorsIsEOF(err error) bool {
	return err == io.EOF
}

func parseStrictInt64(raw string) (int64, error) {
	if raw == "" {
		return 0, fmt.Errorf("empty integer")
	}
	return strconv.ParseInt(raw, 10, 64)
}

func parseStrictUTC(raw string) (time.Time, error) {
	if raw == "" {
		return time.Time{}, fmt.Errorf("empty timestamp")
	}
	t, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil {
		return time.Time{}, err
	}
	return t.UTC(), nil
}

func parseOptionalStrictUTC(raw *string) (time.Time, error) {
	if raw == nil {
		return time.Time{}, nil
	}
	return parseStrictUTC(*raw)
}
