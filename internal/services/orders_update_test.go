package services

import (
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
