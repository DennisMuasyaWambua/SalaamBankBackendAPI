package services

import (
	"math"
	"testing"
)

// The guide (§6) asks that both return formulas be confirmed before they
// are built. Nobody can sign them off from inside the code, but the
// arithmetic can at least be made checkable: each test below is a worked
// example a reader can follow by hand, so confirming the convention is
// reading a number rather than reading the implementation.

func approx(t *testing.T, got, want, tolerance float64, label string) {
	t.Helper()
	if math.Abs(got-want) > tolerance {
		t.Errorf("%s = %.6f, want %.6f (±%.6f)", label, got, want, tolerance)
	}
}

// A deposit lands mid-window and the manager earns 10% either side of it.
// Chain-linked, that is 1.10 × 1.10 − 1 = 21%, whatever the deposit was —
// which is the whole point of a time-weighted return.
func TestTimeWeightedReturnChainLinksAcrossADeposit(t *testing.T) {
	points := []valuationPoint{
		{Date: "2026-01-01", Value: 1_000_000},
		// Grew 10% to 1,100,000, then took a 500,000 deposit at end of day.
		{Date: "2026-02-01", Value: 1_600_000},
		// Grew 10% again on the larger base.
		{Date: "2026-03-01", Value: 1_760_000},
	}
	flows := []flowPoint{{Date: "2026-02-01", Amount: 500_000}}

	legs, twr, ok := timeWeightedReturn(points, flows)
	if !ok {
		t.Fatal("the chain should have linked")
	}
	if len(legs) != 2 {
		t.Fatalf("got %d legs, want 2", len(legs))
	}
	approx(t, legs[0].ReturnPct, 10, 0.0001, "first leg")
	approx(t, legs[1].ReturnPct, 10, 0.0001, "second leg")
	approx(t, twr*100, 21, 0.0001, "chain-linked TWR")
}

// The guide's stated reason for requiring TWR: it "removes the effect of
// client deposits and withdrawals". So a mandate that earned the same
// sub-period returns must report the same TWR however much the client paid
// in — while the money-weighted return, which is the client's own
// experience, must differ.
// The two measures only part company when the return varies between
// sub-periods — with a flat rate throughout, how much the client paid in
// genuinely cannot change their experience. So this works the manager's
// good half and bad half: up 20%, then down 10%, which chain-links to 8%
// however the client funded it.
//
// The client's experience is another matter. One deposits a little before
// the bad half and still comes out ahead; the other deposits twice the
// mandate before it and ends up down on the money they put in. Same
// manager, same TWR, opposite outcomes — which is exactly why the guide
// asks for both numbers rather than either.
func TestTimeWeightedReturnIgnoresFlowSizeButMoneyWeightedDoesNot(t *testing.T) {
	small := []valuationPoint{
		{Date: "2026-01-01", Value: 1_000_000},
		// Up 20% to 1,200,000, then a 100,000 deposit at end of day.
		{Date: "2026-07-01", Value: 1_300_000},
		// Down 10%.
		{Date: "2026-12-31", Value: 1_170_000},
	}
	smallFlows := []flowPoint{{Date: "2026-07-01", Amount: 100_000}}

	large := []valuationPoint{
		{Date: "2026-01-01", Value: 1_000_000},
		// The same 20%, then a 2,000,000 deposit — twice the mandate again.
		{Date: "2026-07-01", Value: 3_200_000},
		// The same 10% fall, now on a far larger base.
		{Date: "2026-12-31", Value: 2_880_000},
	}
	largeFlows := []flowPoint{{Date: "2026-07-01", Amount: 2_000_000}}

	_, smallTWR, okSmall := timeWeightedReturn(small, smallFlows)
	_, largeTWR, okLarge := timeWeightedReturn(large, largeFlows)
	if !okSmall || !okLarge {
		t.Fatal("both chains should have linked")
	}
	// 1.20 × 0.90 − 1 = 8%, for both: the manager did the same job.
	approx(t, smallTWR*100, 8, 0.0001, "small-deposit TWR")
	approx(t, largeTWR*100, 8, 0.0001, "large-deposit TWR")

	smallMWR, okSmallMWR := moneyWeightedReturn(small, smallFlows)
	largeMWR, okLargeMWR := moneyWeightedReturn(large, largeFlows)
	if !okSmallMWR || !okLargeMWR {
		t.Fatal("both money-weighted solves should have converged")
	}
	// The small depositor put in 1,100,000 and finished on 1,170,000: ahead.
	if smallMWR <= 0 {
		t.Errorf("the small depositor should be ahead, got %.4f", smallMWR)
	}
	// The large depositor put in 3,000,000 and finished on 2,880,000: behind,
	// despite the manager's 8%.
	if largeMWR >= 0 {
		t.Errorf("the large depositor should be behind, got %.4f", largeMWR)
	}
}

// With no flows at all and exactly a year between the two valuations, the
// money-weighted return is just the growth: 1,000,000 to 1,100,000 is 10%.
func TestMoneyWeightedReturnOverAPlainYear(t *testing.T) {
	points := []valuationPoint{
		{Date: "2026-01-01", Value: 1_000_000},
		{Date: "2027-01-01", Value: 1_100_000},
	}

	mwr, ok := moneyWeightedReturn(points, nil)
	if !ok {
		t.Fatal("the solve should have converged")
	}
	approx(t, mwr*100, 10, 0.01, "money-weighted return")
}

// Whatever rate the solver lands on, it must actually be the root: the
// discounted flows have to come back to the closing value. Checking the
// property rather than a hardcoded figure, because the property is what
// makes the answer right.
func TestMoneyWeightedReturnSolvesToZeroNetPresentValue(t *testing.T) {
	points := []valuationPoint{
		{Date: "2026-01-01", Value: 1_000_000},
		{Date: "2026-12-31", Value: 2_200_000},
	}
	flows := []flowPoint{{Date: "2026-07-01", Amount: 1_000_000}}

	rate, ok := moneyWeightedReturn(points, flows)
	if !ok {
		t.Fatal("the solve should have converged")
	}

	// Rebuild the net present value by hand at the rate returned.
	years := 364.0 / performanceDayCount
	flowYears := 181.0 / performanceDayCount
	npv := -1_000_000.0 -
		1_000_000.0/math.Pow(1+rate, flowYears) +
		2_200_000.0/math.Pow(1+rate, years)
	approx(t, npv, 0, 1, "net present value at the solved rate")
}

// A mandate that lost money must report the loss, and must not have it
// rounded toward zero — which is what financial_risk.go's own round4 would
// have done. See roundReturn.
func TestReturnsRoundAwayFromZeroWhenNegative(t *testing.T) {
	approx(t, roundReturn(-1.23456), -1.2346, 1e-9, "negative rounding")
	approx(t, roundReturn(1.23456), 1.2346, 1e-9, "positive rounding")

	points := []valuationPoint{
		{Date: "2026-01-01", Value: 1_000_000},
		{Date: "2026-02-01", Value: 900_000},
	}
	_, twr, ok := timeWeightedReturn(points, nil)
	if !ok {
		t.Fatal("the chain should have linked")
	}
	approx(t, twr*100, -10, 0.0001, "a 10% loss")
}

// A leg that opens on nothing has no return to measure. The chain says so
// rather than quietly skipping the leg, because skipping it would make
// every figure after it wrong without saying anything.
func TestTimeWeightedReturnRefusesALegOpeningOnZero(t *testing.T) {
	points := []valuationPoint{
		{Date: "2026-01-01", Value: 0},
		{Date: "2026-02-01", Value: 500_000},
	}
	flows := []flowPoint{{Date: "2026-01-15", Amount: 500_000}}

	if _, _, ok := timeWeightedReturn(points, flows); ok {
		t.Error("a leg opening on zero should not report a return")
	}
}

// Annualising is refused on a window too short to carry it: a fortnight
// scaled to a year reads as a forecast, and it is not one.
func TestAnnualisingIsRefusedOnAShortWindow(t *testing.T) {
	if _, ok := annualise(0.02, "2026-01-01", "2026-01-10"); ok {
		t.Error("nine days should not annualise")
	}
	annual, ok := annualise(0.10, "2026-01-01", "2026-12-31")
	if !ok {
		t.Fatal("a year should annualise")
	}
	approx(t, annual*100, 10, 0.1, "a year's return annualised is itself")
}
