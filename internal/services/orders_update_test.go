package services

import (
	"maps"
	"testing"

	"fundmanagementbackend/internal/models"
)

// A placement's own detail — its label, counterparty, maturity, rationale,
// detail fields — is never struck into a ledger row, so correcting any of
// it must read as unchanged by this check regardless of whether the order
// has posted. Only its financial terms are gated.
func TestOrderFinancialTermsChangedIgnoresDescriptiveFields(t *testing.T) {
	date := "2026-01-15"
	before := models.Order{
		PortfolioID: "pf-1", Amount: 1_000_000, Currency: "USD",
		PriceRate: 4.5, PlacementDate: &date,
	}
	same := updatedOrderTerms{
		PortfolioID: "pf-1", Amount: 1_000_000, Currency: "USD",
		PriceRate: 4.5, PlacementDate: date,
	}
	if orderFinancialTermsChanged(before, same) {
		t.Error("identical financial terms read as changed")
	}
}

// A stored placement date can carry a full RFC3339 timestamp — exactly what
// GORM hands back for a DATE column — where the request's own has already
// been trimmed to just "2026-11-11" by optionalDate. The two must compare
// equal when they name the same day: this is precisely the gap that made
// every edit to an order's own descriptive fields look like a financial
// change and get refused, regardless of what was actually being corrected.
func TestOrderFinancialTermsChangedToleratesStoredDateTimestamp(t *testing.T) {
	stored := "2026-11-11T00:00:00Z"
	before := models.Order{
		PortfolioID: "pf-1", Amount: 45_000, Currency: "USD",
		PriceRate: 3.25, PlacementDate: &stored,
	}
	same := updatedOrderTerms{
		PortfolioID: "pf-1", Amount: 45_000, Currency: "USD",
		PriceRate: 3.25, PlacementDate: "2026-11-11",
	}
	if orderFinancialTermsChanged(before, same) {
		t.Error("the same day, spelled with and without a time suffix, read as a changed placement date")
	}
}

// A placement with no placement date on file compares equal to a request
// that also submits none — optionalDatePtr must read a nil pointer back as
// the same "" optionalDate itself produces for an absent date, or an order
// that has simply never carried one would always appear to have "changed".
func TestOrderFinancialTermsChangedHandlesNoPlacementDate(t *testing.T) {
	before := models.Order{
		PortfolioID: "pf-1", Amount: 500, Currency: "KES", PriceRate: 0, PlacementDate: nil,
	}
	same := updatedOrderTerms{PortfolioID: "pf-1", Amount: 500, Currency: "KES", PriceRate: 0, PlacementDate: ""}
	if orderFinancialTermsChanged(before, same) {
		t.Error("two orders with no placement date at all read as changed")
	}
}

// Rounding noise — the same amount written back after a round-trip through
// a form field — must never itself look like a change; only an amount a
// reader actually typed something different into should.
func TestOrderFinancialTermsChangedComparesAmountRounded(t *testing.T) {
	date := "2026-01-15"
	before := models.Order{
		PortfolioID: "pf-1", Amount: 1_000_000.004, Currency: "USD",
		PriceRate: 4.5, PlacementDate: &date,
	}
	same := updatedOrderTerms{
		PortfolioID: "pf-1", Amount: 1_000_000, Currency: "USD",
		PriceRate: 4.5, PlacementDate: date,
	}
	if orderFinancialTermsChanged(before, same) {
		t.Error("1,000,000.004 and 1,000,000 round to the same cent and should not read as changed")
	}

	changed := same
	changed.Amount = 1_000_001
	if !orderFinancialTermsChanged(before, changed) {
		t.Error("a genuinely different amount was not caught")
	}
}

// Each financial field is checked, one at a time, so a request that moves
// exactly one of them is caught regardless of which.
func TestOrderFinancialTermsChangedCatchesEachLockedField(t *testing.T) {
	date := "2026-01-15"
	base := models.Order{
		PortfolioID: "pf-1", Amount: 1_000, Currency: "USD", PriceRate: 4.5, PlacementDate: &date,
	}
	baseline := updatedOrderTerms{
		PortfolioID: "pf-1", Amount: 1_000, Currency: "USD", PriceRate: 4.5, PlacementDate: date,
	}

	cases := []struct {
		name string
		edit func(updatedOrderTerms) updatedOrderTerms
	}{
		{"portfolio", func(t updatedOrderTerms) updatedOrderTerms { t.PortfolioID = "pf-2"; return t }},
		{"amount", func(t updatedOrderTerms) updatedOrderTerms { t.Amount = 2_000; return t }},
		{"currency", func(t updatedOrderTerms) updatedOrderTerms { t.Currency = "KES"; return t }},
		{"rate", func(t updatedOrderTerms) updatedOrderTerms { t.PriceRate = 5; return t }},
		{"placement date", func(t updatedOrderTerms) updatedOrderTerms { t.PlacementDate = "2026-02-01"; return t }},
	}
	for _, check := range cases {
		if !orderFinancialTermsChanged(base, check.edit(baseline)) {
			t.Errorf("changing only the %s was not caught", check.name)
		}
	}
}

// A fixed deposit's or sukuk's own withholding tax, custody fee, client
// share and day-count fields feed the schedule's own arithmetic exactly as
// price_rate does — editing one of them once anything has posted silently
// moves what every already-posted month *should* read without moving what
// was actually posted, the same disagreement this whole file's checks exist
// to prevent for the rate. This is the regression test for exactly that:
// ODR000037 had its client_share_pct moved from 80 to 70 after five months
// were already posted at 80/20, and nothing caught it.
func TestFixedDepositDetailsLockedCatchesEachProfitMathField(t *testing.T) {
	base := models.OrderDetails{
		"withholding_tax_pct": "15", "final_withholding_tax_pct": "15",
		"custody_fee_pct": "0.1", "custody_fee_basis": "Principal (% p.a.)",
		"client_share_pct": "80", "day_count": "End – start (As specified)",
	}
	cases := []struct {
		key, newValue string
	}{
		{"withholding_tax_pct", "20"},
		{"final_withholding_tax_pct", "20"},
		{"custody_fee_pct", "0.2"},
		{"custody_fee_basis", "Gross profit (% of profit)"},
		{"client_share_pct", "70"},
		{"day_count", "Actual/365"},
	}
	for _, class := range []string{"Fixed Deposit", "Sukuk"} {
		for _, check := range cases {
			after := models.OrderDetails{}
			maps.Copy(after, base)
			after[check.key] = check.newValue
			if !fixedDepositDetailsLocked(class, base, after) {
				t.Errorf("%s: changing only %s was not caught", class, check.key)
			}
		}
	}
}

// A descriptive field this check does not cover — the bank name, say —
// moves freely even once posted, same as everywhere else in this file.
func TestFixedDepositDetailsLockedIgnoresOtherFields(t *testing.T) {
	before := models.OrderDetails{"bank": "Absa Bank Kenya", "client_share_pct": "70"}
	after := models.OrderDetails{"bank": "Equity Bank", "client_share_pct": "70"}
	if fixedDepositDetailsLocked("Fixed Deposit", before, after) {
		t.Error("a descriptive field with no bearing on the schedule's own math was caught")
	}
}

// Private Financing does not use these keys at all, so it is never locked
// by this check regardless of what moves in its own Details.
func TestFixedDepositDetailsLockedIgnoresOtherAssetClasses(t *testing.T) {
	before := models.OrderDetails{"client_share_pct": "80"}
	after := models.OrderDetails{"client_share_pct": "70"}
	if fixedDepositDetailsLocked("Private Financing", before, after) {
		t.Error("an asset class that never reads these keys was locked by them")
	}
}
