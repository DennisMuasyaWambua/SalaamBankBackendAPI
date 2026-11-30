package services

import (
	"strconv"
	"testing"

	"fundmanagementbackend/internal/models"
)

// A facility's schedule is what a borrower is actually billed and what a
// client is actually paid, so the arithmetic is pinned here against a worked
// example: USD 1,200,000 at 9%, twelve monthly repayments from 31 January
// 2026. The calculation is separated from the query, so it is checked
// without a database.

func exampleFacilityTerms() PrivateFinancingTerms {
	return privateFinancingTermsFor(models.OrderDetails{
		detailRepayments:         "12",
		detailRepaymentFrequency: "Monthly",
	}, nil)
}

func exampleFacility(t *testing.T) []PrivateFinancingRepayment {
	t.Helper()
	return buildFacilityRepayments(1_200_000, 9, day("2026-01-31"), day("2026-12-31"), exampleFacilityTerms())
}

// The same facility written on a reducing balance instead, which a facility
// must now say of itself.
func reducingFacilityTerms() PrivateFinancingTerms {
	return privateFinancingTermsFor(models.OrderDetails{
		detailRepayments:         "12",
		detailRepaymentFrequency: "Monthly",
		detailProfitBasis:        ProfitBasisReducingBalance,
	}, nil)
}

func reducingFacility(t *testing.T) []PrivateFinancingRepayment {
	t.Helper()
	return buildFacilityRepayments(1_200_000, 9, day("2026-01-31"), day("2026-12-31"), reducingFacilityTerms())
}

func TestFacilityRepaymentsReturnExactlyThePrincipalAdvanced(t *testing.T) {
	repayments := exampleFacility(t)
	if len(repayments) != 12 {
		t.Fatalf("twelve monthly repayments: got %d", len(repayments))
	}

	total := 0.0
	for _, repayment := range repayments {
		total = round2(total + repayment.Principal)
	}
	if total != 1_200_000 {
		t.Errorf("principal repaid over the term = %.2f, want exactly 1200000.00", total)
	}
	if last := repayments[len(repayments)-1]; last.ClosingBalance != 0 {
		t.Errorf("balance after the final repayment = %.2f, want 0", last.ClosingBalance)
	}
}

// A flat facility strikes the whole term's profit once and divides it
// evenly: every repayment is the same amount and carries the same profit.
// This is the default, and it is how the reporting workbook schedules a
// facility, so it is pinned against the workbook's own arithmetic.
func TestFacilityFlatBasisDividesTheTermsProfitEvenly(t *testing.T) {
	terms := exampleFacilityTerms()
	if terms.ProfitBasis != ProfitBasisFlat {
		t.Fatalf("default profit basis = %q, want %q", terms.ProfitBasis, ProfitBasisFlat)
	}
	if terms.Years != 1 {
		t.Fatalf("twelve monthly repayments = %.4f years, want 1", terms.Years)
	}

	repayments := exampleFacility(t)
	// 1,200,000 at 9% for one year is 108,000 of profit over twelve
	// repayments: 9,000 each, every repayment alike.
	for _, repayment := range repayments {
		if repayment.Profit != 9000 {
			t.Errorf("%s: profit = %.2f, want 9000.00 on a flat facility",
				repayment.Period, repayment.Profit)
		}
		if repayment.Total != 109000 {
			t.Errorf("%s: repayment = %.2f, want 109000.00 (100,000 principal + 9,000 profit)",
				repayment.Period, repayment.Total)
		}
	}

	// Cost price and principal both close at exactly zero.
	last := repayments[len(repayments)-1]
	if last.ClosingBalance != 0 || last.EndingBalance != 0 {
		t.Errorf("final repayment leaves %.2f principal and %.2f of the cost price, want both 0",
			last.ClosingBalance, last.EndingBalance)
	}
	if first := repayments[0]; first.EndingBalance != round2(1_308_000-109_000) {
		t.Errorf("after one repayment %.2f of the cost price is left, want %.2f",
			first.EndingBalance, round2(1_308_000-109_000))
	}
}

// A facility quoted in years need not have its repayments counted out by
// hand: four years semi-monthly is ninety-six of them, and the term's profit
// is struck on the years either way.
func TestFacilityTermInYearsImpliesItsRepayments(t *testing.T) {
	terms := privateFinancingTermsFor(models.OrderDetails{
		detailFacilityYears:      "4",
		detailRepaymentFrequency: "Semi-Monthly",
	}, nil)
	if terms.Repayments != 96 {
		t.Errorf("four years semi-monthly = %d repayments, want 96", terms.Repayments)
	}
	if terms.Years != 4 {
		t.Errorf("term = %.2f years, want 4", terms.Years)
	}

	// 1,000,000 at 9% over four years is 360,000 of profit, whatever the
	// cadence: the term is what it is struck on.
	repayments := buildFacilityRepayments(1_000_000, 9, day("2025-12-12"), day("2025-12-12"), terms)
	total := 0.0
	for _, repayment := range repayments {
		total = round2(total + repayment.Profit)
	}
	if total != 360_000 {
		t.Errorf("term's profit = %.2f, want 360000.00 (1,000,000 × 9%% × 4)", total)
	}
}

// An advance is settled at the outset, so it is never financed: it earns no
// profit and is never scheduled.
func TestFacilityAdvanceIsNeitherFinancedNorScheduled(t *testing.T) {
	terms := privateFinancingTermsFor(models.OrderDetails{
		detailRepayments: "12",
		detailAdvance:    "200000",
	}, nil)
	if terms.Advance != 200_000 {
		t.Fatalf("advance = %.2f, want 200000.00", terms.Advance)
	}

	repayments := buildFacilityRepayments(1_200_000, 9, day("2026-01-31"), day("2026-12-31"), terms)
	principal, profit := 0.0, 0.0
	for _, repayment := range repayments {
		principal = round2(principal + repayment.Principal)
		profit = round2(profit + repayment.Profit)
	}
	// Only the million financed amortises, and only it earns.
	if principal != 1_000_000 {
		t.Errorf("principal scheduled = %.2f, want 1000000.00 (1,200,000 less the 200,000 advance)", principal)
	}
	if profit != 90_000 {
		t.Errorf("profit over the term = %.2f, want 90000.00 (1,000,000 × 9%%)", profit)
	}
}

// Profit falls as the balance does — that is what a reducing-balance
// facility means, and a facility written that way must say so, since the
// house convention is flat.
func TestFacilityProfitFallsWithTheOutstandingBalance(t *testing.T) {
	if !reducingFacilityTerms().Overridden {
		t.Error("a facility stating a reducing balance should read as overridden")
	}
	repayments := reducingFacility(t)

	// First month: the whole principal is outstanding, one month at 9% a year.
	if got := repayments[0].Profit; got != 9000 {
		t.Errorf("first repayment's profit = %.2f, want 9000.00 (1,200,000 × 9%% ÷ 12)", got)
	}
	// Last month: only one twelfth is still owing.
	if got := repayments[11].Profit; got != 750 {
		t.Errorf("final repayment's profit = %.2f, want 750.00 (100,000 × 9%% ÷ 12)", got)
	}

	for i := 1; i < len(repayments); i++ {
		if repayments[i].Profit > repayments[i-1].Profit {
			t.Errorf("repayment %d earns more profit than %d — balance is not reducing",
				i+1, i)
		}
		if repayments[i].OpeningBalance != repayments[i-1].ClosingBalance {
			t.Errorf("repayment %d opens at %.2f but %d closed at %.2f",
				i+1, repayments[i].OpeningBalance, i, repayments[i-1].ClosingBalance)
		}
	}
}

// The manager takes the larger share on a facility — the reverse of a
// deposit — and the two shares must always add back to the net profit, after
// the custodian's cut.
func TestFacilityDefaultSplitFavoursTheManager(t *testing.T) {
	terms := exampleFacilityTerms()
	if terms.ClientSharePct != DefaultPrivateFinancingClientSharePct {
		t.Errorf("default client share = %.2f%%, want %.2f%%",
			terms.ClientSharePct, DefaultPrivateFinancingClientSharePct)
	}
	if terms.FirmSharePct <= terms.ClientSharePct {
		t.Errorf("manager's share %.2f%% should exceed the client's %.2f%% on a facility",
			terms.FirmSharePct, terms.ClientSharePct)
	}

	for _, repayment := range exampleFacility(t) {
		if got := round2(repayment.ClientShare + repayment.FirmShare); got != repayment.NetProfit {
			t.Errorf("%s: shares add to %.2f, want the net profit %.2f",
				repayment.Period, got, repayment.NetProfit)
		}
		if got := round2(repayment.CustodyFee + repayment.NetProfit); got != repayment.Profit {
			t.Errorf("%s: custody fee plus net = %.2f, want the gross profit %.2f",
				repayment.Period, got, repayment.Profit)
		}
	}
}

// The custodian takes a share of the profit a facility earns — not a rate on
// the principal the way a deposit's custody fee works — and it comes off
// before the client and the firm divide anything.
func TestFacilityCustodyFeeIsAShareOfProfitEarned(t *testing.T) {
	if DefaultPrivateCreditCustodyFeePct != 1 {
		t.Fatalf("default custody fee = %.2f%%, want 1%%", DefaultPrivateCreditCustodyFeePct)
	}

	first := exampleFacility(t)[0]
	// 1,200,000 at 9% for one month is 9,000 of profit; 1% of that is 90.
	if first.Profit != 9000 {
		t.Fatalf("fixture: first profit = %.2f, want 9000.00", first.Profit)
	}
	if first.CustodyFee != 90 {
		t.Errorf("custody fee = %.2f, want 90.00 (1%% of the 9,000 earned)", first.CustodyFee)
	}
	if first.NetProfit != 8910 {
		t.Errorf("net profit = %.2f, want 8910.00", first.NetProfit)
	}
	// The split applies to the net, not the gross: 30% of 8,910.
	if first.ClientShare != 2673 {
		t.Errorf("client share = %.2f, want 2673.00 (30%% of the net)", first.ClientShare)
	}

	// On a reducing-balance facility the fee falls with the profit it is
	// charged on, since the profit falls with the balance.
	last := reducingFacility(t)[11]
	if last.CustodyFee >= reducingFacility(t)[0].CustodyFee {
		t.Errorf("final custody fee %.2f should be below the first %.2f",
			last.CustodyFee, first.CustodyFee)
	}

	// A facility may carry its own fee.
	own := privateFinancingTermsFor(models.OrderDetails{
		detailRepayments:    "12",
		detailCustodyFeePct: "2.5",
	}, nil)
	if own.CustodyFeePct != 2.5 || !own.Overridden {
		t.Errorf("captured custody fee = %.2f%% (overridden %v), want 2.5%% overridden",
			own.CustodyFeePct, own.Overridden)
	}
}

// Semi-monthly repayments fall twice a month, on the 12th and the 24th
// unless the facility names its own two days — a cadence that cannot be
// expressed in whole months at all, and which must not drift off the
// calendar the way a fixed fifteen-day step would.
func TestFacilitySemiMonthlyFallsOnTheTwelfthAndTwentyFourth(t *testing.T) {
	terms := privateFinancingTermsFor(models.OrderDetails{
		detailRepayments:         "6",
		detailRepaymentFrequency: "Semi-Monthly",
	}, nil)
	if terms.PeriodsPerYear != 24 {
		t.Fatalf("semi-monthly = %d periods a year, want 24", terms.PeriodsPerYear)
	}
	if got := terms.SemiMonthlyDays; len(got) != 2 || got[0] != 12 || got[1] != 24 {
		t.Fatalf("default semi-monthly days = %v, want [12 24]", got)
	}

	// Starting on the 12th: 12th, 24th, 12th, 24th, …
	fromFirst := buildFacilityRepayments(1_200_000, 9, day("2025-12-12"), day("2026-12-31"), terms)
	wantFirst := []string{
		"2025-12-12", "2025-12-24", "2026-01-12", "2026-01-24", "2026-02-12", "2026-02-24",
	}
	for i, due := range wantFirst {
		if fromFirst[i].DueDate != due {
			t.Errorf("from the 12th, repayment %d falls %s, want %s", i+1, fromFirst[i].DueDate, due)
		}
	}

	// Starting after the 12th snaps onto the 24th rail instead.
	fromSecond := buildFacilityRepayments(1_200_000, 9, day("2025-12-20"), day("2026-12-31"), terms)
	wantSecond := []string{
		"2025-12-24", "2026-01-12", "2026-01-24", "2026-02-12", "2026-02-24", "2026-03-12",
	}
	for i, due := range wantSecond {
		if fromSecond[i].DueDate != due {
			t.Errorf("from the 24th, repayment %d falls %s, want %s", i+1, fromSecond[i].DueDate, due)
		}
	}

	// Half a year's profit over six of twenty-four periods: the term here is
	// six twenty-fourths of a year, so 1,200,000 × 9% × 6/24 = 27,000,
	// which is 4,500 a repayment.
	if got := fromFirst[0].Profit; got != 4500 {
		t.Errorf("semi-monthly profit = %.2f, want 4500.00 (half a monthly period)", got)
	}
}

// A facility repaying on its own two days says so, and a day past the end of
// a short month clamps to that month's last — which is how a facility
// written to the 15th and month-end is captured.
func TestFacilitySemiMonthlyDaysAreTheFacilitysOwn(t *testing.T) {
	terms := privateFinancingTermsFor(models.OrderDetails{
		detailRepayments:         "6",
		detailRepaymentFrequency: "Semi-Monthly",
		detailSemiMonthlyDays:    "15,31",
	}, nil)
	if got := terms.SemiMonthlyDays; len(got) != 2 || got[0] != 15 || got[1] != 31 {
		t.Fatalf("captured semi-monthly days = %v, want [15 31]", got)
	}
	if !terms.Overridden {
		t.Error("a facility naming its own repayment days should read as overridden")
	}

	repayments := buildFacilityRepayments(1_200_000, 9, day("2026-01-15"), day("2026-12-31"), terms)
	want := []string{
		"2026-01-15", "2026-01-31", "2026-02-15", "2026-02-28", "2026-03-15", "2026-03-31",
	}
	for i, due := range want {
		if repayments[i].DueDate != due {
			t.Errorf("repayment %d falls %s, want %s", i+1, repayments[i].DueDate, due)
		}
	}

	// Nonsense days leave the house pair standing rather than scheduling a
	// facility onto a day that does not exist.
	for _, raw := range []string{"", "12", "0,40", "12,12", "the 12th and 24th"} {
		got := privateFinancingTermsFor(models.OrderDetails{
			detailRepayments:         "6",
			detailRepaymentFrequency: "Semi-Monthly",
			detailSemiMonthlyDays:    raw,
		}, nil)
		if len(got.SemiMonthlyDays) != 2 || got.SemiMonthlyDays[0] != 12 || got.SemiMonthlyDays[1] != 24 {
			t.Errorf("days %q were read as %v, want the default [12 24] to stand", raw, got.SemiMonthlyDays)
		}
	}
}

// The split may be renegotiated while a facility runs. A change bites from
// the start of the month it names — both of a semi-monthly month's
// repayments together — and nothing before it is restated.
func TestFacilityShareChangeAppliesFromItsMonthAndRestatesNothing(t *testing.T) {
	terms := privateFinancingTermsFor(models.OrderDetails{
		detailRepayments:         "8",
		detailRepaymentFrequency: "Semi-Monthly",
		detailClientSharePct:     "30",
		detailShareChanges:       "2026-02=80",
	}, nil)
	if len(terms.ShareChanges) != 1 || terms.ShareChanges[0].ClientSharePct != 80 {
		t.Fatalf("share changes = %+v, want one change to 80%%", terms.ShareChanges)
	}

	repayments := buildFacilityRepayments(1_200_000, 9, day("2026-01-12"), day("2026-12-31"), terms)
	wantPct := []float64{30, 30, 80, 80, 80, 80, 80, 80}
	for i, want := range wantPct {
		if repayments[i].ClientSharePct != want {
			t.Errorf("repayment %d (%s) divided on %.0f%%, want %.0f%%",
				i+1, repayments[i].DueDate, repayments[i].ClientSharePct, want)
		}
		if got := round2(repayments[i].ClientShare + repayments[i].FirmShare); got != repayments[i].NetProfit {
			t.Errorf("repayment %d: shares add to %.2f, want the net profit %.2f",
				i+1, got, repayments[i].NetProfit)
		}
	}

	// Both January repayments keep the original split; both February ones
	// move. A change never divides a month between two splits.
	if repayments[1].Period != "2026-01" || repayments[2].Period != "2026-02" {
		t.Fatalf("fixture: repayments 2 and 3 fall %s and %s, want 2026-01 and 2026-02",
			repayments[1].Period, repayments[2].Period)
	}

	// A clause naming no month, or a percentage outside 0–100, is dropped
	// rather than guessed at.
	for _, raw := range []string{"80", "nonsense=80", "2026-02=140", "2026-02=-1", "2026-13=50"} {
		if got := parseShareChanges(raw); len(got) != 0 {
			t.Errorf("share change %q was read as %+v, want it dropped", raw, got)
		}
	}
}

// The whole thing end to end, pinned against the reporting workbook's own
// worked facility: USD 1,430,307.69 at 9% over four years, repaying on the
// 12th and the 24th from a disbursement on 1 December 2025, custody 1% of
// profit, the client on 30% of the net until the split was renegotiated to
// 80% from August 2026.
//
// Every figure below is the workbook's. If any of them moves, the schedule
// this system bills on has stopped agreeing with the one the desk reports
// on, which is the thing most worth catching.
func TestFacilityMatchesTheReportingWorkbook(t *testing.T) {
	details := models.OrderDetails{
		detailFacilityYears:      "4",
		detailRepaymentFrequency: "Semi-Monthly",
		detailCustodyFeePct:      "1",
		detailClientSharePct:     "30",
		detailShareChanges:       "2026-08=80",
	}
	terms := privateFinancingTermsFor(details, nil)

	disbursed := "2025-12-01"
	firstDue, err := facilityFirstDue(models.Order{PlacementDate: &disbursed, Details: details}, terms)
	if err != nil {
		t.Fatalf("first repayment date: %v", err)
	}
	// Money out on the 1st repays on the 12th — the next rail of the grid,
	// not a whole period later and never the day of disbursement itself.
	if got := firstDue.Format(dateLayout); got != "2025-12-12" {
		t.Fatalf("first repayment falls %s, want 2025-12-12", got)
	}

	repayments := buildFacilityRepayments(1_430_307.69, 9, firstDue, day("2030-01-01"), terms)
	if len(repayments) != 96 {
		t.Fatalf("four years on the 12th and 24th = %d repayments, want 96", len(repayments))
	}

	for _, want := range []struct {
		what string
		got  float64
		then float64
	}{
		{"repayment", repayments[0].Total, 20_262.69},
		{"principal per repayment", repayments[0].Principal, 14_899.04},
		{"profit per repayment", repayments[0].Profit, 5_363.65},
		{"custody fee per repayment", repayments[0].CustodyFee, 53.64},
	} {
		if want.got != want.then {
			t.Errorf("%s = %.2f, want %.2f", want.what, want.got, want.then)
		}
	}

	profit, custody, client, firm := 0.0, 0.0, 0.0, 0.0
	for _, repayment := range repayments {
		profit = round2(profit + repayment.Profit)
		custody = round2(custody + repayment.CustodyFee)
		client = round2(client + repayment.ClientShare)
		firm = round2(firm + repayment.FirmShare)
	}
	if profit != 514_910.77 {
		t.Errorf("term's profit = %.2f, want 514910.77 (1,430,307.69 × 9%% × 4)", profit)
	}
	if custody != 5_149.44 {
		t.Errorf("custody fee over the term = %.2f, want 5149.44", custody)
	}
	if got := round2(client + firm); got != round2(profit-custody) {
		t.Errorf("shares add to %.2f, want the net profit %.2f", got, round2(profit-custody))
	}

	// The renegotiation bites in August, and takes both of that month's
	// repayments with it.
	for _, want := range []struct {
		index int
		due   string
		pct   float64
	}{
		{14, "2026-07-12", 30}, {15, "2026-07-24", 30},
		{16, "2026-08-12", 80}, {17, "2026-08-24", 80},
	} {
		repayment := repayments[want.index]
		if repayment.DueDate != want.due || repayment.ClientSharePct != want.pct {
			t.Errorf("repayment %d falls %s on %.0f%%, want %s on %.0f%%",
				repayment.Number, repayment.DueDate, repayment.ClientSharePct, want.due, want.pct)
		}
	}

	last := repayments[len(repayments)-1]
	if last.DueDate != "2029-11-24" {
		t.Errorf("final repayment falls %s, want 2029-11-24", last.DueDate)
	}
	if last.ClosingBalance != 0 || last.EndingBalance != 0 {
		t.Errorf("facility closes owing %.2f principal and %.2f of its cost price, want both 0",
			last.ClosingBalance, last.EndingBalance)
	}
}

// A facility runs for years, so the term's totals say nothing about the
// calendar year a reader is actually in. Year to date is what has fallen due
// in this year — earned, whether or not anyone has pressed collect.
func TestFacilityYearToDateCountsThisCalendarYearOnly(t *testing.T) {
	terms := privateFinancingTermsFor(models.OrderDetails{
		detailFacilityYears:      "2",
		detailRepaymentFrequency: "Semi-Monthly",
		detailCustodyFeePct:      "1",
		detailClientSharePct:     "30",
	}, nil)
	// 1,000,000 at 9% over two years is 180,000 of profit over 48
	// repayments: 3,750 each. The term starts on 12 January 2026, so 2026
	// carries 24 of them and 2027 the other 24.
	repayments := buildFacilityRepayments(1_000_000, 9, day("2026-01-12"), day("2026-07-24"), terms)
	schedule := &PrivateFinancingSchedule{Repayments: repayments}
	schedule.sumYearToDate(2026)

	if schedule.YearToDateYear != 2026 {
		t.Fatalf("year to date is for %d, want 2026", schedule.YearToDateYear)
	}
	// By 24 July, fourteen of 2026's repayments have fallen due: both rails
	// of each month from January through July.
	if schedule.RepaymentsToDate != 14 || schedule.RepaymentsThisYear != 24 {
		t.Errorf("%d of %d repayments due year to date, want 14 of 24",
			schedule.RepaymentsToDate, schedule.RepaymentsThisYear)
	}
	if schedule.ProfitYearToDate != round2(14*3750) {
		t.Errorf("profit year to date = %.2f, want %.2f",
			schedule.ProfitYearToDate, round2(14*3750))
	}
	if schedule.ProfitThisYear != round2(24*3750) {
		t.Errorf("profit scheduled this year = %.2f, want %.2f",
			schedule.ProfitThisYear, round2(24*3750))
	}
	// The shares and the custodian's cut add back to the profit earned, as
	// they do everywhere else.
	if got := round2(schedule.ClientYearToDate + schedule.FirmYearToDate + schedule.CustodyYearToDate); got != schedule.ProfitYearToDate {
		t.Errorf("year-to-date shares and custody add to %.2f, want the profit %.2f",
			got, schedule.ProfitYearToDate)
	}

	// The following year counts its own repayments, not the term's total.
	next := &PrivateFinancingSchedule{Repayments: repayments}
	next.sumYearToDate(2027)
	if next.RepaymentsThisYear != 24 {
		t.Errorf("2027 carries %d repayments, want 24", next.RepaymentsThisYear)
	}
	// Nothing in 2027 has fallen due as at the schedule's own as-of date.
	if next.ProfitYearToDate != 0 {
		t.Errorf("2027 profit year to date = %.2f, want 0 — none of it has fallen due",
			next.ProfitYearToDate)
	}

	// A year the facility does not run in earns nothing and is scheduled
	// nothing, rather than falling back on the term.
	none := &PrivateFinancingSchedule{Repayments: repayments}
	none.sumYearToDate(2030)
	if none.ProfitThisYear != 0 || none.RepaymentsThisYear != 0 {
		t.Errorf("a year outside the term shows %.2f over %d repayments, want nothing",
			none.ProfitThisYear, none.RepaymentsThisYear)
	}
}

// The two rollups are the same repayments counted another way, so they must
// add to the same money: a semi-monthly facility is two repayments a month
// and twenty-four a year.
func TestFacilityRollupsAgreeWithTheRepaymentsTheyGroup(t *testing.T) {
	terms := privateFinancingTermsFor(models.OrderDetails{
		detailFacilityYears:      "2",
		detailRepaymentFrequency: "Semi-Monthly",
	}, nil)
	repayments := buildFacilityRepayments(1_000_000, 9, day("2026-01-12"), day("2026-06-30"), terms)
	if len(repayments) != 48 {
		t.Fatalf("two years semi-monthly = %d repayments, want 48", len(repayments))
	}

	months := groupRepayments(repayments,
		func(r PrivateFinancingRepayment) string { return r.Period },
		func(r PrivateFinancingRepayment) string { return r.Label })
	years := groupRepayments(repayments,
		func(r PrivateFinancingRepayment) string { return strconv.Itoa(r.FacilityYear) },
		func(r PrivateFinancingRepayment) string { return "Year " + strconv.Itoa(r.FacilityYear) })

	if len(months) != 24 {
		t.Errorf("forty-eight semi-monthly repayments fall in %d months, want 24", len(months))
	}
	if len(years) != 2 {
		t.Errorf("a two-year term groups into %d years, want 2", len(years))
	}
	if months[0].LastNumber != 2 || len(months[0].DueDates) != 2 {
		t.Errorf("first month covers repayments to %d over %d dates, want 2 and 2",
			months[0].LastNumber, len(months[0].DueDates))
	}

	for _, group := range [][]PrivateFinancingPeriod{months, years} {
		principal, profit, client := 0.0, 0.0, 0.0
		for _, period := range group {
			principal = round2(principal + period.Principal)
			profit = round2(profit + period.Profit)
			client = round2(client + period.ClientShare)
		}
		if principal != 1_000_000 {
			t.Errorf("rollup principal = %.2f, want 1000000.00", principal)
		}
		if profit != 180_000 {
			t.Errorf("rollup profit = %.2f, want 180000.00 (1,000,000 × 9%% × 2)", profit)
		}
		if client == 0 {
			t.Error("rollup client share came to nothing")
		}
	}
	// The last group closes the facility out, as the last repayment does.
	if last := years[len(years)-1]; last.ClosingBalance != 0 || last.EndingBalance != 0 {
		t.Errorf("final year leaves %.2f principal and %.2f cost price, want both 0",
			last.ClosingBalance, last.EndingBalance)
	}
}

// The split is the facility's own to state, and is what the schedule divides
// on — the whole point of making it modifiable.
func TestFacilitySplitIsOverriddenPerFacility(t *testing.T) {
	terms := privateFinancingTermsFor(models.OrderDetails{
		detailRepayments:     "12",
		detailClientSharePct: "45",
	}, nil)
	if !terms.Overridden {
		t.Error("a facility stating its own split should read as overridden")
	}
	if terms.ClientSharePct != 45 || terms.FirmSharePct != 55 {
		t.Errorf("split = %.2f/%.2f, want 45/55", terms.ClientSharePct, terms.FirmSharePct)
	}

	repayments := buildFacilityRepayments(1_200_000, 9, day("2026-01-31"), day("2026-12-31"), terms)
	// The split applies to the profit left after the custodian's 1%: 45% of
	// 8,910, not 45% of the 9,000 gross.
	if got := repayments[0].ClientShare; got != 4009.50 {
		t.Errorf("client share at 45%% of the net = %.2f, want 4009.50", got)
	}
}

// A nonsense split is ignored rather than applied: it would otherwise pay a
// client more than the facility earned, or less than nothing.
func TestFacilitySplitRefusesAFigureOutsideZeroToAHundred(t *testing.T) {
	for _, raw := range []string{"-5", "140", "not a number", ""} {
		terms := privateFinancingTermsFor(models.OrderDetails{
			detailRepayments:     "12",
			detailClientSharePct: raw,
		}, nil)
		if terms.ClientSharePct != DefaultPrivateFinancingClientSharePct {
			t.Errorf("split %q was applied as %.2f%%, want the default to stand",
				raw, terms.ClientSharePct)
		}
	}
}

func TestFacilityRepaymentFrequencySetsThePeriod(t *testing.T) {
	for frequency, perYear := range map[string]int{
		"Semi-Monthly": 24, "Monthly": 12, "Quarterly": 4, "Semi-Annual": 2, "Annual": 1,
		"": 12, "something else": 12,
	} {
		if got := cadenceFor(frequency).PeriodsPerYear; got != perYear {
			t.Errorf("%q = %d periods a year, want %d", frequency, got, perYear)
		}
	}

	// A quarterly facility earns three months of profit per repayment.
	terms := privateFinancingTermsFor(models.OrderDetails{
		detailRepayments:         "4",
		detailRepaymentFrequency: "Quarterly",
	}, nil)
	repayments := buildFacilityRepayments(1_200_000, 9, day("2026-03-31"), day("2027-03-31"), terms)
	if len(repayments) != 4 {
		t.Fatalf("four quarterly repayments: got %d", len(repayments))
	}
	if got := repayments[0].Profit; got != 27000 {
		t.Errorf("first quarter's profit = %.2f, want 27000.00 (1,200,000 × 9%% × 3/12)", got)
	}
	if repayments[1].DueDate != "2026-06-30" {
		t.Errorf("second repayment falls %s, want 2026-06-30", repayments[1].DueDate)
	}
}

// A facility written to repay on month-end must stay on month-end. Go's own
// AddDate would spill 31 March + 3 months to 1 July and walk the whole
// schedule off its dates, so the clamp is pinned here.
func TestFacilityRepaymentsStayOnMonthEnd(t *testing.T) {
	terms := privateFinancingTermsFor(models.OrderDetails{
		detailRepayments:         "4",
		detailRepaymentFrequency: "Quarterly",
	}, nil)
	repayments := buildFacilityRepayments(1_200_000, 9, day("2026-03-31"), day("2027-03-31"), terms)

	want := []string{"2026-03-31", "2026-06-30", "2026-09-30", "2026-12-31"}
	for i, due := range want {
		if repayments[i].DueDate != due {
			t.Errorf("repayment %d falls %s, want %s", i+1, repayments[i].DueDate, due)
		}
	}

	// February is the sharpest case: a 31st clamps to the 28th, or the 29th
	// in a leap year, and never to 1 March.
	monthly := privateFinancingTermsFor(models.OrderDetails{detailRepayments: "3"}, nil)
	leap := buildFacilityRepayments(300_000, 9, day("2028-01-31"), day("2028-12-31"), monthly)
	if leap[1].DueDate != "2028-02-29" {
		t.Errorf("leap February = %s, want 2028-02-29", leap[1].DueDate)
	}
	plain := buildFacilityRepayments(300_000, 9, day("2026-01-31"), day("2026-12-31"), monthly)
	if plain[1].DueDate != "2026-02-28" {
		t.Errorf("non-leap February = %s, want 2026-02-28", plain[1].DueDate)
	}
}

// Only what has fallen due may be collected, and only once.
func TestFacilityCollectionWalksOneRepaymentAtATime(t *testing.T) {
	// By 15 March, the January and February repayments have fallen due; the
	// March one has not.
	repayments := buildFacilityRepayments(1_200_000, 9, day("2026-01-31"), day("2026-03-15"), exampleFacilityTerms())

	due := 0
	for _, repayment := range repayments {
		if repayment.Due {
			due++
		}
	}
	if due != 2 {
		t.Fatalf("by 15 March the January and February repayments are due: got %d", due)
	}

	repaid := 0.0
	for i := 0; i < due; i++ {
		next := nextUncollectedRepayment(repayments, repaid)
		if next == nil {
			t.Fatalf("collection %d: nothing offered, want repayment %d", i+1, i+1)
		}
		if next.Number != i+1 {
			t.Errorf("collection %d offered repayment %d, want %d", i+1, next.Number, i+1)
		}
		repaid = round2(repaid + next.Principal)
	}
	if next := nextUncollectedRepayment(repayments, repaid); next != nil {
		t.Errorf("everything due is collected, but repayment %d was still offered", next.Number)
	}
}

// Closing a facility early settles the whole balance, not just the arrears —
// which is the difference between remainingRepayments and uncollectedRepayments.
func TestFacilityPayoffSettlesEverythingStillOwing(t *testing.T) {
	repayments := buildFacilityRepayments(1_200_000, 9, day("2026-01-31"), day("2026-03-15"), exampleFacilityTerms())

	arrears := uncollectedRepayments(repayments, 0)
	if len(arrears) != 2 {
		t.Errorf("arrears = %d repayments, want the 2 already due", len(arrears))
	}

	whole := remainingRepayments(repayments, 0)
	if len(whole) != 12 {
		t.Errorf("early payoff = %d repayments, want all 12", len(whole))
	}

	principal := 0.0
	for _, repayment := range whole {
		principal = round2(principal + repayment.Principal)
	}
	if principal != 1_200_000 {
		t.Errorf("payoff principal = %.2f, want the whole 1200000.00", principal)
	}
}

// A facility accrues through the same path a deposit does, so its profit has
// to arrive in the shape that path reads: no withholding, which a facility
// does not carry, but a custody fee, which it does.
func TestFacilityAccruesWithCustodyFeeButNoTax(t *testing.T) {
	repayment := exampleFacility(t)[0]
	figures := repayment.figuresFor()

	if figures.GrossProfit != repayment.Profit || figures.AmountReceivable != repayment.Profit {
		t.Errorf("gross %.2f / receivable %.2f, want both at the profit %.2f",
			figures.GrossProfit, figures.AmountReceivable, repayment.Profit)
	}
	if figures.WithholdingTax != 0 || figures.FinalWithholdingTax != 0 {
		t.Error("a facility carries no withholding")
	}
	if figures.CustodyFee != repayment.CustodyFee {
		t.Errorf("custody fee carried = %.2f, want %.2f", figures.CustodyFee, repayment.CustodyFee)
	}

	legs := accrualLegsFor(privateCreditAssetClass, figures, "AEL 3", repayment.Period, "2110")
	_, income := sumLegs(legs, AccPrivateFinancingIncome)
	if income != repayment.Profit {
		t.Errorf("income credited = %.2f, want the whole gross profit %.2f", income, repayment.Profit)
	}
	custody, _ := sumLegs(legs, AccCustodyFeeExpense)
	if custody != repayment.CustodyFee {
		t.Errorf("custody fee posted = %.2f, want %.2f", custody, repayment.CustodyFee)
	}
	fee, _ := sumLegs(legs, AccPrivateFinancingManagementFee)
	if fee != repayment.FirmShare {
		t.Errorf("management fee = %.2f, want the manager's share %.2f", fee, repayment.FirmShare)
	}
	// The invariant that matters: income less every claim against it leaves
	// precisely the client's share.
	if left := round2(income - custody - fee); left != repayment.ClientShare {
		t.Errorf("income less custody and fee leaves %.2f, want the client's share %.2f",
			left, repayment.ClientShare)
	}
}

// The rename is not cosmetic: an order is tagged with its class's name at
// capture, and the posting engine routes on that name. Both the new name and
// the one orders already on the book carry must resolve to the facility's
// own accounts — never to Suspense, which is where an unrecognised class
// lands.
func TestFacilityClassResolvesUnderBothNames(t *testing.T) {
	for _, name := range []string{"Private Credit", "Private Financing", "Murabaha", "private credit"} {
		if !isPrivateFinancingClass(name) {
			t.Errorf("%q is not recognised as a facility", name)
		}
		if got := investmentAccount(name); got != AccPrivateFinancing {
			t.Errorf("%q capitalises to %s, want %s", name, got, AccPrivateFinancing)
		}
		if got := investmentIncomeAccount(name); got != AccPrivateFinancingIncome {
			t.Errorf("%q earns into %s, want %s", name, got, AccPrivateFinancingIncome)
		}
		if got := managementFeeAccount(name); got != AccPrivateFinancingManagementFee {
			t.Errorf("%q charges its fee to %s, want %s", name, got, AccPrivateFinancingManagementFee)
		}
	}
}

// A facility with no repayment count captured has no schedule to run, and
// must say so rather than quietly producing an empty one that reads as
// "nothing owed".
func TestFacilityWithNoRepaymentCountHasNoSchedule(t *testing.T) {
	terms := privateFinancingTermsFor(models.OrderDetails{}, nil)
	if terms.Repayments != 0 {
		t.Fatalf("no repayments captured should read as 0, got %d", terms.Repayments)
	}
	if got := buildFacilityRepayments(1_200_000, 9, day("2026-01-31"), day("2026-12-31"), terms); len(got) != 0 {
		t.Errorf("built %d repayments from a facility with no count", len(got))
	}
}
