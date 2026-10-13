package services

import (
	"testing"
	"time"

	"fundmanagementbackend/internal/models"
)

func TestSukukBreakdownHandWorked(t *testing.T) {
	trade := "2026-04-01"
	order := models.Order{
		Amount:        1000000,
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
	b := computeSukukBreakdown(order)
	t.Logf("%+v", b)

	check := func(name string, got, want float64) {
		if got != want {
			t.Errorf("%s = %v, want %v", name, got, want)
		}
	}
	check("DaysAccrued", float64(b.DaysAccrued), 90)
	check("AccruedProfit", b.AccruedProfit, 25000)
	check("CleanValue", b.CleanValue, 980000)
	check("DirtyAmount", b.DirtyAmount, 1005000)
	check("CleanPricePct", b.CleanPricePct, 98)
	check("DirtyPricePct", b.DirtyPricePct, 100.5)
	check("FullCouponReceivable", b.FullCouponReceivable, 50000)
	check("OwnProfitFirstPeriod", b.OwnProfitFirstPeriod, 25000)
	check("SteadyStateMonthly", round2(8333.333333), b.SteadyStateMonthly)
	check("AnnualCouponIncome", b.AnnualCouponIncome, 100000)
	if b.NextCouponDate != "2026-07-01" {
		t.Errorf("NextCouponDate = %v, want 2026-07-01", b.NextCouponDate)
	}
	if len(b.Warnings) != 0 {
		t.Errorf("unexpected warnings: %v", b.Warnings)
	}
}

// 30/360 and dirty-quoted paper, to check the other branch and day-count.
func TestSukukBreakdownDirtyAnd30360(t *testing.T) {
	trade := "2026-04-01"
	order := models.Order{
		Amount:        1000000,
		Currency:      "USD",
		PriceRate:     10,
		PlacementDate: &trade,
		Details: models.OrderDetails{
			"pricing_basis":     "Dirty Price",
			"price_pct_nominal": "100.5",
			"coupon_frequency":  "Semi-annual",
			"day_count_basis":   "30/360",
			"last_coupon_date":  "2026-01-01",
		},
	}
	b := computeSukukBreakdown(order)
	t.Logf("%+v", b)
	if b.DaysAccrued != 90 {
		t.Errorf("DaysAccrued (30/360) = %v, want 90", b.DaysAccrued)
	}
	if b.AccruedProfit != 25000 {
		t.Errorf("AccruedProfit = %v, want 25000", b.AccruedProfit)
	}
	if b.DirtyAmount != 1005000 {
		t.Errorf("DirtyAmount = %v, want 1005000", b.DirtyAmount)
	}
	if b.CleanValue != 980000 {
		t.Errorf("CleanValue (derived) = %v, want 980000", b.CleanValue)
	}
}

// A sukuk's coupon rate field is the one the capture form actually asks
// for (see order_capture.go) and now, like a deposit or a facility, feeds
// the investment-accounting accrual — it is not a price, and the accrual
// must not read it as one.
func TestSukukOrderAccruesOnItsCouponRate(t *testing.T) {
	if !rateBearing("Sukuk") {
		t.Fatal("Sukuk must be rate-bearing: its shared rate field is a coupon rate, not a price")
	}

	tradeDate := time.Now().AddDate(0, 0, -365)
	order := models.Order{
		AssetClass: "Sukuk",
		Amount:     1000000,
		PriceRate:  10, // coupon rate %, captured as the shared rate field
		Status:     OrderApproved,
		CreatedAt:  tradeDate,
	}
	accrued, basis := accrueProfit(order)
	// One full year at 10% on 1,000,000 — the coupon rate was read and used.
	if accrued != 100000 {
		t.Errorf("accrued = %v, want 100000 (coupon rate was not applied); basis: %s", accrued, basis)
	}
}

// attachSukukCounterpartPrice must store whichever price was NOT entered —
// clean quoted in, dirty stored, and the other way round — using the same
// hand-worked figures as the breakdown tests above (90 days, 10% coupon,
// clean 98 / dirty 100.5).
func TestAttachSukukCounterpartPrice(t *testing.T) {
	trade := "2026-04-01"

	cleanQuoted := models.Order{
		AssetClass:    "Sukuk",
		Amount:        1000000,
		PriceRate:     10,
		PlacementDate: &trade,
		Details: models.OrderDetails{
			"pricing_basis":     "Clean Price",
			"price_pct_nominal": "98",
			"day_count_basis":   "Actual/360",
			"last_coupon_date":  "2026-01-01",
		},
	}
	attachSukukCounterpartPrice(&cleanQuoted)
	if got := cleanQuoted.Details["counterpart_price_pct"]; got != "100.500" {
		t.Errorf("clean-quoted counterpart = %q, want \"100.500\" (the dirty price)", got)
	}

	dirtyQuoted := models.Order{
		AssetClass:    "Sukuk",
		Amount:        1000000,
		PriceRate:     10,
		PlacementDate: &trade,
		Details: models.OrderDetails{
			"pricing_basis":     "Dirty Price",
			"price_pct_nominal": "100.5",
			"day_count_basis":   "Actual/360",
			"last_coupon_date":  "2026-01-01",
		},
	}
	attachSukukCounterpartPrice(&dirtyQuoted)
	if got := dirtyQuoted.Details["counterpart_price_pct"]; got != "98.000" {
		t.Errorf("dirty-quoted counterpart = %q, want \"98.000\" (the clean price)", got)
	}

	// Missing the dates it needs to derive accrued profit from: no
	// counterpart is invented, rather than one silently computed with the
	// accrual read as zero.
	incomplete := models.Order{
		AssetClass: "Sukuk",
		Amount:     1000000,
		PriceRate:  10,
		Details: models.OrderDetails{
			"pricing_basis":     "Clean Price",
			"price_pct_nominal": "98",
		},
	}
	attachSukukCounterpartPrice(&incomplete)
	if _, set := incomplete.Details["counterpart_price_pct"]; set {
		t.Error("counterpart price must not be set without a trade date and a last coupon date")
	}

	// A non-sukuk order is untouched even if it happens to carry a
	// same-named detail key.
	other := models.Order{
		AssetClass: "Fixed Deposit",
		Amount:     1000000,
		PriceRate:  10,
		Details:    models.OrderDetails{"price_pct_nominal": "98"},
	}
	attachSukukCounterpartPrice(&other)
	if _, set := other.Details["counterpart_price_pct"]; set {
		t.Error("a non-sukuk order must never gain a counterpart price")
	}
}

// A real dirty-quoted trade (Egypt Taskeek, XS3195897320), checked against
// an independent reference computed by hand and cross-checked against the
// prototype: 500,000 face at a 6.375% coupon, 104.276 dirty entered,
// Actual/360 from the 7 Apr 2026 coupon to the 22 Aug 2026 trade date. The
// reference reads 137 days accrued, 12,130.21 accrued profit, a clean price
// of 101.85, a 509,249.79 clean value, a 15,937.50 full coupon and a
// 31,875.00 annual coupon income — every one of those is asserted here.
func TestSukukBreakdownAgainstIndependentReference(t *testing.T) {
	trade := "2026-08-22"
	order := models.Order{
		AssetClass:    "Sukuk",
		Amount:        500000,
		Currency:      "USD",
		PriceRate:     6.375,
		PlacementDate: &trade,
		Details: models.OrderDetails{
			"pricing_basis":     "Dirty Price",
			"price_pct_nominal": "104.276",
			"coupon_frequency":  "Semi-annual",
			"day_count_basis":   "Actual/360",
			"last_coupon_date":  "2026-04-07",
		},
	}
	b := computeSukukBreakdown(order)

	check := func(name string, got, want float64) {
		if got != want {
			t.Errorf("%s = %v, want %v", name, got, want)
		}
	}
	check("DaysAccrued", float64(b.DaysAccrued), 137)
	check("AccruedProfit", b.AccruedProfit, 12130.21)
	check("CleanPricePct", b.CleanPricePct, 101.85)
	check("CleanValue", b.CleanValue, 509249.79)
	check("DirtyAmount", b.DirtyAmount, 521380)
	check("DirtyPricePct", b.DirtyPricePct, 104.276)
	check("FullCouponReceivable", b.FullCouponReceivable, 15937.5)
	check("AccruedRecovery", b.AccruedRecovery, 12130.21)
	check("OwnProfitFirstPeriod", b.OwnProfitFirstPeriod, 3807.29)
	check("SteadyStateMonthly", b.SteadyStateMonthly, 2656.25)
	check("AnnualCouponIncome", b.AnnualCouponIncome, 31875)
	if len(b.Warnings) != 0 {
		t.Errorf("unexpected warnings: %v", b.Warnings)
	}

	// The order itself must carry the clean price as its counterpart, so a
	// report reads it straight off the record.
	attachSukukCounterpartPrice(&order)
	if got := order.Details["counterpart_price_pct"]; got != "101.850" {
		t.Errorf("stored counterpart_price_pct = %q, want \"101.850\"", got)
	}
}

// The spec's own worked example, entered the way the spec states it —
// clean 101.85, with NO last coupon date given, so the whole coupon
// calendar has to come backwards off the 7-Apr-2029 maturity: last
// 7-Apr-2026, next 7-Oct-2026, 137 days accrued.
func TestSukukSpecWorkedExampleFromMaturity(t *testing.T) {
	trade := "2026-08-22"
	maturity := "2029-04-07"
	order := models.Order{
		AssetClass:    "Sukuk",
		Amount:        500000,
		Currency:      "USD",
		PriceRate:     6.375,
		PlacementDate: &trade,
		MaturityDate:  &maturity,
		Details: models.OrderDetails{
			"pricing_basis":     "Clean Price",
			"price_pct_nominal": "101.85",
			"coupon_frequency":  "Semi-annual",
			"day_count_basis":   "Actual/360",
		},
	}
	b := computeSukukBreakdown(order)

	if b.LastCouponDate != "2026-04-07" {
		t.Errorf("last coupon = %q, want 2026-04-07 (derived from maturity)", b.LastCouponDate)
	}
	if b.NextCouponDate != "2026-10-07" {
		t.Errorf("next coupon = %q, want 2026-10-07 (derived from maturity)", b.NextCouponDate)
	}

	check := func(name string, got, want float64) {
		if got != want {
			t.Errorf("%s = %v, want %v", name, got, want)
		}
	}
	check("DaysAccrued", float64(b.DaysAccrued), 137)
	check("AccruedProfit", b.AccruedProfit, 12130.21)
	check("CleanValue", b.CleanValue, 509250)
	check("DirtyAmount", b.DirtyAmount, 521380.21)
	check("CleanPricePct", b.CleanPricePct, 101.85)
	check("DirtyPricePct", b.DirtyPricePct, 104.276)
	check("PremiumDiscount", b.PremiumDiscount, 9250)
	check("FullCouponReceivable", b.FullCouponReceivable, 15937.5)
	check("OwnProfitFirstPeriod", b.OwnProfitFirstPeriod, 3807.29)
	check("SteadyStateMonthly", b.SteadyStateMonthly, 2656.25)
	check("AnnualCouponIncome", b.AnnualCouponIncome, 31875)
	check("CurrentYieldPct", b.CurrentYieldPct, 6.2592)

	check("YieldToMaturityPct", b.YieldToMaturityPct, 5.5878)
}

// A trade falling exactly on a coupon date takes that date as its last and
// accrues nothing; par paper bought then must yield its own coupon rate.
func TestSukukParOnCouponDateYieldsCouponRate(t *testing.T) {
	trade := "2027-04-07"
	maturity := "2029-04-07"
	order := models.Order{
		AssetClass:    "Sukuk",
		Amount:        500000,
		Currency:      "USD",
		PriceRate:     6.375,
		PlacementDate: &trade,
		MaturityDate:  &maturity,
		Details: models.OrderDetails{
			"pricing_basis":     "Clean Price",
			"price_pct_nominal": "100",
			"coupon_frequency":  "Semi-annual",
			"day_count_basis":   "Actual/360",
		},
	}
	b := computeSukukBreakdown(order)
	if b.DaysAccrued != 0 || b.AccruedProfit != 0 {
		t.Errorf("on a coupon date nothing is accrued: days=%v accrued=%v", b.DaysAccrued, b.AccruedProfit)
	}
	if diff := b.YieldToMaturityPct - 6.375; diff > 0.01 || diff < -0.01 {
		t.Errorf("par on a coupon date must yield the coupon rate, got %v", b.YieldToMaturityPct)
	}
}

// orderSettlementAmount is what every AUM, cash-balance and allocation
// figure in the book is actually built from (see fetchApprovedOrderAmounts)
// — it must read the dirty settlement amount for a sukuk, not the face
// value on the ticket, or those figures understate what a sukuk bought
// above par, or carrying accrued profit, actually cost.
func TestOrderSettlementAmount(t *testing.T) {
	trade := "2026-08-22"
	sukuk := models.Order{
		AssetClass:    "Sukuk",
		Amount:        500000, // face value
		PriceRate:     6.375,
		PlacementDate: &trade,
		Details: models.OrderDetails{
			"pricing_basis":     "Dirty Price",
			"price_pct_nominal": "104.276",
			"day_count_basis":   "Actual/360",
			"last_coupon_date":  "2026-04-07",
		},
	}
	// The real reference's settlement amount (521,380) is 4.28% more than
	// its 500,000 face value — exactly the gap a face-value-only figure
	// would miss.
	if got := orderSettlementAmount(sukuk); got != 521380 {
		t.Errorf("sukuk settlement amount = %v, want 521380 (the dirty amount, not the 500000 face value)", got)
	}

	// A sukuk ticket still missing what the bridge needs (no trade date,
	// here) falls back to its face value rather than reporting nothing.
	incomplete := models.Order{
		AssetClass: "Sukuk",
		Amount:     500000,
		PriceRate:  6.375,
		Details: models.OrderDetails{
			"pricing_basis":     "Dirty Price",
			"price_pct_nominal": "104.276",
		},
	}
	if got := orderSettlementAmount(incomplete); got != 500000 {
		t.Errorf("incomplete sukuk settlement amount = %v, want 500000 (falls back to face value)", got)
	}

	// Every other class states its own cash amount in Amount already —
	// untouched.
	fd := models.Order{AssetClass: "Fixed Deposit", Amount: 1000000}
	if got := orderSettlementAmount(fd); got != 1000000 {
		t.Errorf("non-sukuk settlement amount = %v, want 1000000 (Amount, unchanged)", got)
	}
}
