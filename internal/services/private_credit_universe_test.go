package services

import (
	"testing"

	"fundmanagementbackend/internal/models"
)

// The line the universe shows for a facility is worked out from the same
// schedule the facility is billed on, so the two must agree. The query that
// loads the rows is not exercised here — none of this package's tests reach
// a database — but the derivation from one row is, which is where the
// arithmetic lives.

func awaleRow() privateCreditRow {
	disbursed := "2025-12-01"
	return privateCreditRow{
		OrderID:       "ord-1",
		OrderNumber:   "ORD-0001",
		Counterparty:  "Awale Enterprise Limited",
		Currency:      "USD",
		Amount:        1_430_307.69,
		PriceRate:     9,
		Status:        OrderApproved,
		PlacementDate: &disbursed,
		Details: models.OrderDetails{
			"structure":              "Murabaha",
			detailFacilityYears:      "4",
			detailRepaymentFrequency: "Semi-Monthly",
			detailCustodyFeePct:      "1",
			detailClientSharePct:     "30",
		},
	}
}

func TestUniverseFacilityAgreesWithItsSchedule(t *testing.T) {
	facility := privateCreditFacilityFor(awaleRow(), day("2026-01-01"), nil)

	if facility.Unscheduled != "" {
		t.Fatalf("facility read as unscheduled: %s", facility.Unscheduled)
	}
	// The workbook's own figures, the same ones
	// TestFacilityMatchesTheReportingWorkbook pins on the schedule itself.
	for _, want := range []struct {
		what string
		got  float64
		then float64
	}{
		{"principal", facility.Principal, 1_430_307.69},
		{"financed principal", facility.FinancedPrincipal, 1_430_307.69},
		{"total profit", facility.TotalProfit, 514_910.77},
		{"cost price", facility.CostPrice, 1_945_218.46},
		{"payment", facility.PaymentPerRepayment, 20_262.69},
		{"custody fee", facility.TotalCustodyFee, 5_149.44},
		{"outstanding", facility.Outstanding, 1_430_307.69},
	} {
		if want.got != want.then {
			t.Errorf("%s = %.2f, want %.2f", want.what, want.got, want.then)
		}
	}
	if facility.Repayments != 96 || facility.Years != 4 || facility.PeriodsPerYear != 24 {
		t.Errorf("term = %d repayments over %.2f years at %d a year, want 96 / 4 / 24",
			facility.Repayments, facility.Years, facility.PeriodsPerYear)
	}
	if facility.FinalDue != "2029-11-24" {
		t.Errorf("final repayment falls %s, want 2029-11-24", facility.FinalDue)
	}
	// Nothing collected yet, and by 1 January two repayments have fallen due
	// unpaid — the December 12th and 24th.
	if facility.RepaymentsCollected != 0 || facility.RepaymentsDueUnpaid != 2 {
		t.Errorf("%d collected and %d due unpaid, want 0 and 2",
			facility.RepaymentsCollected, facility.RepaymentsDueUnpaid)
	}
	if facility.NextDue != "2025-12-12" {
		t.Errorf("next repayment is %s, want 2025-12-12", facility.NextDue)
	}
	// The shares add back to what there is to share, as they do on the
	// schedule: no money appears or disappears in the rollup.
	if got := round2(facility.TotalClient + facility.TotalFirm); got != round2(facility.TotalProfit-facility.TotalCustodyFee) {
		t.Errorf("shares add to %.2f, want the net profit %.2f",
			got, round2(facility.TotalProfit-facility.TotalCustodyFee))
	}
}

// An advance is never financed, so the universe's line must show the
// financed principal earning, not the gross.
func TestUniverseFacilityExcludesTheAdvance(t *testing.T) {
	row := awaleRow()
	row.Amount = 1_200_000
	row.Details[detailFacilityYears] = "1"
	row.Details[detailRepaymentFrequency] = "Monthly"
	row.Details[detailAdvance] = "200000"

	facility := privateCreditFacilityFor(row, day("2026-01-01"), nil)
	if facility.Advance != 200_000 || facility.FinancedPrincipal != 1_000_000 {
		t.Fatalf("advance %.2f leaves %.2f financed, want 200000.00 and 1000000.00",
			facility.Advance, facility.FinancedPrincipal)
	}
	if facility.TotalProfit != 90_000 {
		t.Errorf("profit = %.2f, want 90000.00 (the financed million at 9%%)", facility.TotalProfit)
	}
	if facility.Outstanding != 1_000_000 {
		t.Errorf("outstanding = %.2f, want 1000000.00 — the advance is not owing",
			facility.Outstanding)
	}
}

// A facility whose terms will not expand into a schedule is still listed,
// with the reason against it, so the section and the placement rows always
// carry the same orders.
func TestUniverseListsAFacilityThatWillNotSchedule(t *testing.T) {
	row := awaleRow()
	delete(row.Details, detailFacilityYears)

	facility := privateCreditFacilityFor(row, day("2026-01-01"), nil)
	if facility.Unscheduled == "" {
		t.Error("a facility with no term and no repayment count should say it has no schedule")
	}
	// Still a real ticket on the book: the principal stands, nothing is
	// claimed to be earned on it.
	if facility.Principal != 1_430_307.69 || facility.TotalProfit != 0 {
		t.Errorf("unscheduled facility shows %.2f principal and %.2f profit, want the principal and nothing earned",
			facility.Principal, facility.TotalProfit)
	}
}

// The split in force today is what the universe shows, even where the
// facility has been renegotiated since it was written — the schedule itself
// carries the figure each repayment was actually divided on.
func TestUniverseShowsTheSplitInForceNow(t *testing.T) {
	row := awaleRow()
	row.Details[detailShareChanges] = "2026-08=80"

	before := privateCreditFacilityFor(row, day("2026-07-31"), nil)
	if before.ClientSharePct != 30 || before.FirmSharePct != 70 {
		t.Errorf("before the change the split reads %.0f/%.0f, want 30/70",
			before.ClientSharePct, before.FirmSharePct)
	}

	after := privateCreditFacilityFor(row, day("2026-08-01"), nil)
	if after.ClientSharePct != 80 || after.FirmSharePct != 20 {
		t.Errorf("after the change the split reads %.0f/%.0f, want 80/20",
			after.ClientSharePct, after.FirmSharePct)
	}
}
