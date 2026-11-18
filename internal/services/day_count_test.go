package services

// Day counts, and the reason the fraction is deferred rather than evaluated.
// Pure, so every convention can be checked against figures that can be
// worked out by hand.

import (
	"testing"

	"fundmanagementbackend/internal/money"
)

func TestYearFractionActual365(t *testing.T) {
	// January has 31 days; from is exclusive and to inclusive.
	fraction := YearFractionFor(DayCountACT365, day("2026-10-01"), day("2026-11-01"))
	if fraction.Days != 31 {
		t.Errorf("days = %d, want 31", fraction.Days)
	}
	if got := fraction.Denominator.StringFixed(0); got != "365" {
		t.Errorf("denominator = %s, want 365", got)
	}

	// WE-4: 50,000,000 at 12.5% is 6,250,000 a year; 31 days of it is
	// 530,821.92 to the cent, and that is the figure a month's accrual must
	// come to.
	annual, err := money.Parse("6250000.00", "KES")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	accrued, err := fraction.Apply(annual)
	if err != nil {
		t.Fatalf("apply: %v", err)
	}
	if got := accrued.Money().Number.StringFixed(money.PresentScale); got != "530821.92" {
		t.Errorf("31 days accrued = %s, want 530821.92", got)
	}
}

func TestYearFractionActual360(t *testing.T) {
	fraction := YearFractionFor(DayCountACT360, day("2026-10-01"), day("2026-11-01"))
	if fraction.Days != 31 {
		t.Errorf("days = %d, want 31", fraction.Days)
	}
	if got := fraction.Denominator.StringFixed(0); got != "360" {
		t.Errorf("denominator = %s, want 360", got)
	}

	// The same 31 days earn more on a 360-day year, which is the whole point
	// of the convention being a term rather than an implementation detail.
	annual, _ := money.Parse("6250000.00", "KES")
	accrued, err := fraction.Apply(annual)
	if err != nil {
		t.Fatalf("apply: %v", err)
	}
	if got := accrued.Money().Number.StringFixed(money.PresentScale); got != "538194.44" {
		t.Errorf("31 days on ACT/360 = %s, want 538194.44", got)
	}
}

// 30/360 treats every month as 30 days, so February earns what March does.
// An instrument quoted on it cannot be accrued with actual days.
func TestYearFraction30360(t *testing.T) {
	cases := []struct {
		from, to string
		want     int
		why      string
	}{
		{"2026-01-01", "2026-02-01", 30, "January is 30 days on this basis"},
		{"2026-02-01", "2026-03-01", 30, "so is February, though it has 28"},
		{"2026-01-31", "2026-02-28", 28, "the 31st is pulled back to the 30th"},
		{"2026-01-01", "2027-01-01", 360, "a whole year is 360"},
		{"2026-01-01", "2026-07-01", 180, "half a year is 180"},
		{"2026-01-30", "2026-03-31", 60, "both ends at the 30th"},
	}
	for _, c := range cases {
		fraction := YearFractionFor(DayCount30360, day(c.from), day(c.to))
		if fraction.Days != c.want {
			t.Errorf("30/360 %s to %s = %d days, want %d — %s",
				c.from, c.to, fraction.Days, c.want, c.why)
		}
	}

	// Half a year at 12.5% on 50,000,000 is exactly half of 6,250,000.
	annual, _ := money.Parse("6250000.00", "KES")
	half := YearFractionFor(DayCount30360, day("2026-01-01"), day("2026-07-01"))
	accrued, err := half.Apply(annual)
	if err != nil {
		t.Fatalf("apply: %v", err)
	}
	if got := accrued.Money().Number.StringFixed(money.PresentScale); got != "3125000.00" {
		t.Errorf("half a year on 30/360 = %s, want 3125000.00", got)
	}
}

// ACT/ACT splits at the year boundary, so a period spanning a leap year is
// two fractions over their own year lengths rather than one average.
func TestYearFractionActualActual(t *testing.T) {
	// A full non-leap year is exactly one.
	full := YearFractionFor(DayCountACTACT, day("2026-01-01"), day("2027-01-01"))
	annual, _ := money.Parse("1000000.00", "KES")
	accrued, err := full.Apply(annual)
	if err != nil {
		t.Fatalf("apply: %v", err)
	}
	if got := accrued.Money().Number.StringFixed(money.PresentScale); got != "1000000.00" {
		t.Errorf("a full year on ACT/ACT = %s, want the whole annual amount", got)
	}

	// A full leap year is also exactly one: 366 days over 366.
	leap := YearFractionFor(DayCountACTACT, day("2028-01-01"), day("2029-01-01"))
	if leap.Days != 366 {
		t.Errorf("2028 has %d days, want 366", leap.Days)
	}
	accrued, err = leap.Apply(annual)
	if err != nil {
		t.Fatalf("apply: %v", err)
	}
	if got := accrued.Money().Number.StringFixed(money.PresentScale); got != "1000000.00" {
		t.Errorf("a full leap year on ACT/ACT = %s, want the whole annual amount", got)
	}

	// A period straddling the boundary is the sum of two fractions, which on
	// ACT/365 would be a single wrong one.
	straddle := YearFractionFor(DayCountACTACT, day("2027-12-01"), day("2028-02-01"))
	if straddle.Days != 62 {
		t.Errorf("December plus January = %d days, want 62", straddle.Days)
	}
	if straddle.Zero() {
		t.Error("a 62-day period should not read as empty")
	}
}

// Two identical dates span nothing. Not an error: an accrual run on the day
// a holding was bought has nothing to accrue, and that is the right answer.
func TestYearFractionOfNothing(t *testing.T) {
	for _, convention := range []string{DayCountACT365, DayCountACT360, DayCount30360, DayCountACTACT} {
		fraction := YearFractionFor(convention, day("2026-11-02"), day("2026-11-02"))
		if !fraction.Zero() {
			t.Errorf("%s: the same date twice should span nothing", convention)
		}
		annual, _ := money.Parse("1000000.00", "KES")
		accrued, err := fraction.Apply(annual)
		if err != nil {
			t.Fatalf("%s: apply: %v", convention, err)
		}
		if !accrued.IsZero() {
			t.Errorf("%s: nothing accrued over no days, got %s",
				convention, accrued.Number.StringFixed(2))
		}
	}

	// Backwards spans nothing too, rather than a negative accrual.
	backwards := YearFractionFor(DayCountACT365, day("2026-11-10"), day("2026-11-02"))
	if !backwards.Zero() {
		t.Error("a period running backwards should span nothing")
	}
}

// An unrecognised convention falls back to ACT/365 and says so, rather than
// silently accruing nothing — which would be a holding quietly earning no
// profit because of a typo in reference data.
func TestYearFractionFallsBackToAct365(t *testing.T) {
	for _, convention := range []string{"", "nonsense", "ACT/365"} {
		fraction := YearFractionFor(convention, day("2026-10-01"), day("2026-11-01"))
		if fraction.Convention != DayCountACT365 {
			t.Errorf("%q fell back to %s, want ACT_365", convention, fraction.Convention)
		}
		if fraction.Days != 31 {
			t.Errorf("%q: days = %d, want 31", convention, fraction.Days)
		}
	}

	// Lower case and padding are the same convention, not a fallback.
	fraction := YearFractionFor(" act_360 ", day("2026-10-01"), day("2026-11-01"))
	if fraction.Convention != DayCountACT360 {
		t.Errorf("convention = %s, want ACT_360 — case and padding should not matter",
			fraction.Convention)
	}
}

func TestValidDayCount(t *testing.T) {
	for _, convention := range []string{"ACT_365", "act_360", " D30_360 ", "ACT_ACT"} {
		if !ValidDayCount(convention) {
			t.Errorf("%q should be a valid convention", convention)
		}
	}
	for _, convention := range []string{"", "ACT/365", "30E_360", "nonsense"} {
		if ValidDayCount(convention) {
			t.Errorf("%q should not be a valid convention", convention)
		}
	}
}

// The reason the fraction is a numerator over a denominator rather than a
// decimal. Rounding the division first loses digits the principal then
// multiplies back into cents.
func TestDeferringTheDivisionIsWhatKeepsItExact(t *testing.T) {
	annual, _ := money.Parse("6250000.00", "KES")
	fraction := YearFractionFor(DayCountACT365, day("2026-10-01"), day("2026-11-01"))

	// The right way: multiply first.
	exact, err := fraction.Apply(annual)
	if err != nil {
		t.Fatalf("apply: %v", err)
	}
	if got := exact.Money().Number.StringFixed(money.PresentScale); got != "530821.92" {
		t.Fatalf("deferred division = %s, want 530821.92", got)
	}

	// The wrong way: evaluate 31/365 to the calculation scale, then scale by
	// it. Two cents high, on one month of one holding.
	quotient, err := fraction.Numerator.Div(fraction.Denominator)
	if err != nil {
		t.Fatalf("div: %v", err)
	}
	drifted := annual.Scale(quotient).Money()
	if got := drifted.Number.StringFixed(money.PresentScale); got != "530821.94" {
		t.Errorf("evaluating the fraction first = %s, want 530821.94 (two cents high)", got)
	}
}
