package services

import (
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
	})
}

func exampleFacility(t *testing.T) []PrivateFinancingRepayment {
	t.Helper()
	return buildFacilityRepayments(1_200_000, 9, day("2026-01-31"), day("2026-12-31"), exampleFacilityTerms())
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

// Profit falls as the balance does — that is what a reducing-balance
// facility means, and it is the one convention the reporting workbook is not
// consistent about, so it is pinned deliberately.
func TestFacilityProfitFallsWithTheOutstandingBalance(t *testing.T) {
	repayments := exampleFacility(t)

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

	// The fee falls with the profit it is charged on, since the profit falls
	// with the balance.
	last := exampleFacility(t)[11]
	if last.CustodyFee >= first.CustodyFee {
		t.Errorf("final custody fee %.2f should be below the first %.2f",
			last.CustodyFee, first.CustodyFee)
	}

	// A facility may carry its own fee.
	own := privateFinancingTermsFor(models.OrderDetails{
		detailRepayments:    "12",
		detailCustodyFeePct: "2.5",
	})
	if own.CustodyFeePct != 2.5 || !own.Overridden {
		t.Errorf("captured custody fee = %.2f%% (overridden %v), want 2.5%% overridden",
			own.CustodyFeePct, own.Overridden)
	}
}

// Semi-monthly repayments fall twice a month, on the 15th and the month's
// last day — a cadence that cannot be expressed in whole months at all, and
// which must not drift off the calendar the way a fixed fifteen-day step
// would.
func TestFacilitySemiMonthlyFallsOnTheFifteenthAndMonthEnd(t *testing.T) {
	terms := privateFinancingTermsFor(models.OrderDetails{
		detailRepayments:         "6",
		detailRepaymentFrequency: "Semi-Monthly",
	})
	if terms.PeriodsPerYear != 24 {
		t.Fatalf("semi-monthly = %d periods a year, want 24", terms.PeriodsPerYear)
	}

	// Starting on the 15th: 15th, month-end, 15th, month-end, …
	fromMid := buildFacilityRepayments(1_200_000, 9, day("2026-01-15"), day("2026-12-31"), terms)
	wantMid := []string{
		"2026-01-15", "2026-01-31", "2026-02-15", "2026-02-28", "2026-03-15", "2026-03-31",
	}
	for i, due := range wantMid {
		if fromMid[i].DueDate != due {
			t.Errorf("from the 15th, repayment %d falls %s, want %s", i+1, fromMid[i].DueDate, due)
		}
	}

	// Starting after the 15th snaps onto the month-end rail instead.
	fromEnd := buildFacilityRepayments(1_200_000, 9, day("2026-01-31"), day("2026-12-31"), terms)
	wantEnd := []string{
		"2026-01-31", "2026-02-15", "2026-02-28", "2026-03-15", "2026-03-31", "2026-04-15",
	}
	for i, due := range wantEnd {
		if fromEnd[i].DueDate != due {
			t.Errorf("from month-end, repayment %d falls %s, want %s", i+1, fromEnd[i].DueDate, due)
		}
	}

	// Half a month's profit, not a whole one: 1,200,000 × 9% ÷ 24.
	if got := fromMid[0].Profit; got != 4500 {
		t.Errorf("semi-monthly profit = %.2f, want 4500.00 (half a monthly period)", got)
	}
}

// The split is the facility's own to state, and is what the schedule divides
// on — the whole point of making it modifiable.
func TestFacilitySplitIsOverriddenPerFacility(t *testing.T) {
	terms := privateFinancingTermsFor(models.OrderDetails{
		detailRepayments:     "12",
		detailClientSharePct: "45",
	})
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
		})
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
	})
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
	})
	repayments := buildFacilityRepayments(1_200_000, 9, day("2026-03-31"), day("2027-03-31"), terms)

	want := []string{"2026-03-31", "2026-06-30", "2026-09-30", "2026-12-31"}
	for i, due := range want {
		if repayments[i].DueDate != due {
			t.Errorf("repayment %d falls %s, want %s", i+1, repayments[i].DueDate, due)
		}
	}

	// February is the sharpest case: a 31st clamps to the 28th, or the 29th
	// in a leap year, and never to 1 March.
	monthly := privateFinancingTermsFor(models.OrderDetails{detailRepayments: "3"})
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
// to arrive in the shape that path reads: no withholding and no VAT or
// excise, which a facility does not carry, but a custody fee, which it does.
func TestFacilityAccruesWithCustodyFeeButNoTax(t *testing.T) {
	repayment := exampleFacility(t)[0]
	figures := repayment.figuresFor()

	if figures.GrossProfit != repayment.Profit || figures.AmountReceivable != repayment.Profit {
		t.Errorf("gross %.2f / receivable %.2f, want both at the profit %.2f",
			figures.GrossProfit, figures.AmountReceivable, repayment.Profit)
	}
	if figures.WithholdingTax != 0 || figures.FinalWithholdingTax != 0 ||
		figures.VAT != 0 || figures.ExciseDuty != 0 {
		t.Error("a facility carries no withholding, VAT or excise duty")
	}
	if figures.CustodyFee != repayment.CustodyFee {
		t.Errorf("custody fee carried = %.2f, want %.2f", figures.CustodyFee, repayment.CustodyFee)
	}

	legs := accrualLegsFor(privateCreditAssetClass, figures, "AEL 3", repayment.Period)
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
	terms := privateFinancingTermsFor(models.OrderDetails{})
	if terms.Repayments != 0 {
		t.Fatalf("no repayments captured should read as 0, got %d", terms.Repayments)
	}
	if got := buildFacilityRepayments(1_200_000, 9, day("2026-01-31"), day("2026-12-31"), terms); len(got) != 0 {
		t.Errorf("built %d repayments from a facility with no count", len(got))
	}
}
