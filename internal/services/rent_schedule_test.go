package services

import (
	"testing"

	"fundmanagementbackend/internal/models"
)

// A lease's rent schedule is what a tenant is actually invoiced and what a
// client is actually paid, so it is pinned here against the reporting
// workbook's own lease: Ulesson Education, 10,172 sqft at $1.10 a foot a
// month for rent and parking plus $0.20 service charge, billed quarterly in
// advance from January 2026 for five years, escalating 5% a year, with the
// client on 30% of rent until the split was renegotiated to 80% from August
// 2026.

func ulessonTerms() RentScheduleTerms {
	return rentScheduleTermsFor(models.Lease{
		AreaSqft:           10172,
		RentRatePerSqft:    1.10,
		ServiceRatePerSqft: 0.20,
		RateBasis:          models.RateBasisMonthly,
		EscalationPct:      5,
		ClientSharePct:     30,
		ShareChanges:       "2026-08=80",
	})
}

// January 2026 as a month index, which is what the builder counts in.
func month(period string) int {
	index, ok := monthIndex(period)
	if !ok {
		panic("bad month " + period)
	}
	return index
}

func TestRentInvoiceIsAreaByRateByThreeMonths(t *testing.T) {
	terms := ulessonTerms()
	if terms.MonthsPerInvoice != 3 {
		t.Fatalf("a monthly rate bills %d months a quarter, want 3", terms.MonthsPerInvoice)
	}

	invoices, _ := buildRentSchedule(month("2026-01"), 20, month("2026-01"), terms)
	if len(invoices) != 20 {
		t.Fatalf("five years = %d quarterly invoices, want 20", len(invoices))
	}

	// 10,172 × 1.10 × 3 = 33,567.60 rent; × 0.20 × 3 = 6,103.20 service.
	first := invoices[0]
	if first.Rent != 33_567.60 {
		t.Errorf("first quarter's rent = %.2f, want 33567.60", first.Rent)
	}
	if first.ServiceCharge != 6_103.20 {
		t.Errorf("first quarter's service charge = %.2f, want 6103.20", first.ServiceCharge)
	}
	if first.Net != 39_670.80 {
		t.Errorf("first net invoice = %.2f, want 39670.80", first.Net)
	}
	if first.Label != "Jan 2026 – Mar 2026" {
		t.Errorf("first invoice covers %q, want \"Jan 2026 – Mar 2026\"", first.Label)
	}
}

// The rent escalates on each lease anniversary — every fourth quarterly
// invoice — and the service charge only where the lease says so.
func TestRentEscalatesOnEachAnniversary(t *testing.T) {
	terms := ulessonTerms()
	invoices, _ := buildRentSchedule(month("2026-01"), 20, month("2026-01"), terms)

	// Year one holds its rate; year two is 5% up.
	for i := 0; i < 4; i++ {
		if invoices[i].Rent != 33_567.60 {
			t.Errorf("invoice %d in year one bills %.2f, want 33567.60", i+1, invoices[i].Rent)
		}
	}
	if got := invoices[4].Rent; got != round2(33_567.60*1.05) {
		t.Errorf("first invoice of year two = %.2f, want %.2f", got, round2(33_567.60*1.05))
	}
	// The service charge did not move: this lease escalates rent only.
	if invoices[4].ServiceCharge != 6_103.20 {
		t.Errorf("service charge escalated to %.2f, want it held at 6103.20",
			invoices[4].ServiceCharge)
	}

	// A lease that does escalate it moves both together.
	both := ulessonTerms()
	both.EscalateService = true
	escalated, _ := buildRentSchedule(month("2026-01"), 8, month("2026-01"), both)
	if got := escalated[4].ServiceCharge; got != round2(6_103.20*1.05) {
		t.Errorf("escalating lease's service charge = %.2f, want %.2f", got, round2(6_103.20*1.05))
	}
}

// Only the rent is shared. The service charge reimburses a cost and is kept
// whole, so it never reaches the client's share.
func TestServiceChargeIsBilledButNeverShared(t *testing.T) {
	invoices, _ := buildRentSchedule(month("2026-01"), 4, month("2026-01"), ulessonTerms())

	for _, invoice := range invoices {
		if got := round2(invoice.ClientShare + invoice.FirmShare); got != invoice.Rent {
			t.Errorf("invoice %d: shares add to %.2f, want the rent %.2f — the service charge must stay out",
				invoice.Number, got, invoice.Rent)
		}
	}
	// 30% of the first quarter's rent, not of its net invoice.
	if got := invoices[0].ClientShare; got != round2(33_567.60*0.30) {
		t.Errorf("client share = %.2f, want %.2f (30%% of rent)", got, round2(33_567.60*0.30))
	}
}

// A renegotiation bites at a month boundary, and a quarter billed in advance
// can straddle one — so the invoice carries both percentages and the money
// is still divided correctly.
func TestShareChangeSplitsTheInvoiceItStraddles(t *testing.T) {
	invoices, months := buildRentSchedule(month("2026-01"), 8, month("2026-01"), ulessonTerms())

	// Jul–Sep 2026 is the quarter the August change lands in.
	straddling := invoices[2]
	if straddling.Label != "Jul 2026 – Sep 2026" {
		t.Fatalf("fixture: invoice 3 covers %q, want Jul 2026 – Sep 2026", straddling.Label)
	}
	if len(straddling.ClientSharePcts) != 2 {
		t.Errorf("the straddling invoice was divided on %v, want two percentages",
			straddling.ClientSharePcts)
	}

	// July on 30%, August and September on 80%.
	want := map[string]float64{"2026-07": 30, "2026-08": 80, "2026-09": 80, "2026-06": 30}
	for _, entry := range months {
		if expected, checked := want[entry.Period]; checked && entry.ClientSharePct != expected {
			t.Errorf("%s divided on %.0f%%, want %.0f%%", entry.Period, entry.ClientSharePct, expected)
		}
	}

	// The three months still add to the invoice exactly.
	var rent, service float64
	for _, entry := range straddling.Months {
		rent = round2(rent + entry.Rent)
		service = round2(service + entry.ServiceCharge)
	}
	if rent != straddling.Rent || service != straddling.ServiceCharge {
		t.Errorf("months add to %.2f rent / %.2f service, want %.2f / %.2f",
			rent, service, straddling.Rent, straddling.ServiceCharge)
	}
}

// A captured rate change overrides the escalated rate from the first invoice
// dated on or after the month it names.
func TestRateChangeOverridesTheEscalatedRate(t *testing.T) {
	terms := ulessonTerms()
	terms.RateChanges = parseRateChanges("2026-07=1.25")

	invoices, _ := buildRentSchedule(month("2026-01"), 8, month("2026-01"), terms)
	if got := invoices[1].RatePerSqft; got != 1.10 {
		t.Errorf("the quarter before the change was struck at %.4f, want 1.10", got)
	}
	if got := invoices[2].RatePerSqft; got != 1.25 {
		t.Errorf("the quarter from July was struck at %.4f, want 1.25", got)
	}
	if got := invoices[2].Rent; got != round2(10172*1.25*3) {
		t.Errorf("rent after the change = %.2f, want %.2f", got, round2(10172*1.25*3))
	}

	// Nonsense clauses are dropped rather than guessed at.
	for _, raw := range []string{"1.25", "nonsense=1.25", "2026-07=-1", "2026-13=1.25"} {
		if got := parseRateChanges(raw); len(got) != 0 {
			t.Errorf("rate change %q was read as %+v, want it dropped", raw, got)
		}
	}
}

// A rate quoted per quarter is normalised to a monthly figure (divided by
// three) before the schedule runs, so it bills the same money as the same
// rate quoted monthly — the billing frequency, not the rate basis, decides
// how many months land on one bill.
func TestQuarterlyRateBillsAsStated(t *testing.T) {
	terms := rentScheduleTermsFor(models.Lease{
		AreaSqft: 10172, RentRatePerSqft: 3.30, ServiceRatePerSqft: 0.60,
		RateBasis: models.RateBasisQuarterly, ClientSharePct: 30,
	})
	if got := round2(terms.MonthlyRentRate); got != 1.10 {
		t.Fatalf("a quarterly rate of 3.30 normalises to %.2f a month, want 1.10", got)
	}

	invoices, _ := buildRentSchedule(month("2026-01"), 4, month("2026-01"), terms)
	// The same money as the monthly fixture, quoted the other way.
	if got := invoices[0].Rent; got != 33_567.60 {
		t.Errorf("quarterly-quoted rent = %.2f, want 33567.60", got)
	}
}

// A rate quoted per year is divided by 12 before the schedule runs.
func TestAnnualRateDividesByTwelve(t *testing.T) {
	terms := rentScheduleTermsFor(models.Lease{
		AreaSqft: 10172, RentRatePerSqft: 13.20, ServiceRatePerSqft: 2.40,
		RateBasis: models.RateBasisAnnual, ClientSharePct: 30,
	})
	if got := round2(terms.MonthlyRentRate); got != 1.10 {
		t.Fatalf("13.20 a year normalises to %.2f a month, want 1.10", got)
	}

	invoices, _ := buildRentSchedule(month("2026-01"), 4, month("2026-01"), terms)
	if got := invoices[0].Rent; got != 33_567.60 {
		t.Errorf("annual-quoted rent = %.2f, want 33567.60", got)
	}
}

// Billing frequency — not the rate basis — decides how many months land on
// one bill, and where each lease anniversary falls.
func TestBillingFrequencyDecidesTheBillSize(t *testing.T) {
	terms := rentScheduleTermsFor(models.Lease{
		AreaSqft: 10172, RentRatePerSqft: 1.10, ServiceRatePerSqft: 0.20,
		RateBasis: models.RateBasisMonthly, ClientSharePct: 30, Frequency: models.RentMonthly,
	})
	if terms.MonthsPerInvoice != 1 || terms.InvoicesPerYear != 12 {
		t.Fatalf("a monthly lease bills %d month(s) a bill, %d bills a year, want 1 and 12",
			terms.MonthsPerInvoice, terms.InvoicesPerYear)
	}

	invoices, _ := buildRentSchedule(month("2026-01"), 12, month("2026-01"), terms)
	if len(invoices) != 12 {
		t.Fatalf("a year of monthly billing = %d invoices, want 12", len(invoices))
	}
	// 10,172 × 1.10 × 1 month = 11,189.20 a bill, held for the year.
	if got := invoices[0].Rent; got != 11_189.20 {
		t.Errorf("first monthly bill's rent = %.2f, want 11189.20", got)
	}
	// Escalation lands on the 13th bill (the first of lease year two), not
	// the fourth.
	if got := invoices[11].Rent; got != 11_189.20 {
		t.Errorf("12th bill's rent = %.2f, want it unescalated at 11189.20", got)
	}
}

// Sales tax is charged on the untaxed amount, matching the sample bill.
func TestSalesTaxIsChargedOnTheUntaxedAmount(t *testing.T) {
	invoices, _ := buildRentSchedule(month("2026-01"), 1, month("2026-01"), ulessonTerms())
	first := invoices[0]
	if first.SalesTax != 6_347.33 {
		t.Errorf("sales tax = %.2f, want 6347.33", first.SalesTax)
	}
	if first.Total != 46_018.13 {
		t.Errorf("total = %.2f, want 46018.13", first.Total)
	}
}

// A lease with no area has nothing to schedule, rather than a table of
// zeroes.
func TestLeaseWithNoAreaHasNoSchedule(t *testing.T) {
	terms := rentScheduleTermsFor(models.Lease{RentRatePerSqft: 1.10})
	invoices, months := buildRentSchedule(month("2026-01"), 4, month("2026-01"), terms)
	if len(invoices) != 0 || len(months) != 0 {
		t.Errorf("a lease with no area produced %d invoices and %d months, want none",
			len(invoices), len(months))
	}
}

// The default split favours the firm, as it does on a facility, and a lease
// that states nothing still divides on it rather than on nothing.
func TestLeaseDefaultShareFavoursTheFirm(t *testing.T) {
	terms := rentScheduleTermsFor(models.Lease{AreaSqft: 100, RentRatePerSqft: 1})
	if terms.ClientSharePct != DefaultLeaseClientSharePct {
		t.Errorf("default client share = %.2f%%, want %.2f%%",
			terms.ClientSharePct, DefaultLeaseClientSharePct)
	}
	if terms.FirmSharePct <= terms.ClientSharePct {
		t.Errorf("the firm's %.2f%% should exceed the client's %.2f%%",
			terms.FirmSharePct, terms.ClientSharePct)
	}
}
