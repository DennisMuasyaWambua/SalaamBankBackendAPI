package services

import (
	"strings"
	"testing"
)

// The report rolls months up into the period the desk reads them over, so what
// is pinned here is that the roll-up neither invents nor loses money: every
// period is its months added, and the periods still add to the term.
//
// The worked example is the one fixed_deposit_profit_test.go uses — USD
// 1,000,000 at 4.25%, placed 1 January 2026, maturing 12 August 2026, as of
// 31 July 2026 — whose monthly gross profit runs:
//
//	Jan 3541.67  Feb 3187.50  Mar 3541.67  Apr 3423.61
//	May 3541.67  Jun 3423.61  Jul 3541.67  Aug 1298.60   = 25,500.00

func TestAggregateProfitPeriodsMonthlyLeavesTheSeriesAlone(t *testing.T) {
	months := exampleMonths(t)
	rows := aggregateProfitPeriods(months, ProfitPeriodMonthly)

	if len(rows) != len(months) {
		t.Fatalf("monthly = %d rows, want the %d months unchanged", len(rows), len(months))
	}
	for i, row := range rows {
		if row.Period != months[i].Period || row.Label != months[i].Label {
			t.Errorf("row %d = %s/%s, want %s/%s", i, row.Period, row.Label, months[i].Period, months[i].Label)
		}
		if row.GrossProfit != months[i].GrossProfit || row.TotalExpenses != months[i].TotalExpenses {
			t.Errorf("%s: gross/expenses = %.2f/%.2f, want %.2f/%.2f", row.Label,
				row.GrossProfit, row.TotalExpenses, months[i].GrossProfit, months[i].TotalExpenses)
		}
		if row.Days != months[i].Days || row.Elapsed != months[i].Elapsed {
			t.Errorf("%s: days/elapsed = %d/%v, want %d/%v", row.Label,
				row.Days, row.Elapsed, months[i].Days, months[i].Elapsed)
		}
	}
}

func TestAggregateProfitPeriodsQuarterly(t *testing.T) {
	rows := aggregateProfitPeriods(exampleMonths(t), ProfitPeriodQuarterly)

	if len(rows) != 3 {
		t.Fatalf("January to August spans 3 quarters, got %d", len(rows))
	}
	for i, want := range []struct {
		period string
		label  string
		gross  float64
		days   int
	}{
		{"2026-Q1", "Q1 2026", 10_270.84, 87}, // Jan + Feb + Mar
		{"2026-Q2", "Q2 2026", 10_388.89, 88}, // Apr + May + Jun
		{"2026-Q3", "Q3 2026", 4_840.27, 41},  // Jul + Aug
	} {
		row := rows[i]
		if row.Period != want.period || row.Label != want.label {
			t.Errorf("row %d = %s/%s, want %s/%s", i, row.Period, row.Label, want.period, want.label)
		}
		if row.GrossProfit != want.gross {
			t.Errorf("%s gross = %.2f, want %.2f", want.label, row.GrossProfit, want.gross)
		}
		if row.Days != want.days {
			t.Errorf("%s days = %d, want %d", want.label, row.Days, want.days)
		}
	}

	// The quarter opens on the first month's start and closes on the last
	// month's end, which for the final quarter is maturity, not 30 September.
	if rows[0].Start != "2026-01-01" || rows[0].End != "2026-03-31" {
		t.Errorf("Q1 covers %s → %s, want 2026-01-01 → 2026-03-31", rows[0].Start, rows[0].End)
	}
	if rows[2].Start != "2026-07-01" || rows[2].End != "2026-08-12" {
		t.Errorf("Q3 covers %s → %s, want 2026-07-01 → 2026-08-12", rows[2].Start, rows[2].End)
	}
}

// A quarter counts as earned only once every month in it has run: as of
// 31 July, August is still projected, so the third quarter is too.
func TestAggregateProfitPeriodsEarnsAQuarterOnlyWhenEveryMonthHasRun(t *testing.T) {
	rows := aggregateProfitPeriods(exampleMonths(t), ProfitPeriodQuarterly)
	for i, want := range []bool{true, true, false} {
		if rows[i].Elapsed != want {
			t.Errorf("%s elapsed = %v, want %v", rows[i].Label, rows[i].Elapsed, want)
		}
	}
}

func TestAggregateProfitPeriodsSemiAnnual(t *testing.T) {
	rows := aggregateProfitPeriods(exampleMonths(t), ProfitPeriodSemiAnnual)

	if len(rows) != 2 {
		t.Fatalf("want 2 halves, got %d", len(rows))
	}
	if rows[0].Period != "2026-H1" || rows[0].Label != "H1 2026" {
		t.Errorf("first half = %s/%s, want 2026-H1/H1 2026", rows[0].Period, rows[0].Label)
	}
	if rows[0].GrossProfit != 20_659.73 {
		t.Errorf("H1 gross = %.2f, want 20659.73", rows[0].GrossProfit)
	}
	if rows[1].Period != "2026-H2" || rows[1].GrossProfit != 4_840.27 {
		t.Errorf("H2 = %s at %.2f, want 2026-H2 at 4840.27", rows[1].Period, rows[1].GrossProfit)
	}
}

func TestAggregateProfitPeriodsAnnual(t *testing.T) {
	rows := aggregateProfitPeriods(exampleMonths(t), ProfitPeriodAnnual)

	if len(rows) != 1 {
		t.Fatalf("the term runs inside one year, got %d rows", len(rows))
	}
	if rows[0].Period != "2026" || rows[0].Label != "2026" {
		t.Errorf("row = %s/%s, want 2026/2026", rows[0].Period, rows[0].Label)
	}
	if rows[0].GrossProfit != 25_500.00 {
		t.Errorf("2026 gross = %.2f, want 25500.00", rows[0].GrossProfit)
	}
	if rows[0].Days != 216 {
		t.Errorf("2026 days = %d, want 216", rows[0].Days)
	}
	// One unfinished month leaves the whole year unfinished.
	if rows[0].Elapsed {
		t.Error("2026 is reported as earned, but August had not run as of 31 July")
	}
}

// Whichever period the report is read over, it must come to the same money:
// rolling months up may not create or destroy a cent of profit, tax or net.
func TestAggregateProfitPeriodsPreservesTheTermWhateverThePeriod(t *testing.T) {
	months := exampleMonths(t)
	term, _ := summariseMonths(months, 1)

	for _, granularity := range AvailableProfitPeriods {
		rows := aggregateProfitPeriods(months, granularity)

		gross, expenses, net := 0.0, 0.0, 0.0
		for _, row := range rows {
			gross = round2(gross + row.GrossProfit)
			expenses = round2(expenses + row.TotalExpenses)
			net = round2(net + row.NetDistributable)
		}

		if gross != term.GrossProfit {
			t.Errorf("%s: gross = %.2f, want %.2f", granularity, gross, term.GrossProfit)
		}
		if expenses != term.TotalExpenses {
			t.Errorf("%s: expenses = %.2f, want %.2f", granularity, expenses, term.TotalExpenses)
		}
		if net != term.NetDistributable {
			t.Errorf("%s: net = %.2f, want %.2f", granularity, net, term.NetDistributable)
		}
		// Net is what is left of the profit once the tax and expense is off it.
		if round2(gross-expenses) != net {
			t.Errorf("%s: gross %.2f less expenses %.2f is not the net %.2f",
				granularity, gross, expenses, net)
		}
		// Cumulative gross on the last row is the whole term.
		if last := rows[len(rows)-1]; last.CumulativeGross != term.GrossProfit {
			t.Errorf("%s: cumulative on the final row = %.2f, want %.2f",
				granularity, last.CumulativeGross, term.GrossProfit)
		}
	}
}

// A term spanning a year boundary buckets by calendar year and quarter, and
// the rows come back oldest first.
func TestAggregateProfitPeriodsBucketsByCalendarAcrossAYearEnd(t *testing.T) {
	terms := defaultProfitScheduleTerms("KES", "")
	months := buildProfitMonths(1_000_000, 10, day("2025-11-01"), day("2026-02-20"), day("2026-02-28"), terms)

	quarters := aggregateProfitPeriods(months, ProfitPeriodQuarterly)
	if len(quarters) != 2 {
		t.Fatalf("November to February spans 2 quarters, got %d", len(quarters))
	}
	if quarters[0].Period != "2025-Q4" || quarters[1].Period != "2026-Q1" {
		t.Errorf("quarters = %s then %s, want 2025-Q4 then 2026-Q1",
			quarters[0].Period, quarters[1].Period)
	}

	years := aggregateProfitPeriods(months, ProfitPeriodAnnual)
	if len(years) != 2 {
		t.Fatalf("want 2 years, got %d", len(years))
	}
	if years[0].Period != "2025" || years[1].Period != "2026" {
		t.Errorf("years = %s then %s, want 2025 then 2026", years[0].Period, years[1].Period)
	}
}

func TestAggregateProfitPeriodsHandlesAnEmptySeries(t *testing.T) {
	if rows := aggregateProfitPeriods(nil, ProfitPeriodQuarterly); len(rows) != 0 {
		t.Errorf("no months: want no rows, got %d", len(rows))
	}
}

// exampleSchedule dresses a run of months up as a placement, so the
// attribution can be checked without a database behind it.
func exampleSchedule(orderID, currency string, kesRate float64, months []ProfitScheduleMonth) FixedDepositProfitSchedule {
	total, earned := summariseMonths(months, 1)
	return FixedDepositProfitSchedule{
		OrderID:      orderID,
		Counterparty: "Bank of " + orderID,
		Currency:     currency,
		KESRate:      kesRate,
		Months:       months,
		Total:        total,
		EarnedToDate: earned,
	}
}

func shillingSchedule(t *testing.T, orderID string, principal, rate float64, start, maturity string) FixedDepositProfitSchedule {
	t.Helper()
	months := buildProfitMonths(principal, rate, day(start), day(maturity), day("2026-12-31"),
		defaultProfitScheduleTerms("KES", ""))
	return exampleSchedule(orderID, "KES", 1, months)
}

// What generated the profit is answered per period, in shillings, with each
// placement's own identity carried along.
func TestProfitSourcesByPeriodAttributesEachPlacementAndConverts(t *testing.T) {
	months := exampleMonths(t) // USD, January to August 2026
	usd := exampleSchedule("usd-1", "USD", 129.5, months)
	kes := shillingSchedule(t, "kes-1", 1_000_000, 10, "2026-01-01", "2026-04-20")

	sources := profitSourcesByPeriod([]FixedDepositProfitSchedule{kes, usd}, ProfitPeriodQuarterly)

	first := sources["2026-Q1"]
	if len(first) != 2 {
		t.Fatalf("Q1 ran both placements, got %d source(s)", len(first))
	}
	// Converted at 129.5 the dollar placement dwarfs the shilling one, and the
	// largest earner is what the question wants answering with first.
	if first[0].OrderID != "usd-1" {
		t.Errorf("Q1 leads with %s, want the largest earner usd-1", first[0].OrderID)
	}
	want := round2((months[0].GrossProfit + months[1].GrossProfit + months[2].GrossProfit) * 129.5)
	if first[0].GrossProfit != want {
		t.Errorf("Q1 dollar placement gross = %.2f, want %.2f", first[0].GrossProfit, want)
	}
	if first[0].Currency != "USD" || first[0].Counterparty != "Bank of usd-1" {
		t.Errorf("the placement's identity did not travel with its figures: %+v", first[0])
	}

	// The shilling placement matures in April, so it is gone by the third
	// quarter and only the dollar one is left earning.
	third := sources["2026-Q3"]
	if len(third) != 1 || third[0].OrderID != "usd-1" {
		t.Errorf("Q3 sources = %d, want only usd-1", len(third))
	}
}

// Where nothing is converted, the placements under a period must add up to it
// exactly: a reader checking the breakdown against the row must not find a
// cent unaccounted for.
func TestProfitSourcesAddUpToThePeriodTheyExplain(t *testing.T) {
	deposit := shillingSchedule(t, "kes-1", 5_000_000, 12, "2026-01-15", "2026-09-30")
	sources := profitSourcesByPeriod([]FixedDepositProfitSchedule{deposit}, ProfitPeriodQuarterly)

	for _, row := range aggregateProfitPeriods(deposit.Months, ProfitPeriodQuarterly) {
		placements := sources[row.Period]
		if len(placements) != 1 {
			t.Fatalf("%s: %d source(s), want 1", row.Period, len(placements))
		}
		for _, check := range []struct {
			name      string
			got, want float64
		}{
			{"gross", placements[0].GrossProfit, row.GrossProfit},
			{"tax and expense", placements[0].TotalExpenses, row.TotalExpenses},
			{"net", placements[0].NetDistributable, row.NetDistributable},
		} {
			if check.got != check.want {
				t.Errorf("%s %s = %.2f, want the period's %.2f",
					row.Period, check.name, check.got, check.want)
			}
		}
	}
}

func TestProfitSourceTotalsConvertEachPlacementsWholeSpan(t *testing.T) {
	usd := exampleSchedule("usd-1", "USD", 129.5, exampleMonths(t))
	kes := shillingSchedule(t, "kes-1", 1_000_000, 10, "2026-01-01", "2026-04-20")

	totals := profitSourceTotals([]FixedDepositProfitSchedule{kes, usd})

	if len(totals) != 2 {
		t.Fatalf("want a row per placement, got %d", len(totals))
	}
	if totals[0].OrderID != "usd-1" {
		t.Errorf("totals lead with %s, want the largest earner usd-1", totals[0].OrderID)
	}
	// The whole term earned 25,500 dollars, at 129.5 shillings to the dollar.
	if want := round2(25_500.00 * 129.5); totals[0].GrossProfit != want {
		t.Errorf("dollar placement total = %.2f, want %.2f", totals[0].GrossProfit, want)
	}
	// A shilling placement is not converted at all.
	if totals[1].GrossProfit != kes.Total.GrossProfit {
		t.Errorf("shilling placement total = %.2f, want %.2f unconverted",
			totals[1].GrossProfit, kes.Total.GrossProfit)
	}
}

func TestResolveProfitPeriodDefaultsToMonthlyAndRefusesAnythingElse(t *testing.T) {
	for _, blank := range []string{"", "   "} {
		got, err := resolveProfitPeriod(blank)
		if err != nil || got != ProfitPeriodMonthly {
			t.Errorf("resolveProfitPeriod(%q) = %q/%v, want monthly", blank, got, err)
		}
	}
	for _, granularity := range AvailableProfitPeriods {
		if got, err := resolveProfitPeriod(strings.ToUpper(granularity)); err != nil || got != granularity {
			t.Errorf("resolveProfitPeriod(%q) = %q/%v, want %q", granularity, got, err, granularity)
		}
	}
	if _, err := resolveProfitPeriod("fortnightly"); err == nil {
		t.Error("an unknown period must be refused rather than quietly read as monthly")
	}
}
