package services

// WE-6 and WE-7 of docs/PHASE_3_4_SPEC.md, in their pure parts: the two
// quotation modes, the FX restatement, the tiered fee rate and the inputs
// hash. Pure, so every figure here can be checked by hand against the
// worked example.

import (
	"testing"

	"fundmanagementbackend/internal/models"
	"fundmanagementbackend/internal/money"
)

// WE-6: SK-USD-02, nominal USD 250,000.00 at a clean price of 101.250 quoted
// as a percentage of par.
//
// The point of the case is that reading a percent-of-par price as a price per
// unit would value the holding at 25,312,500 instead of 253,125 — a hundred
// times over — and the error would look perfectly plausible on a screen.
func TestMarketValuePercentOfPar(t *testing.T) {
	nominal, err := money.NumericFromString("250000.00")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	price, err := money.NumericFromString("101.250")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}

	value, err := marketValueOf(nominal, price, models.QuotationPctPar)
	if err != nil {
		t.Fatalf("value: %v", err)
	}
	if got := value.StringFixed(money.PresentScale); got != "253125.00" {
		t.Errorf("percent of par = %s, want 253125.00", got)
	}

	// The same figures read as a price per unit, which is what the mode
	// exists to prevent.
	perUnit, err := marketValueOf(nominal, price, models.QuotationUnit)
	if err != nil {
		t.Fatalf("value: %v", err)
	}
	if got := perUnit.StringFixed(money.PresentScale); got != "25312500.00" {
		t.Errorf("per unit = %s, want 25312500.00 — the figure the mode guards against", got)
	}
}

// WE-6 continued: 253,125.00 at 129.4550 is 32,768,296.875, an exact tie at
// the third decimal. Half-to-even takes .88 because 8 is the even digit.
//
// The tie matters more than it looks. Half-up would take .88 here too, but
// over a book of holdings a series of half-up roundings drifts upwards, and a
// ledger that drifts is a ledger that stops balancing.
func TestFXRestatementRoundsHalfToEven(t *testing.T) {
	value, err := money.NumericFromString("253125.00")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	rate, err := money.NumericFromString("129.4550")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}

	// Unrounded, so the tie is visible before it is resolved.
	exact := value.Mul(rate)
	if got := exact.StringFixed(3); got != "32768296.875" {
		t.Fatalf("unrounded = %s, want 32768296.875", got)
	}
	if got := exact.Money().StringFixed(money.PresentScale); got != "32768296.88" {
		t.Errorf("base value = %s, want 32768296.88 — half to even", got)
	}

	// And the other way round, to show the rule is not simply "round up":
	// .865 goes to .86, because 6 is the even digit.
	tie, err := money.NumericFromString("32768296.865")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if got := tie.Money().StringFixed(money.PresentScale); got != "32768296.86" {
		t.Errorf("%s rounded = %s, want 32768296.86", tie.StringFixed(3), got)
	}
}

// WE-7's fee: 89,221,823.95 at 125 bps on ACT/365 is 3,055.54191609 for one
// day, which is 3,055.54 posted.
//
// Note the base: the NAV *before* the fee accrual. Charging a fee on a NAV
// already net of the fee would compound it against the client.
func TestDailyFeeAccrualToTheCent(t *testing.T) {
	base, err := money.NumericFromString("89221823.95")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	rate := money.NumericFromInt(125)

	annual, err := base.ProRate(rate, bpsDenominator)
	if err != nil {
		t.Fatalf("annual: %v", err)
	}
	// 1.25% of the base.
	if got := annual.StringFixed(money.PresentScale); got != "1115272.80" {
		t.Errorf("annual fee = %s, want 1115272.80", got)
	}

	fraction := YearFractionFor(DayCountACT365, day("2026-10-30"), day("2026-10-31"))
	if fraction.Days != 1 {
		t.Fatalf("one day should be one day, got %d", fraction.Days)
	}
	dayAmount, err := annual.ProRate(fraction.Numerator, fraction.Denominator)
	if err != nil {
		t.Fatalf("day: %v", err)
	}
	// The true value is 3,055.5419160958…, which the worked example writes as
	// 3,055.54191609… — at the calculation scale that rounds to ...610. The
	// cent is 3,055.54 either way, which is the figure that gets posted; the
	// eighth decimal is carried only so a month of them does not drift.
	if got := dayAmount.StringFixed(8); got != "3055.54191610" {
		t.Errorf("day's accrual = %s, want 3055.54191610", got)
	}
	// Nothing finer than eight decimals survives: ProRate divides at the
	// calculation scale, so the stored figure is 3,055.54191610 and the
	// four-billionths a day it gives up come to a thousandth of a cent over a
	// year. That is the trade the scale was chosen for.
	if got := dayAmount.Money().StringFixed(money.PresentScale); got != "3055.54" {
		t.Errorf("posted = %s, want 3055.54", got)
	}

	// And the cumulative discipline: opening 111,944.46 plus this day gives
	// the 115,000.00 closing payable in WE-7.
	opening, err := money.NumericFromString("111944.46")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	closing := opening.Add(dayAmount).Money()
	if got := closing.StringFixed(money.PresentScale); got != "115000.00" {
		t.Errorf("closing payable = %s, want 115000.00", got)
	}
	// The delta is what gets posted: the rounded cumulative less what has
	// already gone out, never a separately rounded daily figure.
	if got := closing.Sub(opening).StringFixed(money.PresentScale); got != "3055.54" {
		t.Errorf("delta = %s, want 3055.54", got)
	}
}

// Rounding each day and summing drifts; accruing cumulatively does not. The
// figures below are what the two methods actually give over a year on WE-7's
// base, and the gap is the reason the engine posts a delta.
func TestCumulativeAccrualDoesNotDrift(t *testing.T) {
	base, _ := money.NumericFromString("89221823.95")
	annual, err := base.ProRate(money.NumericFromInt(125), bpsDenominator)
	if err != nil {
		t.Fatalf("annual: %v", err)
	}
	oneDay, err := annual.ProRate(money.NumericFromInt(1), money.NumericFromInt(365))
	if err != nil {
		t.Fatalf("day: %v", err)
	}

	// The wrong way: round every day, then add.
	roundedDaily := money.Numeric{}
	for range 365 {
		roundedDaily = roundedDaily.Add(oneDay.Money())
	}

	// The right way: add exactly, round once.
	exact := money.Numeric{}
	for range 365 {
		exact = exact.Add(oneDay)
	}
	cumulative := exact.Money()

	// A year at this base is the annual fee to the cent.
	if got := cumulative.StringFixed(money.PresentScale); got != "1115272.80" {
		t.Errorf("cumulative year = %s, want the annual fee 1115272.80", got)
	}
	// Rounding daily loses seventy cents over the year on one portfolio.
	// Small, and it is a difference nobody can account for — which is what
	// makes it worth not having.
	drift := roundedDaily.Sub(cumulative).Abs()
	if drift.IsZero() {
		t.Error("the two methods should differ — that is the whole point of the delta")
	}
	if got := drift.StringFixed(money.PresentScale); got != "0.70" {
		t.Errorf("drift over a year = %s, want 0.70", got)
	}
}

// A tiered schedule charges the sum over the bands the base reaches, not the
// rate of the band it lands in. On 600 million against bands at 500 million
// the two readings differ by real money.
func TestTieredFeeBlendsTheBands(t *testing.T) {
	bound := func(value string) *money.Numeric {
		parsed, err := money.NumericFromString(value)
		if err != nil {
			t.Fatalf("parse %s: %v", value, err)
		}
		return &parsed
	}
	zero, _ := money.NumericFromString("0")
	fiveHundred, _ := money.NumericFromString("500000000")

	terms := &models.MandateFeeTerms{
		Tiers: []models.MandateFeeTier{
			{TierNo: 1, LowerBound: zero, UpperBound: bound("500000000"), RateBps: 125},
			{TierNo: 2, LowerBound: fiveHundred, RateBps: 75},
		},
	}

	// A base inside the first band is charged the first band's rate.
	inside, _ := money.NumericFromString("300000000")
	rate, err := rateForBase(terms, inside)
	if err != nil {
		t.Fatalf("rate: %v", err)
	}
	if got := rate.StringFixed(2); got != "125.00" {
		t.Errorf("wholly within the first band = %s bps, want 125.00", got)
	}

	// 600 million: 500m at 125 bps and 100m at 75 bps, which blends to
	// (500×125 + 100×75) ÷ 600 = 116.666… bps. Charging the whole 600m at
	// the second band's 75 bps would undercharge by 250,000 a year; charging
	// it all at 125 would overcharge by 500,000.
	across, _ := money.NumericFromString("600000000")
	rate, err = rateForBase(terms, across)
	if err != nil {
		t.Fatalf("rate: %v", err)
	}
	if got := rate.StringFixed(4); got != "116.6667" {
		t.Errorf("across both bands = %s bps, want 116.6667", got)
	}

	// The annual fee that blend gives, which is the figure to check: 6.25m
	// on the first band plus 750k on the second.
	annual, err := across.ProRate(rate, bpsDenominator)
	if err != nil {
		t.Fatalf("annual: %v", err)
	}
	if got := annual.Money().StringFixed(money.PresentScale); got != "7000000.00" {
		t.Errorf("annual tiered fee = %s, want 7000000.00", got)
	}
}

// The hash is over the inputs, never the results. A hash that included the
// computed market value would agree with itself whatever the arithmetic did,
// which is the one thing it must not do.
func TestInputsHashIsStableAndOrderIndependent(t *testing.T) {
	priceID := "price-1"
	lineA := models.PortfolioValuationLine{
		SecurityID: "sec-a", Quantity: mustNumeric("90000"),
		PriceID: &priceID, MarketPrice: mustNumeric("46.50"),
		Quotation: models.QuotationUnit, AccruedProfit: mustNumeric("0"),
		Currency: "KES", FXRate: money.NumericFromInt(1),
		MarketValue: mustNumeric("4185000.00"),
	}
	lineB := models.PortfolioValuationLine{
		SecurityID: "sec-b", Quantity: mustNumeric("250000"),
		PriceID: &priceID, MarketPrice: mustNumeric("101.250"),
		Quotation: models.QuotationPctPar, AccruedProfit: mustNumeric("530821.92"),
		Currency: "USD", FXRate: mustNumeric("129.4550"),
		MarketValue: mustNumeric("253125.00"),
	}

	forward := newInputHasher()
	forward.add(lineA)
	forward.add(lineB)

	backward := newInputHasher()
	backward.add(lineB)
	backward.add(lineA)

	if forward.sum() != backward.sum() {
		t.Error("the hash must not depend on the order the database returned rows in")
	}
	if len(forward.sum()) != 64 {
		t.Errorf("hash is %d characters, want 64", len(forward.sum()))
	}

	// A changed quantity changes the hash, which is how a re-run says
	// something underneath moved.
	moved := lineA
	moved.Quantity = mustNumeric("90001")
	changed := newInputHasher()
	changed.add(moved)
	changed.add(lineB)
	if changed.sum() == forward.sum() {
		t.Error("a changed quantity should change the hash")
	}

	// A changed *result* with the same inputs does not. The engine is
	// deterministic, so this can only happen if the arithmetic changed — and
	// that is what the engine version is for, not the hash.
	sameInputs := lineA
	sameInputs.MarketValue = mustNumeric("999999.99")
	unchanged := newInputHasher()
	unchanged.add(sameInputs)
	unchanged.add(lineB)
	if unchanged.sum() != forward.sum() {
		t.Error("the hash is over the inputs; a different computed value is not an input")
	}
}

// A clean price for anything that accrues, because the accrual is added
// separately from the ledger. Reading a dirty price and then adding accrued
// profit would count it twice.
func TestPriceTypeForDatedInstrument(t *testing.T) {
	frequency := 2
	first := "2026-01-15"
	sukuk := &models.Security{
		PriceQuotation: models.QuotationPctPar, DayCountConvention: DayCountACT365,
		DistributionFrequency: &frequency, FirstDistributionDate: &first,
	}
	if got := priceTypeFor(sukuk); got != models.PriceTypeClean {
		t.Errorf("a sukuk reads the %s price, want CLEAN", got)
	}

	equity := &models.Security{PriceQuotation: models.QuotationUnit}
	if got := priceTypeFor(equity); got != models.PriceTypeClose {
		t.Errorf("an equity reads the %s price, want CLOSE", got)
	}
}

// The invoice period is the calendar month, which is how the firm invoices.
func TestInvoicePeriodIsTheCalendarMonth(t *testing.T) {
	start, end := invoicePeriodFor(day("2026-10-31"))
	if start != "2026-10-01" || end != "2026-10-31" {
		t.Errorf("October = %s to %s, want 2026-10-01 to 2026-10-31", start, end)
	}

	// February, which is the month a period-end calculation gets wrong.
	start, end = invoicePeriodFor(day("2028-02-15"))
	if start != "2028-02-01" || end != "2028-02-29" {
		t.Errorf("leap February = %s to %s, want 2028-02-01 to 2028-02-29", start, end)
	}
}

func TestFeeTierValidation(t *testing.T) {
	// Bands that leave a gap would charge nothing on the base in the gap.
	_, err := buildFeeTiers("terms-1", []FeeTierInput{
		{LowerBound: "0", UpperBound: "500000000", RateBps: 125},
		{LowerBound: "600000000", RateBps: 75},
	})
	if err == nil {
		t.Error("a gap between tiers should be refused")
	}

	// Only the top band may be open-ended; an open band in the middle would
	// swallow everything above it.
	_, err = buildFeeTiers("terms-1", []FeeTierInput{
		{LowerBound: "0", RateBps: 125},
		{LowerBound: "500000000", RateBps: 75},
	})
	if err == nil {
		t.Error("an open-ended band below the top should be refused")
	}

	// Bands that meet exactly are fine.
	tiers, err := buildFeeTiers("terms-1", []FeeTierInput{
		{LowerBound: "0", UpperBound: "500000000", RateBps: 125},
		{LowerBound: "500000000", RateBps: 75},
	})
	if err != nil {
		t.Fatalf("meeting bands should be accepted: %v", err)
	}
	if len(tiers) != 2 || tiers[1].UpperBound != nil {
		t.Error("the top band should be open-ended")
	}
}
