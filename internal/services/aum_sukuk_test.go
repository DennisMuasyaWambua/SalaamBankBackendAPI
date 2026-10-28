package services

import (
	"testing"

	"fundmanagementbackend/internal/models"
)

// A sukuk is held in the book at its clean value — what was paid for the
// paper itself — not at its nominal. Paper bought at 98 is 980,000 of assets
// under management against a 1,000,000 face, and the 25,000 of accrued
// profit bought from the seller is a receivable, not a holding.
//
// The fixture is the hand-worked one the pricing sheet is pinned against, so
// the two can never drift apart: see TestSukukBreakdownHandWorked.
func sukukAtNinetyEight() models.Order {
	trade := "2026-04-01"
	return models.Order{
		AssetClass:    "Sukuk",
		Amount:        1_000_000,
		Currency:      "USD",
		PriceRate:     10,
		PlacementDate: &trade,
		Details: models.OrderDetails{
			"pricing_basis":     "Clean Price",
			"price_pct_nominal": "98",
			"coupon_frequency":  "Semi-annual",
			"day_count_basis":   "Actual/360",
			"last_coupon_date":  "2026-01-01",
		},
	}
}

func TestOrderAUMAmountValuesASukukAtItsCleanValue(t *testing.T) {
	order := sukukAtNinetyEight()

	if got := orderAUMAmount(order); got != 980_000 {
		t.Errorf("sukuk AUM = %.2f, want 980000 — the clean value, not the %.2f nominal",
			got, order.Amount)
	}

	// The accrued profit paid on top is deliberately not part of it.
	breakdown := computeSukukBreakdown(order)
	if got := orderAUMAmount(order); got == breakdown.DirtyAmount {
		t.Errorf("sukuk was valued at its dirty amount %.2f, which includes %.2f of accrued profit",
			breakdown.DirtyAmount, breakdown.AccruedProfit)
	}
}

// A sukuk quoted dirty is still held at its clean value: the basis it was
// entered on decides how the price is read, not what the holding is worth.
func TestOrderAUMAmountValuesADirtyQuotedSukukCleanToo(t *testing.T) {
	order := sukukAtNinetyEight()
	order.Details["pricing_basis"] = "Dirty Price"
	order.Details["price_pct_nominal"] = "100.5"

	breakdown := computeSukukBreakdown(order)
	if breakdown.CleanPricePct != 98 {
		t.Fatalf("clean price derived as %.3f, want 98 — the fixture has moved", breakdown.CleanPricePct)
	}
	if got := orderAUMAmount(order); got != 980_000 {
		t.Errorf("dirty-quoted sukuk AUM = %.2f, want 980000", got)
	}
}

// Every other class is held at its own amount, untouched.
func TestOrderAUMAmountLeavesEveryOtherClassAtItsAmount(t *testing.T) {
	for _, class := range []string{"Fixed Deposit", "Private Credit", "Property", ""} {
		order := models.Order{AssetClass: class, Amount: 250_000, Currency: "USD"}
		if got := orderAUMAmount(order); got != 250_000 {
			t.Errorf("%q valued at %.2f, want its amount 250000", class, got)
		}
	}
}

// A sukuk captured without enough to price it keeps its nominal rather than
// falling out of the book.
func TestOrderAUMAmountFallsBackToNominalWhereASukukCannotBePriced(t *testing.T) {
	order := models.Order{AssetClass: "Sukuk", Amount: 1_000_000, Currency: "USD"}
	if got := orderAUMAmount(order); got != 1_000_000 {
		t.Errorf("unpriced sukuk valued at %.2f, want the 1000000 nominal", got)
	}
}
