package services

import (
	"testing"
	"time"

	"fundmanagementbackend/internal/models"
)

// The profit schedule is what a client is actually paid, so the arithmetic is
// pinned here against a worked example: USD 1,000,000 at 4.25%, placed on
// 1 January 2026 and maturing 12 August 2026, on the firm's default terms.
// The calculation is separated from the query, so it is checked without a
// database.

func day(value string) time.Time {
	parsed, err := time.Parse(dateLayout, value)
	if err != nil {
		panic(err)
	}
	return parsed
}

func exampleMonths(t *testing.T) []ProfitScheduleMonth {
	t.Helper()
	terms := defaultProfitScheduleTerms("USD", "")
	return buildProfitMonths(1_000_000, 4.25, day("2026-01-01"), day("2026-08-12"), day("2026-07-31"), terms)
}

func TestBuildProfitMonthsSpansTheWholeTerm(t *testing.T) {
	months := exampleMonths(t)
	if len(months) != 8 {
		t.Fatalf("term runs January to August: want 8 months, got %d", len(months))
	}
	if months[0].Period != "2026-01" || months[0].Label != "Jan 2026" {
		t.Errorf("first month = %s/%s, want 2026-01/Jan 2026", months[0].Period, months[0].Label)
	}
	last := months[len(months)-1]
	if last.Start != "2026-08-01" || last.End != "2026-08-12" {
		t.Errorf("final month runs %s to %s, want 2026-08-01 to 2026-08-12", last.Start, last.End)
	}
}

// Days held is End − Start within the month, the convention the desk stated:
// a full January is 30 days, not 31.
func TestBuildProfitMonthsCountsDaysEndMinusStart(t *testing.T) {
	months := exampleMonths(t)
	want := []int{30, 27, 30, 29, 30, 29, 30, 11}
	for i, days := range want {
		if months[i].Days != days {
			t.Errorf("%s: %d days, want %d", months[i].Label, months[i].Days, days)
		}
	}
}

func TestBuildProfitMonthsInclusiveDayCountAddsTheFirstDay(t *testing.T) {
	terms := defaultProfitScheduleTerms("USD", "")
	terms.DayCount = DayCountInclusive
	months := buildProfitMonths(1_000_000, 4.25, day("2026-01-01"), day("2026-08-12"), day("2026-07-31"), terms)
	if months[0].Days != 31 {
		t.Errorf("inclusive January = %d days, want 31", months[0].Days)
	}
}

// Gross is principal × rate × days ÷ basis, at Act/360 for a USD placement.
func TestBuildProfitMonthsGrossProfit(t *testing.T) {
	months := exampleMonths(t)
	if got := months[0].GrossProfit; got != 3541.67 {
		t.Errorf("January gross = %.2f, want 3541.67", got)
	}
	if got := months[1].GrossProfit; got != 3187.50 {
		t.Errorf("February gross = %.2f, want 3187.50", got)
	}
}

// KES places at Act/365, so the same principal and rate earn less per day.
func TestBuildProfitMonthsUsesActThreeSixtyFiveOutsideUSD(t *testing.T) {
	terms := defaultProfitScheduleTerms("KES", "")
	if terms.DayCountBasis != 365 {
		t.Fatalf("KES basis = %d, want 365", terms.DayCountBasis)
	}
	months := buildProfitMonths(1_000_000, 4.25, day("2026-01-01"), day("2026-08-12"), day("2026-07-31"), terms)
	if got := months[0].GrossProfit; got != 3493.15 {
		t.Errorf("January gross at Act/365 = %.2f, want 3493.15", got)
	}
}

// The months must add to exactly what the whole term earns: the final month
// absorbs every cent of rounding the earlier ones shed.
func TestBuildProfitMonthsAddUpToTheTermExactly(t *testing.T) {
	months := exampleMonths(t)
	total := 0.0
	for _, month := range months {
		total = round2(total + month.GrossProfit)
	}
	// 216 days at 4.25% on a million, Act/360.
	if total != 25_500.00 {
		t.Errorf("term gross = %.2f, want 25500.00", total)
	}
	if last := months[len(months)-1]; last.CumulativeGross != total {
		t.Errorf("cumulative on the final month = %.2f, want %.2f", last.CumulativeGross, total)
	}
}

// Profit accrues by the day, so the schedule carries a running day count
// beside the running money: each month's is every day held up to its end,
// and the last one is the whole term — the 216 days the gross above is
// worked out over.
func TestBuildProfitMonthsAccumulatesDaysHeld(t *testing.T) {
	months := exampleMonths(t)
	want := []int{30, 57, 87, 116, 146, 175, 205, 216}
	for i, days := range want {
		if months[i].CumulativeDays != days {
			t.Errorf("%s: %d days to date, want %d",
				months[i].Label, months[i].CumulativeDays, days)
		}
	}

	running := 0
	for _, month := range months {
		running += month.Days
		if month.CumulativeDays != running {
			t.Fatalf("%s: days to date %d does not follow from the months before it (%d)",
				month.Label, month.CumulativeDays, running)
		}
	}
}

// Every deduction, on one month, to the cent.
func TestBuildProfitMonthsDeductionsAndSharing(t *testing.T) {
	january := exampleMonths(t)[0]
	for _, check := range []struct {
		name string
		got  float64
		want float64
	}{
		{"withholding at source", january.WithholdingTax, 531.25},
		{"final withholding", january.FinalWithholdingTax, 531.25},
		// 83.33 base, +20% excise duty (16.67), +16% VAT on fee-and-excise
		// (16.00) — Absa's own gross-up, not the base charge alone. See
		// custodyFeeWithExciseAndVAT.
		{"custody fee", january.CustodyFee, 116.00},
		{"amount receivable", january.AmountReceivable, 3010.42},
		{"total expenses", january.TotalExpenses, 1178.50},
		{"net distributable", january.NetDistributable, 2363.17},
		{"client share", january.ClientShare, 1890.54},
		{"firm share", january.FirmShare, 472.63},
	} {
		if check.got != check.want {
			t.Errorf("January %s = %.2f, want %.2f", check.name, check.got, check.want)
		}
	}
	if round2(january.ClientShare+january.FirmShare) != january.NetDistributable {
		t.Error("the two shares must add back to the net distributable profit")
	}
}

// AmountReceivable is what the bank actually pays into custody — gross less
// only the withholding deducted at source. It is not what NetDistributable
// would read if WithholdingTaxPct were the only rate set: the custody fee
// and final withholding are the firm's own downstream expenses, settled
// separately, and must never reduce the cash the bank itself pays out.
func TestAmountReceivableIsGrossLessOnlyTheWithholdingAtSource(t *testing.T) {
	january := exampleMonths(t)[0]
	want := round2(january.GrossProfit - january.WithholdingTax)
	if january.AmountReceivable != want {
		t.Errorf("amount receivable = %.2f, want %.2f (gross − WHT at source)", january.AmountReceivable, want)
	}
	// In particular, it must not equal net distributable — which is gross
	// less every expense, not just the one the bank itself withholds.
	if january.AmountReceivable == january.NetDistributable {
		t.Error("amount receivable collapsed onto net distributable — it must stop at the bank's own withholding")
	}
}

// Raising the custody fee changes what is distributable, but must never
// change what the bank actually paid into custody in the first place.
func TestAmountReceivableIsUnaffectedByTheFirmsOwnExpenses(t *testing.T) {
	terms := defaultProfitScheduleTerms("USD", "")
	before := buildProfitMonths(1_000_000, 4.25, day("2026-01-01"), day("2026-08-12"), day("2026-07-31"), terms)[0]

	terms.CustodyFeePct = 5 // sharply higher than the firm default
	after := buildProfitMonths(1_000_000, 4.25, day("2026-01-01"), day("2026-08-12"), day("2026-07-31"), terms)[0]

	if before.AmountReceivable != after.AmountReceivable {
		t.Errorf("amount receivable moved with the custody fee: %.2f -> %.2f", before.AmountReceivable, after.AmountReceivable)
	}
	if before.NetDistributable == after.NetDistributable {
		t.Error("the custody fee change should have moved net distributable, as a control on the fixture itself")
	}
}

// The custody fee is charged on the principal, not the profit, so it is the
// same in a 27-day month as a 30-day one — except the final month of the
// term, which is fee-exempt however many days it runs.
func TestBuildProfitMonthsChargesAFullCustodyFeeEachMonthExceptTheLast(t *testing.T) {
	months := exampleMonths(t)
	for _, month := range months[:len(months)-1] {
		if month.CustodyFee != 116.00 {
			t.Errorf("%s custody fee = %.2f, want 116.00", month.Label, month.CustodyFee)
		}
	}
	last := months[len(months)-1]
	if last.CustodyFee != 0 {
		t.Errorf("%s (final month) custody fee = %.2f, want 0 — the month running to maturity is fee-exempt", last.Label, last.CustodyFee)
	}
}

// BOA prices its Wakala custody on the profit a month actually earns rather
// than on the principal, and every one of its deposits is placed as a single
// month to its rollover — so that month is both the first and the last. The
// final-month exemption is the principal basis's own relief, for a month the
// deposit does not complete; applied here it charged BOA nothing, ever.
//
// USD 1,000,000 at 8.5% over the 31 days of 13 January to 13 February on a
// 360-day basis earns 7,319.44, and BOA's 1% of that is 73.19.
func TestBuildProfitMonthsChargesBOAOnASingleMonthPlacement(t *testing.T) {
	terms := defaultProfitScheduleTerms("USD", "BOA CUSTODIAL A/C RC0029")
	if terms.CustodyFeeBasis != CustodyFeeBasisProfit {
		t.Fatalf("BOA should be priced on the profit basis, got %q", terms.CustodyFeeBasis)
	}

	months := buildProfitMonths(1_000_000, 8.5,
		day("2026-01-13"), day("2026-02-13"), day("2026-03-01"), terms)
	if len(months) != 1 {
		t.Fatalf("a one-month rollover is a single window, got %d", len(months))
	}

	only := months[0]
	if only.GrossProfit != 7319.44 {
		t.Fatalf("gross profit = %.2f, want 7319.44 — the fixture itself has moved", only.GrossProfit)
	}
	want := round2(only.GrossProfit * DefaultBOACustodyFeePct / 100)
	if only.CustodyFee != want {
		t.Errorf("custody fee = %.2f, want %.2f (%.0f%% of the month's own profit)",
			only.CustodyFee, want, DefaultBOACustodyFeePct)
	}
	if only.CustodyFee == 0 {
		t.Error("BOA was charged no custody fee at all on its only month")
	}
	// Whatever is charged has to come off what there is to share.
	if only.NetDistributable != round2(only.GrossProfit-only.TotalExpenses) {
		t.Errorf("the fee did not reach net distributable: %+v", only)
	}
}

// The final month's exemption is the custody fee's alone — withholding tax
// is charged on gross profit, not on the fee, so the final month still
// carries it even though its custody fee is nil.
func TestBuildProfitMonthsFinalMonthCarriesNoFeeButStillWithholds(t *testing.T) {
	months := exampleMonths(t)
	last := months[len(months)-1]
	if last.CustodyFee != 0 {
		t.Errorf("final month custody fee = %.2f, want 0", last.CustodyFee)
	}
	if last.WithholdingTax == 0 {
		t.Error("final month withholding tax = 0 — should still be charged on gross profit")
	}
}

// A term of a single month that matures before completing it — placed on
// the 1st but called away on the 20th — is still entirely a stub, so it is
// fee-exempt on the principal basis the same as any other month maturity
// cuts short.
func TestBuildProfitMonthsSingleMonthTermIsFeeExempt(t *testing.T) {
	terms := defaultProfitScheduleTerms("KES", "")
	months := buildProfitMonths(1_000_000, 10, day("2026-03-01"), day("2026-03-20"), day("2026-03-31"), terms)
	if len(months) != 1 {
		t.Fatalf("want a single month, got %d", len(months))
	}
	if months[0].CustodyFee != 0 {
		t.Errorf("custody fee = %.2f, want 0", months[0].CustodyFee)
	}
}

// A one-month Wakala placement struck exactly on the calendar — 1st to
// month-end — completes that month in full even though it is also the
// term's only one: unlike the stub above, maturity does not cut it short,
// it is simply the whole of what there is. The principal basis's relief is
// for a month the deposit does not complete, not for every term's last
// window regardless, so this one is charged like any other — the exact
// shape of ODR000093/ODR000096 on the test server, where the custody fee
// basis was Principal (% p.a.), and both were silently never charged a fee
// for being single-month placements.
func TestBuildProfitMonthsChargesAFullCalendarMonthEvenAsTheOnlyOne(t *testing.T) {
	terms := defaultProfitScheduleTerms("USD", "")
	terms.DayCount = DayCountMonthly
	months := buildProfitMonths(500_000, 4, day("2026-09-01"), day("2026-09-30"), day("2026-10-01"), terms)
	if len(months) != 1 {
		t.Fatalf("want a single month, got %d", len(months))
	}
	only := months[0]
	want := custodyFeeWithExciseAndVAT(500_000 * (terms.CustodyFeePct / 100) / 12)
	if only.CustodyFee != want {
		t.Errorf("custody fee = %.2f, want %.2f — a full calendar month owes the fee even as the term's only one",
			only.CustodyFee, want)
	}
	if only.CustodyFee == 0 {
		t.Error("a complete calendar month should not be fee-exempt merely for being the term's last window")
	}
}

// Absa's own gross-up: 20% excise duty on the base charge, then 16% VAT on
// the charge and that excise duty together. USD 1,000,000 principal at
// 0.1% p.a. is 83.33 a month; +20% excise is 16.67; +16% VAT on 100.00 is
// 16.00; total 116.00.
func TestCustodyFeeWithExciseAndVATGrossesUpTheBaseCharge(t *testing.T) {
	got := custodyFeeWithExciseAndVAT(83.33)
	if got != 116.00 {
		t.Errorf("custody fee with excise and VAT = %.2f, want 116.00", got)
	}
}

// Elapsed splits what has been earned from what is still projected.
func TestSummariseMonthsSeparatesEarnedFromProjected(t *testing.T) {
	months := exampleMonths(t) // as-of 31 July 2026
	for i, month := range months {
		want := i < 7
		if month.Elapsed != want {
			t.Errorf("%s elapsed = %v, want %v", month.Label, month.Elapsed, want)
		}
	}
	total, earned := summariseMonths(months, 1)
	if total.GrossProfit != 25_500.00 {
		t.Errorf("total gross = %.2f, want 25500.00", total.GrossProfit)
	}
	if earned.GrossProfit != 24_201.40 {
		t.Errorf("earned to 31 July = %.2f, want 24201.40", earned.GrossProfit)
	}
	if total.Days != 216 || earned.Days != 205 {
		t.Errorf("days total/earned = %d/%d, want 216/205", total.Days, earned.Days)
	}
}

// Converting at a rate scales every figure, which is how a client's
// placements in different currencies are combined into shillings.
func TestSummariseMonthsConvertsAtTheGivenRate(t *testing.T) {
	months := exampleMonths(t)
	total, _ := summariseMonths(months, 129.5)
	if want := round2(25_500.00 * 129.5); total.GrossProfit != want {
		t.Errorf("converted gross = %.2f, want %.2f", total.GrossProfit, want)
	}
}

// A placement with nothing to compute from yields no schedule rather than a
// misleading one.
func TestBuildProfitMonthsRefusesATermThatNeverRuns(t *testing.T) {
	terms := defaultProfitScheduleTerms("KES", "")
	if got := buildProfitMonths(1_000_000, 4.25, day("2026-08-12"), day("2026-01-01"), day("2026-07-31"), terms); len(got) != 0 {
		t.Errorf("maturity before start: want no months, got %d", len(got))
	}
	if got := buildProfitMonths(0, 4.25, day("2026-01-01"), day("2026-08-12"), day("2026-07-31"), terms); len(got) != 0 {
		t.Errorf("no principal: want no months, got %d", len(got))
	}
}

func TestTermsForTakesThePlacementsOwnRatesOverTheFirmDefaults(t *testing.T) {
	terms := termsFor("KES", "", nil, models.OrderDetails{
		detailCustodyFeePct:  "0.25",
		detailClientSharePct: "70",
		detailDayCount:       "inclusive",
	})
	if terms.CustodyFeePct != 0.25 {
		t.Errorf("custody fee = %v, want 0.25", terms.CustodyFeePct)
	}
	if terms.ClientSharePct != 70 {
		t.Errorf("client share = %v, want 70", terms.ClientSharePct)
	}
	if terms.DayCount != DayCountInclusive {
		t.Errorf("day count = %q, want inclusive", terms.DayCount)
	}
	if !terms.Overridden {
		t.Error("a placement carrying its own terms must be reported as overridden")
	}
	// Untouched keys stay on the firm's terms.
	if terms.WithholdingTaxPct != DefaultWithholdingTaxPct {
		t.Errorf("withholding = %v, want the firm default %v", terms.WithholdingTaxPct, DefaultWithholdingTaxPct)
	}
}

func TestTermsForIgnoresAFigureItCannotUse(t *testing.T) {
	terms := termsFor("KES", "", nil, models.OrderDetails{
		detailClientSharePct:    "one hundred and ten",
		detailWithholdingTaxPct: "160",
		detailCustodyFeePct:     "",
	})
	if terms.ClientSharePct != DefaultClientSharePct {
		t.Errorf("unparseable share applied: %v", terms.ClientSharePct)
	}
	if terms.WithholdingTaxPct != DefaultWithholdingTaxPct {
		t.Errorf("out-of-range withholding applied: %v", terms.WithholdingTaxPct)
	}
	if terms.Overridden {
		t.Error("nothing usable was supplied, so the schedule is on the firm's terms")
	}
}

/* ---- Pushing a placement's profit, one month or all at once ---- */

// elapsedAmounts is each elapsed month's own amount receivable, in term
// order — what nextUnpushedMonth and allUnpushedProfit are both drawing on.
func elapsedAmounts(t *testing.T) []float64 {
	t.Helper()
	var amounts []float64
	for _, month := range exampleMonths(t) {
		if !month.Elapsed {
			break
		}
		amounts = append(amounts, month.AmountReceivable)
	}
	if len(amounts) < 3 {
		t.Fatalf("fixture has only %d elapsed months; the push tests need several", len(amounts))
	}
	return amounts
}

func TestNextUnpushedMonthMovesExactlyOneMonthAtATime(t *testing.T) {
	months := exampleMonths(t)
	amounts := elapsedAmounts(t)

	pushed := 0.0
	for i, want := range amounts {
		got := nextUnpushedMonth(months, pushed)
		if got.Amount != want {
			t.Fatalf("push %d: amount = %.2f, want %.2f (month %d's own figure, not a running total)", i+1, got.Amount, want, i+1)
		}
		if got.Period != months[i].Period {
			t.Errorf("push %d: period = %q, want %q", i+1, got.Period, months[i].Period)
		}
		// The months a push names are what gets accrued, so a one-month push
		// must name exactly the month its amount came from — anything else
		// would accrue a different period than it collects.
		if len(got.Months) != 1 || got.Months[0].Period != months[i].Period {
			t.Errorf("push %d: selected %d month(s), want exactly %s", i+1, len(got.Months), months[i].Period)
		}
		pushed = round2(pushed + got.Amount)
	}
}

func TestNextUnpushedMonthFindsNothingOnceEveryElapsedMonthIsPushed(t *testing.T) {
	months := exampleMonths(t)
	total := allUnpushedProfit(months, 0)

	got := nextUnpushedMonth(months, total.Amount)
	if got.Amount != 0 || got.Period != "" || len(got.Months) != 0 {
		t.Errorf("fully pushed = (%.2f, %q, %d months), want (0, \"\", 0)",
			got.Amount, got.Period, len(got.Months))
	}
}

// A push that landed off a month boundary — which happens only where a
// placement's terms were edited after one — must still name the month it
// fell inside rather than skipping to the next, and must collect only the
// part of it not already collected rather than the whole month again.
func TestNextUnpushedMonthIsNotFooledByAFractionOfTheFirstMonth(t *testing.T) {
	months := exampleMonths(t)
	amounts := elapsedAmounts(t)

	half := round2(amounts[0] / 2)
	got := nextUnpushedMonth(months, half)

	if len(got.Months) != 1 || got.Months[0].Period != months[0].Period {
		t.Fatalf("mid-month: named %d month(s), want the first one it fell inside", len(got.Months))
	}
	// The month accrues whole — its income was earned either way — but only
	// the uncollected half is collected.
	if want := round2(amounts[0] - half); got.Amount != want {
		t.Errorf("mid-month collects %.2f, want the remaining %.2f, not the whole %.2f again",
			got.Amount, want, amounts[0])
	}
	if got.Months[0].AmountReceivable != amounts[0] {
		t.Errorf("the month named carries %.2f, want its whole %.2f to accrue",
			got.Months[0].AmountReceivable, amounts[0])
	}
}

// The same off-boundary case over a backlog: the whole run of months is
// named, and the part already collected is taken off once rather than the
// backlog being over-collected by it.
func TestAllUnpushedProfitDiscountsAFractionAlreadyCollected(t *testing.T) {
	months := exampleMonths(t)
	amounts := elapsedAmounts(t)

	whole := 0.0
	for _, amount := range amounts {
		whole = round2(whole + amount)
	}

	half := round2(amounts[0] / 2)
	got := allUnpushedProfit(months, half)

	if len(got.Months) != len(amounts) {
		t.Errorf("named %d month(s), want all %d still owed in whole or part",
			len(got.Months), len(amounts))
	}
	if want := round2(whole - half); got.Amount != want {
		t.Errorf("backlog collects %.2f, want %.2f", got.Amount, want)
	}
}

func TestAllUnpushedProfitSumsEveryElapsedMonthNotYetPushed(t *testing.T) {
	months := exampleMonths(t)
	amounts := elapsedAmounts(t)

	want := 0.0
	for _, amount := range amounts {
		want = round2(want + amount)
	}
	if got := allUnpushedProfit(months, 0); got.Amount != want {
		t.Errorf("nothing pushed yet: total = %.2f, want %.2f", got.Amount, want)
	}

	// Already level with the first two months: only the rest is still owed,
	// and only the rest is named — the two already pushed must not be accrued
	// a second time.
	already := round2(amounts[0] + amounts[1])
	got := allUnpushedProfit(months, already)
	if got.Amount != round2(want-already) {
		t.Errorf("partly pushed: remaining = %.2f, want %.2f", got.Amount, round2(want-already))
	}
	if len(got.Months) != len(amounts)-2 {
		t.Errorf("partly pushed: named %d month(s), want %d", len(got.Months), len(amounts)-2)
	}
	for _, month := range got.Months {
		if month.Period == months[0].Period || month.Period == months[1].Period {
			t.Errorf("partly pushed: named %s, which was already pushed", month.Period)
		}
	}

	// Fully level: nothing left.
	if got := allUnpushedProfit(months, want); got.Amount != 0 || len(got.Months) != 0 {
		t.Errorf("fully pushed: remaining = %.2f over %d month(s), want 0 over 0",
			got.Amount, len(got.Months))
	}
}

// Over the ordinary run of pushes — every one of which stops on a month
// boundary — the amount a selection carries is exactly the months it names,
// added up: the accrual is posted from the months and the cash leg from the
// amount, and the two meet on Accrued Income, so any drift between them
// would leave that account holding a residue forever. The off-boundary case
// is the deliberate exception, covered above.
func TestSelectionAmountAlwaysEqualsTheMonthsItNames(t *testing.T) {
	months := exampleMonths(t)
	amounts := elapsedAmounts(t)

	pushed := 0.0
	for range amounts {
		for _, selection := range []profitSelection{
			nextUnpushedMonth(months, pushed),
			allUnpushedProfit(months, pushed),
		} {
			summed := 0.0
			for _, month := range selection.Months {
				summed = round2(summed + month.AmountReceivable)
			}
			if summed != selection.Amount {
				t.Fatalf("at %.2f pushed: selection says %.2f but its months add to %.2f",
					pushed, selection.Amount, summed)
			}
		}
		pushed = round2(pushed + nextUnpushedMonth(months, pushed).Amount)
	}
}

// Pushing one month at a time, right through to the end of what has
// elapsed, must land on exactly the same total allUnpushedProfit would push
// in one go from a standing start — two ways of reading the same schedule
// agreeing with each other.
func TestPushingEveryMonthInTurnAddsUpToAllUnpushedProfit(t *testing.T) {
	months := exampleMonths(t)
	want := allUnpushedProfit(months, 0).Amount

	pushed := 0.0
	for {
		next := nextUnpushedMonth(months, pushed)
		if next.Amount == 0 {
			break
		}
		pushed = round2(pushed + next.Amount)
	}
	if pushed != want {
		t.Errorf("summed one month at a time = %.2f, want %.2f (allUnpushedProfit from a standing start)", pushed, want)
	}
}

/* ---- Marking which months are already pushed ---- */

// markPushedMonths and nextUnpushedMonth must never disagree about which
// month is next — a screen reading Pushed off each row, and a push actually
// made against the placement, are reading the same cumulative walk.
func TestMarkPushedMonthsAgreesWithNextUnpushedMonth(t *testing.T) {
	months := exampleMonths(t)
	amounts := elapsedAmounts(t)

	pushed := 0.0
	for i := range amounts {
		marked := markPushedMonths(months, pushed)

		for j, month := range marked {
			wantPushed := j < i // every month before the one about to be pushed
			if month.Pushed != wantPushed {
				t.Fatalf("after %d push(es): month %d (%s) pushed = %v, want %v",
					i, j, month.Period, month.Pushed, wantPushed)
			}
		}

		next := nextUnpushedMonth(months, pushed)
		if next.Amount != amounts[i] || next.Period != months[i].Period {
			t.Fatalf("after %d push(es): next = (%.2f, %q), want (%.2f, %q)",
				i, next.Amount, next.Period, amounts[i], months[i].Period)
		}
		pushed = round2(pushed + next.Amount)
	}

	// Every elapsed month pushed: all of them read Pushed, and none left
	// unelapsed is ever marked as though it were.
	marked := markPushedMonths(months, pushed)
	for _, month := range marked {
		if month.Elapsed && !month.Pushed {
			t.Errorf("%s is elapsed and fully paid for but reads unpushed", month.Period)
		}
		if !month.Elapsed && month.Pushed {
			t.Errorf("%s has not elapsed but reads pushed", month.Period)
		}
	}
}

// A month that has not elapsed is never marked pushed, however large
// pushedToDate is — nothing pushes ahead of what has actually run.
func TestMarkPushedMonthsNeverMarksAnUnelapsedMonthPushed(t *testing.T) {
	months := exampleMonths(t)
	huge := 1_000_000_000.0 // far more than the whole term could ever earn

	marked := markPushedMonths(months, huge)
	for _, month := range marked {
		if !month.Elapsed && month.Pushed {
			t.Errorf("%s has not elapsed but reads pushed against an oversized pushedToDate", month.Period)
		}
	}
}

// Nothing pushed yet: no month reads Pushed, elapsed or not.
func TestMarkPushedMonthsWithNothingPushedYet(t *testing.T) {
	months := exampleMonths(t)
	for _, month := range markPushedMonths(months, 0) {
		if month.Pushed {
			t.Errorf("%s reads pushed with pushedToDate at zero", month.Period)
		}
	}
}

// BOA quotes its own custody fee — on the profit a month actually earns, not
// a twelfth of an annual rate on the principal — and carries no withholding
// of either kind: what it pays over is already final. Every other
// custodian, Absa included, stays on the firm's standard terms.
func TestDefaultProfitScheduleTermsBOAIsPricedOnItsOwnTerms(t *testing.T) {
	boa := defaultProfitScheduleTerms("USD", "BOA Custody Account")
	if boa.CustodyFeeBasis != CustodyFeeBasisProfit {
		t.Errorf("BOA custody fee basis = %s, want %s", boa.CustodyFeeBasis, CustodyFeeBasisProfit)
	}
	if boa.CustodyFeePct != DefaultBOACustodyFeePct {
		t.Errorf("BOA custody fee = %.2f%%, want %.2f%%", boa.CustodyFeePct, DefaultBOACustodyFeePct)
	}
	if boa.WithholdingTaxPct != 0 || boa.FinalWithholdingTaxPct != 0 {
		t.Errorf("BOA withholding = %.2f%% at source / %.2f%% final, want 0/0",
			boa.WithholdingTaxPct, boa.FinalWithholdingTaxPct)
	}

	absa := defaultProfitScheduleTerms("USD", "Absa Custody Account")
	if absa.CustodyFeeBasis != CustodyFeeBasisPrincipal {
		t.Errorf("Absa custody fee basis = %s, want %s", absa.CustodyFeeBasis, CustodyFeeBasisPrincipal)
	}
	if absa.CustodyFeePct != DefaultCustodyFeePct {
		t.Errorf("Absa custody fee = %.2f%%, want the firm's standard %.2f%%", absa.CustodyFeePct, DefaultCustodyFeePct)
	}
	if absa.WithholdingTaxPct != DefaultWithholdingTaxPct || absa.FinalWithholdingTaxPct != DefaultFinalWithholdingTaxPct {
		t.Errorf("Absa withholding changed from the firm's standard terms")
	}
}

// A BOA placement's custody fee tracks the profit each month actually
// earns, not the principal — worked against the same USD 1,000,000 at
// 4.25% example every other test in this file uses.
//
// Every month bears it, the one running to maturity included. The exemption
// the principal basis carries is relief for a month the deposit does not
// complete, which a fee struck on that month's own profit does not need:
// applied here it left BOA uncharged on the single-month rollovers its
// Wakala deposits are actually placed as.
func TestBuildProfitMonthsBOACustodyFeeFollowsProfitNotPrincipal(t *testing.T) {
	terms := defaultProfitScheduleTerms("USD", "BOA Custody Account")
	months := buildProfitMonths(1_000_000, 4.25, day("2026-01-01"), day("2026-08-12"), day("2026-07-31"), terms)

	for _, month := range months {
		want := round2(month.GrossProfit * terms.CustodyFeePct / 100)
		if month.CustodyFee != want {
			t.Errorf("%s custody fee = %.2f, want %.2f%% of gross profit %.2f = %.2f",
				month.Label, month.CustodyFee, terms.CustodyFeePct, month.GrossProfit, want)
		}
		if month.WithholdingTax != 0 || month.FinalWithholdingTax != 0 {
			t.Errorf("%s carries withholding on a BOA placement, want none", month.Label)
		}
	}
	if last := months[len(months)-1]; last.CustodyFee == 0 {
		t.Error("the month running to maturity was charged nothing on the profit basis")
	}
}

// parseFixedDepositRateChanges and encodeFixedDepositRateChanges round-trip,
// oldest first, the same contract a lease's or a facility's own dated
// changes carry.
func TestFixedDepositRateChangesRoundTrip(t *testing.T) {
	changes := parseFixedDepositRateChanges("2026-06=5;2026-02=4.75")
	if len(changes) != 2 {
		t.Fatalf("got %d changes, want 2", len(changes))
	}
	if changes[0].EffectiveFrom != "2026-02" || changes[1].EffectiveFrom != "2026-06" {
		t.Errorf("changes are not sorted oldest first: %+v", changes)
	}
	encoded := encodeFixedDepositRateChanges(changes)
	again := parseFixedDepositRateChanges(encoded)
	if len(again) != 2 || again[0].RatePct != 4.75 || again[1].RatePct != 5 {
		t.Errorf("round-trip through %q produced %+v", encoded, again)
	}
}

// rateAt walks the dated changes forward and lets the latest one on or
// before the month in question stand — the base rate applies to anything
// before the first change.
func TestRateAtWalksForwardLatestApplicableWins(t *testing.T) {
	changes := []FixedDepositRateChange{
		{EffectiveFrom: "2026-03", RatePct: 5},
		{EffectiveFrom: "2026-06", RatePct: 5.5},
	}
	cases := map[string]float64{
		"2026-01": 4.25, // before the first change: the base rate
		"2026-03": 5,
		"2026-04": 5,
		"2026-06": 5.5,
		"2026-12": 5.5,
	}
	for period, want := range cases {
		if got := rateAt(4.25, changes, period); got != want {
			t.Errorf("rateAt(%s) = %.2f, want %.2f", period, got, want)
		}
	}
}

// A placement rolled over monthly at a changing rate earns each window at
// whatever rate was in force when it started — the term total is the sum
// of those windows, not one flat multiplication.
func TestBuildProfitMonthsAppliesRateChangesPerWindow(t *testing.T) {
	terms := defaultProfitScheduleTerms("USD", "")
	terms.RateChanges = []FixedDepositRateChange{{EffectiveFrom: "2026-03", RatePct: 5}}
	months := buildProfitMonths(1_000_000, 4.25, day("2026-01-01"), day("2026-05-01"), day("2026-07-31"), terms)

	basis := float64(terms.DayCountBasis)
	for _, month := range months {
		rate := 4.25
		if month.Period >= "2026-03" {
			rate = 5
		}
		want := round2(1_000_000 * (rate / 100) * float64(month.Days) / basis)
		if month.Period != months[len(months)-1].Period && month.GrossProfit != want {
			t.Errorf("%s gross profit = %.2f, want %.2f at %.2f%%", month.Label, month.GrossProfit, rate, want)
		}
	}
}

// A monthly-rollover deposit windows from its own start date, not the first
// of the calendar month it falls in — placed 13 December and maturing one
// month later on 13 January, the whole of that one period's profit is one
// row, received in January, not split into a December sliver and a January
// sliver.
func TestBuildProfitMonthsRollsOverFromItsOwnStartDateNotTheCalendarMonth(t *testing.T) {
	terms := defaultProfitScheduleTerms("USD", "")
	months := buildProfitMonths(1_000_000, 4.25, day("2025-12-13"), day("2026-01-13"), day("2026-01-13"), terms)

	if len(months) != 1 {
		t.Fatalf("one rollover period start to maturity: want 1 month, got %d (%+v)", len(months), months)
	}
	month := months[0]
	if month.Period != "2026-01" || month.Label != "Jan 2026" {
		t.Errorf("period/label = %s/%s, want 2026-01/Jan 2026 — credited to the month it ends in", month.Period, month.Label)
	}
	// Reaches all the way to the maturity date itself: this is the term's
	// only — and so its last — rollover, and a last window is never left a
	// day short of maturity, whole-month term or not.
	if month.Start != "2025-12-13" || month.End != "2026-01-13" {
		t.Errorf("window runs %s to %s, want 2025-12-13 to 2026-01-13", month.Start, month.End)
	}
	if month.Days != 31 {
		t.Errorf("days held = %d, want 31 — the full month, not one short of it", month.Days)
	}
	want := round2(1_000_000 * (4.25 / 100) * float64(month.Days) / 360)
	if month.GrossProfit != want {
		t.Errorf("gross profit = %.2f, want %.2f — the whole period's profit in the one row", month.GrossProfit, want)
	}
}

// A regression pin for the bug a rollover actually hit: a term that is an
// exact whole number of months — the ordinary case, not an edge one — must
// still have its final window reach all the way to maturity. Falling one
// day short would both under-credit that day and date whatever the
// rollover posts for it a day before the rollover itself, which a sparser
// exchange-rate table can then have no rate for at all.
func TestBuildProfitMonthsWholeMonthTermReachesMaturityExactly(t *testing.T) {
	terms := defaultProfitScheduleTerms("USD", "")
	for _, months := range []int{1, 3, 6, 12} {
		start := day("2025-12-13")
		maturity := start.AddDate(0, months, 0)
		schedule := buildProfitMonths(1_000_000, 4.25, start, maturity, maturity, terms)
		last := schedule[len(schedule)-1]
		if last.End != maturity.Format(dateLayout) {
			t.Errorf("%d-month term: last window ends %s, want %s (the maturity date itself)",
				months, last.End, maturity.Format(dateLayout))
		}
	}
}

// An annual maturity built from monthly rollovers lands exactly on the
// twelfth anniversary of the start date — the loop must stop there rather
// than open a thirteenth, zero-day row for it.
func TestBuildProfitMonthsAnnualMaturityFromMonthlyRolloversProducesNoTrailingEmptyMonth(t *testing.T) {
	terms := defaultProfitScheduleTerms("USD", "")
	months := buildProfitMonths(1_000_000, 4.25, day("2025-12-13"), day("2026-12-13"), day("2026-12-13"), terms)

	if len(months) != 12 {
		t.Fatalf("twelve monthly rollovers to an annual maturity: want 12 months, got %d", len(months))
	}
	for _, month := range months {
		if month.Days <= 0 {
			t.Errorf("%s carries %d days, want a genuine rollover period", month.Label, month.Days)
		}
	}
	if months[0].Period != "2026-01" || months[len(months)-1].Period != "2026-12" {
		t.Errorf("first/last period = %s/%s, want 2026-01/2026-12", months[0].Period, months[len(months)-1].Period)
	}
}

// A start date that already falls on the 1st behaves exactly as a
// calendar-month schedule always did — the anniversary cursor and the
// calendar cursor are the same thing in that case.
func TestBuildProfitMonthsOnTheFirstOfTheMonthMatchesCalendarMonths(t *testing.T) {
	months := exampleMonths(t)
	if months[0].Period != "2026-01" || months[0].Label != "Jan 2026" {
		t.Errorf("first month = %s/%s, want 2026-01/Jan 2026", months[0].Period, months[0].Label)
	}
}

// A term maturing a few days past its own monthly anniversary is one month,
// not a month plus an orphan. ODR000045 is the real placement this was
// found on: USD 1,707,579 at 3.25%, 10 Apr to 11 May 2026, which split into
// a 10 Apr - 9 May row and a 10 May - 11 May row, both labelled "May 2026".
func TestBuildProfitMonthsMergesAStubIntoTheMonthItEndsIn(t *testing.T) {
	terms := defaultProfitScheduleTerms("USD", "BOA CUSTODIAL A/C RC0029")
	months := buildProfitMonths(1_707_579, 3.25,
		day("2026-04-10"), day("2026-05-11"), day("2026-10-29"), terms)

	if len(months) != 1 {
		for _, m := range months {
			t.Logf("  %s %s -> %s, %d days", m.Label, m.Start, m.End, m.Days)
		}
		t.Fatalf("the term is one month ending in May: want 1 row, got %d", len(months))
	}
	only := months[0]
	if only.Start != "2026-04-10" || only.End != "2026-05-11" {
		t.Errorf("the row runs %s to %s, want 2026-04-10 to 2026-05-11", only.Start, only.End)
	}
	if only.Label != "May 2026" {
		t.Errorf("label = %q, want \"May 2026\" — the month the profit is received in", only.Label)
	}
	// End - Start over the whole run, the desk's own count applied once to
	// the row rather than to each half of a split that should not exist.
	if only.Days != 31 {
		t.Errorf("days = %d, want 31", only.Days)
	}
	// 1,707,579 at 3.25% over 31 days, Act/360. The split charged 29 days
	// and 1 day — 30 — because the carve dropped the handoff day between
	// them; one row over one run cannot drop a day inside itself.
	if only.GrossProfit != 4778.85 {
		t.Errorf("gross = %.2f, want 4778.85 (31 days, not the 30 the split counted)",
			only.GrossProfit)
	}
	// One month, so one custody fee, not one per window.
	if want := round2(only.GrossProfit * DefaultBOACustodyFeePct / 100); only.CustodyFee != want {
		t.Errorf("custody fee = %.2f, want %.2f", only.CustodyFee, want)
	}
}

// Merging only ever joins rows that would have carried the same label, so a
// placement whose months each end in a month of their own is left exactly as
// it was — the seven-month worked example above included.
func TestBuildProfitMonthsLeavesDistinctMonthsAlone(t *testing.T) {
	months := exampleMonths(t)
	if len(months) != 8 {
		t.Fatalf("the Jan-Aug example still runs 8 rows, got %d", len(months))
	}
	seen := map[string]bool{}
	for _, month := range months {
		if seen[month.Period] {
			t.Errorf("%s appears twice", month.Label)
		}
		seen[month.Period] = true
	}
	total := 0
	for _, month := range months {
		total += month.Days
	}
	if total != 216 {
		t.Errorf("days over the term = %d, want 216 unchanged (the desk's End - Start count)", total)
	}
}
