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
	terms := defaultProfitScheduleTerms("USD")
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
	terms := defaultProfitScheduleTerms("USD")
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
	terms := defaultProfitScheduleTerms("KES")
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
		{"custody fee", january.CustodyFee, 83.33},
		{"excise on the fee", january.ExciseDuty, 16.67},
		{"VAT on the fee plus its excise", january.VAT, 16.00},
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
// would read if WithholdingTaxPct were the only rate set: the custody fee,
// excise, VAT and final withholding are the firm's own downstream expenses,
// settled separately, and must never reduce the cash the bank itself pays
// out.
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
	terms := defaultProfitScheduleTerms("USD")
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

// VAT is charged on the custody fee and the excise duty on it together, not
// on the fee alone — so it is more than the fee times the VAT rate.
func TestBuildProfitMonthsChargesVATOnTheFeePlusItsExcise(t *testing.T) {
	january := exampleMonths(t)[0]
	terms := defaultProfitScheduleTerms("USD")
	want := round2((january.CustodyFee + january.ExciseDuty) * terms.VATPct / 100)
	if january.VAT != want {
		t.Errorf("VAT = %.2f, want %.2f — (fee %.2f + excise %.2f) at %g%%",
			january.VAT, want, january.CustodyFee, january.ExciseDuty, terms.VATPct)
	}
	if feeOnly := round2(january.CustodyFee * terms.VATPct / 100); january.VAT == feeOnly {
		t.Error("VAT was charged on the custody fee alone, leaving the excise duty out of its base")
	}
}

// The custody fee is charged on the principal, not the profit, so it is the
// same in a 27-day month as a 30-day one — except the final month of the
// term, which is fee-exempt however many days it runs.
func TestBuildProfitMonthsChargesAFullCustodyFeeEachMonthExceptTheLast(t *testing.T) {
	months := exampleMonths(t)
	for _, month := range months[:len(months)-1] {
		if month.CustodyFee != 83.33 {
			t.Errorf("%s custody fee = %.2f, want 83.33", month.Label, month.CustodyFee)
		}
	}
	last := months[len(months)-1]
	if last.CustodyFee != 0 {
		t.Errorf("%s (final month) custody fee = %.2f, want 0 — the month running to maturity is fee-exempt", last.Label, last.CustodyFee)
	}
}

// Waiving the final month's custody fee waives the excise and VAT charged on
// it too — both are computed from the fee, so an exempt fee of 0 leaves
// nothing for either to be charged on.
func TestBuildProfitMonthsFinalMonthCarriesNoFeeExciseOrVAT(t *testing.T) {
	months := exampleMonths(t)
	last := months[len(months)-1]
	for _, check := range []struct {
		name string
		got  float64
	}{
		{"custody fee", last.CustodyFee},
		{"excise duty", last.ExciseDuty},
		{"VAT", last.VAT},
	} {
		if check.got != 0 {
			t.Errorf("final month %s = %.2f, want 0", check.name, check.got)
		}
	}
	// Withholding tax is charged on gross profit, not on the fee, so the
	// final month still carries it.
	if last.WithholdingTax == 0 {
		t.Error("final month withholding tax = 0 — should still be charged on gross profit")
	}
}

// A term of a single month is entirely its own final month, so it too is
// fee-exempt rather than charged a fee it would otherwise never repeat.
func TestBuildProfitMonthsSingleMonthTermIsFeeExempt(t *testing.T) {
	terms := defaultProfitScheduleTerms("KES")
	months := buildProfitMonths(1_000_000, 10, day("2026-03-01"), day("2026-03-20"), day("2026-03-31"), terms)
	if len(months) != 1 {
		t.Fatalf("want a single month, got %d", len(months))
	}
	if months[0].CustodyFee != 0 {
		t.Errorf("custody fee = %.2f, want 0", months[0].CustodyFee)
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
	terms := defaultProfitScheduleTerms("KES")
	if got := buildProfitMonths(1_000_000, 4.25, day("2026-08-12"), day("2026-01-01"), day("2026-07-31"), terms); len(got) != 0 {
		t.Errorf("maturity before start: want no months, got %d", len(got))
	}
	if got := buildProfitMonths(0, 4.25, day("2026-01-01"), day("2026-08-12"), day("2026-07-31"), terms); len(got) != 0 {
		t.Errorf("no principal: want no months, got %d", len(got))
	}
}

func TestTermsForTakesThePlacementsOwnRatesOverTheFirmDefaults(t *testing.T) {
	terms := termsFor("KES", models.OrderDetails{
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
	if terms.VATPct != DefaultVATPct {
		t.Errorf("VAT = %v, want the firm default %v", terms.VATPct, DefaultVATPct)
	}
}

func TestTermsForIgnoresAFigureItCannotUse(t *testing.T) {
	terms := termsFor("KES", models.OrderDetails{
		detailClientSharePct: "one hundred and ten",
		detailVATPct:         "160",
		detailCustodyFeePct:  "",
	})
	if terms.ClientSharePct != DefaultClientSharePct {
		t.Errorf("unparseable share applied: %v", terms.ClientSharePct)
	}
	if terms.VATPct != DefaultVATPct {
		t.Errorf("out-of-range VAT applied: %v", terms.VATPct)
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
		got, period := nextUnpushedMonth(months, pushed)
		if got != want {
			t.Fatalf("push %d: amount = %.2f, want %.2f (month %d's own figure, not a running total)", i+1, got, want, i+1)
		}
		if period != months[i].Period {
			t.Errorf("push %d: period = %q, want %q", i+1, period, months[i].Period)
		}
		pushed = round2(pushed + got)
	}
}

func TestNextUnpushedMonthFindsNothingOnceEveryElapsedMonthIsPushed(t *testing.T) {
	months := exampleMonths(t)
	total := allUnpushedProfit(months, 0)

	got, period := nextUnpushedMonth(months, total)
	if got != 0 || period != "" {
		t.Errorf("fully pushed = (%.2f, %q), want (0, \"\")", got, period)
	}
}

// A push that landed off a month boundary — which should never happen in
// practice, since every push stops at one — must not be read as "nothing
// pushed yet" and hand back a month already covered.
func TestNextUnpushedMonthIsNotFooledByAFractionOfTheFirstMonth(t *testing.T) {
	months := exampleMonths(t)
	amounts := elapsedAmounts(t)

	got, _ := nextUnpushedMonth(months, amounts[0]/2)
	if got != amounts[0] {
		t.Errorf("mid-month pushed figure = %.2f, want the first month's own %.2f again, not the second month's", got, amounts[0])
	}
}

func TestAllUnpushedProfitSumsEveryElapsedMonthNotYetPushed(t *testing.T) {
	months := exampleMonths(t)
	amounts := elapsedAmounts(t)

	want := 0.0
	for _, amount := range amounts {
		want = round2(want + amount)
	}
	if got := allUnpushedProfit(months, 0); got != want {
		t.Errorf("nothing pushed yet: total = %.2f, want %.2f", got, want)
	}

	// Already level with the first two months: only the rest is still owed.
	already := round2(amounts[0] + amounts[1])
	if got := allUnpushedProfit(months, already); got != round2(want-already) {
		t.Errorf("partly pushed: remaining = %.2f, want %.2f", got, round2(want-already))
	}

	// Fully level: nothing left.
	if got := allUnpushedProfit(months, want); got != 0 {
		t.Errorf("fully pushed: remaining = %.2f, want 0", got)
	}
}

// Pushing one month at a time, right through to the end of what has
// elapsed, must land on exactly the same total allUnpushedProfit would push
// in one go from a standing start — two ways of reading the same schedule
// agreeing with each other.
func TestPushingEveryMonthInTurnAddsUpToAllUnpushedProfit(t *testing.T) {
	months := exampleMonths(t)
	want := allUnpushedProfit(months, 0)

	pushed := 0.0
	for {
		amount, _ := nextUnpushedMonth(months, pushed)
		if amount == 0 {
			break
		}
		pushed = round2(pushed + amount)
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

		next, period := nextUnpushedMonth(months, pushed)
		if next != amounts[i] || period != months[i].Period {
			t.Fatalf("after %d push(es): next = (%.2f, %q), want (%.2f, %q)",
				i, next, period, amounts[i], months[i].Period)
		}
		pushed = round2(pushed + next)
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
