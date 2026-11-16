package services

import "testing"

// The custody charge, checked against the brief's own worked example: a
// market value of 212,600 at 0.1% p.a. costs 24.66 a month, in the three
// parts the custodian's invoice shows.
func TestSpecialFundCustodyChargesMatchTheWorkedExample(t *testing.T) {
	charges := specialFundCustodyCharges(212_600, defaultSpecialFundRates())

	if charges.CustodyFee != 17.72 {
		t.Errorf("custody fee = %.2f, want 17.72 (212,600 × 0.1%% ÷ 12)", charges.CustodyFee)
	}
	if charges.ExciseDuty != 3.54 {
		t.Errorf("excise duty = %.2f, want 3.54 (17.72 × 20%%)", charges.ExciseDuty)
	}
	if charges.VAT != 3.40 {
		t.Errorf("VAT = %.2f, want 3.40 ((17.72 + 3.54) × 16%%)", charges.VAT)
	}
	if charges.Total != 24.66 {
		t.Errorf("total custody = %.2f, want 24.66", charges.Total)
	}
	// The three parts shown must add to the total shown, or a reader
	// checking the row by hand finds it does not foot.
	if sum := round2(charges.CustodyFee + charges.ExciseDuty + charges.VAT); sum != charges.Total {
		t.Errorf("the parts add to %.2f but the total reads %.2f", sum, charges.Total)
	}
}

// A month that earned something: the custodian is paid first and what is
// left is divided 70/30, with SIBK taking the remainder so the two shares
// add back to exactly the net.
func TestSpecialFundMonthWithProfitDividesTheNet(t *testing.T) {
	marketValue := 212_600.0
	rows := buildSpecialFundSchedule(monthIndexOrFail(t, "2026-06"), []specialFundMonthInput{
		{PlacedInMonth: 212_600, GrossProfit: 500, MarketValue: &marketValue},
	}, defaultSpecialFundRates())

	row := rows[0]
	if row.TotalCustody != 24.66 {
		t.Errorf("total custody = %.2f, want 24.66", row.TotalCustody)
	}
	if row.NetProfit != 475.34 {
		t.Errorf("net = %.2f, want 475.34 (500.00 − 24.66)", row.NetProfit)
	}
	if row.ClientShare != 332.74 {
		t.Errorf("client share = %.2f, want 332.74 (475.34 × 70%%)", row.ClientShare)
	}
	if row.FirmShare != 142.60 {
		t.Errorf("SIBK share = %.2f, want 142.60 (the remainder)", row.FirmShare)
	}
	if sum := round2(row.ClientShare + row.FirmShare); sum != row.NetProfit {
		t.Errorf("the shares add to %.2f but the net is %.2f — SIBK takes the remainder precisely so they cannot drift",
			sum, row.NetProfit)
	}
	if row.Basis != specialFundBasisProfitLessFees {
		t.Errorf("basis = %q, want %q", row.Basis, specialFundBasisProfitLessFees)
	}
	if row.MarketValueEstimated {
		t.Error("the market value was recorded, so the row must not read as an estimate")
	}
}

// A month that earned nothing still bears the custodian's charge: the net is
// a cost, and it is shared in the same ratio rather than falling wholly on
// either party.
func TestSpecialFundMonthWithNoProfitIsACostSharedTheSameWay(t *testing.T) {
	marketValue := 212_600.0
	rows := buildSpecialFundSchedule(monthIndexOrFail(t, "2026-07"), []specialFundMonthInput{
		{GrossProfit: 0, MarketValue: &marketValue},
	}, defaultSpecialFundRates())

	row := rows[0]
	if row.NetProfit != -24.66 {
		t.Errorf("net = %.2f, want -24.66 — the custody charge stands with no profit to meet it", row.NetProfit)
	}
	if row.ClientShare != -17.26 {
		t.Errorf("client share = %.2f, want -17.26", row.ClientShare)
	}
	if row.FirmShare != -7.40 {
		t.Errorf("SIBK share = %.2f, want -7.40", row.FirmShare)
	}
	if sum := round2(row.ClientShare + row.FirmShare); sum != row.NetProfit {
		t.Errorf("the shares add to %.2f but the net is %.2f", sum, row.NetProfit)
	}
	if row.Basis != specialFundBasisFeesOnly {
		t.Errorf("basis = %q, want %q — there is no profit to be less of", row.Basis, specialFundBasisFeesOnly)
	}
}

// Subscriptions on different dates are top-ups of one holding, so the total
// placed runs on rather than each standing alone — the brief's own three
// placements coming to 212,600.
func TestSpecialFundPlacementsRollIntoOneRunningTotal(t *testing.T) {
	rows := buildSpecialFundSchedule(monthIndexOrFail(t, "2026-02"), []specialFundMonthInput{
		{PlacedInMonth: 42_000},  // Feb
		{},                       // Mar
		{},                       // Apr
		{PlacedInMonth: 34_833},  // May
		{PlacedInMonth: 135_767}, // Jun
	}, defaultSpecialFundRates())

	if len(rows) != 5 {
		t.Fatalf("got %d months, want 5 — a month nothing was placed in still bears a custody charge", len(rows))
	}
	wantToDate := []float64{42_000, 42_000, 42_000, 76_833, 212_600}
	for i, want := range wantToDate {
		if rows[i].PlacedToDate != want {
			t.Errorf("%s placed to date = %.2f, want %.2f", rows[i].Month, rows[i].PlacedToDate, want)
		}
	}
	if totals := totalSpecialFundSchedule(rows); totals.Placed != 212_600 {
		t.Errorf("total placed = %.2f, want 212600.00", totals.Placed)
	}
	// Every month is charged, including the three that saw no subscription.
	for _, row := range rows {
		if row.TotalCustody <= 0 {
			t.Errorf("%s bears no custody charge — the custodian charges on the value held, not on activity", row.Month)
		}
	}
}

// With no month-end value recorded the schedule states its own estimate —
// what has gone in plus what the month made — and marks the row, since that
// is the figure a month may not be closed on.
func TestSpecialFundEstimatesAMarketValueUntilOneIsRecorded(t *testing.T) {
	rows := buildSpecialFundSchedule(monthIndexOrFail(t, "2026-06"), []specialFundMonthInput{
		{PlacedInMonth: 212_600, GrossProfit: 500},
	}, defaultSpecialFundRates())

	row := rows[0]
	if !row.MarketValueEstimated {
		t.Fatal("no market value was recorded, so the row must say it is an estimate")
	}
	if row.MarketValue != 213_100 {
		t.Errorf("estimated market value = %.2f, want 213100.00 (212,600 placed + 500 profit)", row.MarketValue)
	}
}

// A closed month stands exactly as it was signed off. Reworking it under
// today's rates is the one thing that must not happen: the custodian billed
// what it billed, and a later change of rate does not reach back.
func TestSpecialFundClosedMonthIsNotReworkedUnderNewRates(t *testing.T) {
	snapshot := SpecialFundMonthRow{
		PlacedInMonth: 212_600, PlacedToDate: 212_600,
		GrossProfit: 500, MarketValue: 212_600,
		CustodyFee: 17.72, ExciseDuty: 3.54, VAT: 3.40, TotalCustody: 24.66,
		NetProfit: 475.34, ClientShare: 332.74, FirmShare: 142.60,
		Basis: specialFundBasisProfitLessFees,
		Rates: defaultSpecialFundRates(),
	}
	// The fund has since been renegotiated to a much heavier charge and a
	// different split.
	renegotiated := SpecialFundRates{
		CustodyRatePct: 1.0, ExciseDutyPct: 20, VATPct: 16, ClientSharePct: 50,
	}
	rows := buildSpecialFundSchedule(monthIndexOrFail(t, "2026-06"), []specialFundMonthInput{
		{PlacedInMonth: 212_600, GrossProfit: 500, Closed: true, Snapshot: &snapshot},
		{GrossProfit: 0},
	}, renegotiated)

	closed := rows[0]
	if closed.TotalCustody != 24.66 || closed.ClientShare != 332.74 || closed.FirmShare != 142.60 {
		t.Errorf("the closed month was reworked: custody %.2f, client %.2f, SIBK %.2f — want 24.66 / 332.74 / 142.60",
			closed.TotalCustody, closed.ClientShare, closed.FirmShare)
	}
	if closed.Rates.ClientSharePct != 70 {
		t.Errorf("the closed month reads a %.2f%% client share, want the 70%% it was closed on",
			closed.Rates.ClientSharePct)
	}
	if closed.Month != "2026-06" {
		t.Errorf("closed month = %q, want 2026-06", closed.Month)
	}

	// The month after it is open, so it does take the new rates — and it
	// opens on the closed month's own running total.
	open := rows[1]
	if open.Rates.ClientSharePct != 50 {
		t.Errorf("the open month reads a %.2f%% client share, want the renegotiated 50%%",
			open.Rates.ClientSharePct)
	}
	if open.PlacedToDate != 212_600 {
		t.Errorf("the open month opens on %.2f placed, want 212600.00 carried from the closed month",
			open.PlacedToDate)
	}
}

// The schedule's own total placed must equal the holding's, since with no
// market value recorded the custodian's charge is struck on placed-to-date:
// a subscription missing from the schedule under-charges every month after
// it, silently.
func TestSpecialFundScheduleChargesOnEveryMonthEvenWithNothingPlacedInIt(t *testing.T) {
	rows := buildSpecialFundSchedule(monthIndexOrFail(t, "2026-09"), []specialFundMonthInput{
		{PlacedInMonth: 7_694.68},
		{},
		{},
	}, defaultSpecialFundRates())

	for _, row := range rows {
		if row.PlacedToDate != 7_694.68 {
			t.Errorf("%s placed to date = %.2f, want 7694.68 carried forward", row.Month, row.PlacedToDate)
		}
		// Nothing recorded, so each month charges on its own estimate — and
		// that estimate is the money actually in.
		if !row.MarketValueEstimated || row.MarketValue != 7_694.68 {
			t.Errorf("%s estimated market value = %.2f (estimated=%v), want 7694.68 estimated",
				row.Month, row.MarketValue, row.MarketValueEstimated)
		}
		if row.TotalCustody <= 0 {
			t.Errorf("%s bears no custody charge", row.Month)
		}
	}
	if totals := totalSpecialFundSchedule(rows); totals.Placed != 7_694.68 {
		t.Errorf("schedule total placed = %.2f, want the holding's own 7694.68", totals.Placed)
	}
}

func monthIndexOrFail(t *testing.T, month string) int {
	t.Helper()
	index, ok := monthIndex(month)
	if !ok {
		t.Fatalf("could not read %q as a month", month)
	}
	return index
}
