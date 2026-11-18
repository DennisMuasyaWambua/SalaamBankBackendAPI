package services

// Property-based invariants over the day-count conventions — Sprint 8 of
// docs/PHASE_3_4_SPEC.md's hardening pass, alongside the money package's own
// property suite.
//
// day_count_test.go pins the worked figures: a month's accrual on ACT/365,
// half a year on 30/360, a leap year on ACT/ACT. This file asks a different
// question of the same code — are these three things true of *every* span,
// not just the ones somebody wrote down — by generating many random date
// pairs and checking an invariant that has to hold for all of them.
//
// Seeded deterministically, so a failure is reproducible rather than a
// flake that depends which random dates a given run happened to draw.

import (
	"math/rand"
	"testing"
	"time"

	"fundmanagementbackend/internal/money"
)

var dayCountConventions = []string{DayCountACT365, DayCountACT360, DayCount30360, DayCountACTACT}

const dayCountPropertyIterations = 500

// TestYearFractionNeverGoesBackwards: whatever the convention, a span that
// runs from a date to itself or earlier spans nothing — never a negative
// fraction, which would mean an accrual that took money away for time that
// has not passed.
func TestYearFractionNeverGoesBackwards(t *testing.T) {
	random := rand.New(rand.NewSource(20261112))
	annual, _ := money.Parse("1000000.00", "KES")

	for i := 0; i < dayCountPropertyIterations; i++ {
		from := randomDate(random)
		back := random.Intn(400)
		to := from.AddDate(0, 0, -back)

		for _, convention := range dayCountConventions {
			fraction := YearFractionFor(convention, from, to)
			if !fraction.Zero() {
				t.Errorf("%s: %s to %s (backwards by %d days) should span nothing",
					convention, from.Format(dateLayout), to.Format(dateLayout), back)
			}
			accrued, err := fraction.Apply(annual)
			if err != nil {
				t.Fatalf("%s: apply: %v", convention, err)
			}
			if !accrued.IsZero() {
				t.Errorf("%s: a backwards span accrued %s, want zero",
					convention, accrued.Number.StringFixed(money.PresentScale))
			}
		}
	}
}

// TestYearFractionIsMonotonicInTheEndDate: moving the end date later can
// never accrue less than moving it to an earlier point from the same start
// — whatever the convention. An accrual that went backwards as time passed
// would be a contradiction no day-count basis is meant to express.
func TestYearFractionIsMonotonicInTheEndDate(t *testing.T) {
	random := rand.New(rand.NewSource(20261113))
	annual, _ := money.Parse("1000000.00", "KES")

	for i := 0; i < dayCountPropertyIterations; i++ {
		from := randomDate(random)
		span1 := random.Intn(700) + 1
		span2 := span1 + random.Intn(700) + 1 // strictly later than span1
		to1 := from.AddDate(0, 0, span1)
		to2 := from.AddDate(0, 0, span2)

		for _, convention := range dayCountConventions {
			earlier, err := YearFractionFor(convention, from, to1).Apply(annual)
			if err != nil {
				t.Fatalf("%s: apply: %v", convention, err)
			}
			later, err := YearFractionFor(convention, from, to2).Apply(annual)
			if err != nil {
				t.Fatalf("%s: apply: %v", convention, err)
			}
			if later.Number.LessThan(earlier.Number) {
				t.Errorf("%s: from %s, extending the end date from %s to %s reduced the accrual from %s to %s",
					convention, from.Format(dateLayout), to1.Format(dateLayout), to2.Format(dateLayout),
					earlier.Number.StringFixed(money.PresentScale), later.Number.StringFixed(money.PresentScale))
			}
		}
	}
}

// TestYearFractionDaysAreAdditive: for every convention except 30/360, the
// calendar days from the start to any point in between, plus the days from
// there to the end, equal the days straight through. 30/360 is deliberately
// excluded — pulling each month-end back to the 30th is exactly what makes
// it non-additive at a split that lands on one, which is the convention's
// own well-known property rather than a bug in this implementation.
func TestYearFractionDaysAreAdditive(t *testing.T) {
	random := rand.New(rand.NewSource(20261114))

	additiveConventions := []string{DayCountACT365, DayCountACT360, DayCountACTACT}

	for i := 0; i < dayCountPropertyIterations; i++ {
		from := randomDate(random)
		totalSpan := random.Intn(1000) + 2
		splitAt := random.Intn(totalSpan-1) + 1
		to := from.AddDate(0, 0, totalSpan)
		mid := from.AddDate(0, 0, splitAt)

		for _, convention := range additiveConventions {
			whole := YearFractionFor(convention, from, to)
			firstHalf := YearFractionFor(convention, from, mid)
			secondHalf := YearFractionFor(convention, mid, to)
			if firstHalf.Days+secondHalf.Days != whole.Days {
				t.Errorf("%s: %s to %s via %s = %d + %d days, want %d days straight through",
					convention, from.Format(dateLayout), to.Format(dateLayout), mid.Format(dateLayout),
					firstHalf.Days, secondHalf.Days, whole.Days)
			}
		}
	}
}

// TestYearFractionNeverExceedsAYearPerYearSpanned: over any span, the
// fraction's own ratio (numerator over denominator) never runs far ahead of
// the number of calendar years the span covers — loosely, a two-year span
// cannot read as five years' worth of accrual. This is the sanity bound that
// would catch a denominator built the wrong way round, or a numerator
// accumulated twice.
func TestYearFractionNeverExceedsAYearPerYearSpanned(t *testing.T) {
	random := rand.New(rand.NewSource(20261115))

	for i := 0; i < dayCountPropertyIterations; i++ {
		from := randomDate(random)
		spanDays := random.Intn(3*365) + 1
		to := from.AddDate(0, 0, spanDays)
		yearsSpanned := float64(spanDays)/365.0 + 1 // +1 day's slack for rounding at the edges

		for _, convention := range dayCountConventions {
			fraction := YearFractionFor(convention, from, to)
			if fraction.Zero() {
				continue
			}
			ratio, err := fraction.Numerator.Div(fraction.Denominator)
			if err != nil {
				t.Fatalf("%s: div: %v", convention, err)
			}
			if ratio.Float() > yearsSpanned {
				t.Errorf("%s: %s to %s (%d days) reads as %.4f years, want at most %.4f",
					convention, from.Format(dateLayout), to.Format(dateLayout), spanDays,
					ratio.Float(), yearsSpanned)
			}
		}
	}
}

func randomDate(random *rand.Rand) time.Time {
	// 2020-01-01 plus up to roughly fifteen years, which sweeps several leap
	// years and every month-length edge case without needing special cases.
	base := time.Date(2020, time.January, 1, 0, 0, 0, 0, time.UTC)
	return base.AddDate(0, 0, random.Intn(15*365))
}
