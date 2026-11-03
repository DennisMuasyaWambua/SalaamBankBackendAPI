package money

import (
	"encoding/json"
	"errors"
	"testing"
)

func num(t *testing.T, value string) Numeric {
	t.Helper()
	parsed, err := NumericFromString(value)
	if err != nil {
		t.Fatalf("NumericFromString(%q) = %v", value, err)
	}
	return parsed
}

func amount(t *testing.T, value, currency string) Amount {
	t.Helper()
	parsed, err := Parse(value, currency)
	if err != nil {
		t.Fatalf("Parse(%q, %q) = %v", value, currency, err)
	}
	return parsed
}

// Half to even, not half up. The worked examples in PHASE_3_4_SPEC.md §6 turn
// on this: a long accrual series rounded half-up drifts upward, and the
// WE-6 case rounds .875 to .88 because 8 is even.
func TestMoneyRoundingIsHalfToEven(t *testing.T) {
	cases := []struct{ in, want string }{
		{"32768296.875", "32768296.88"}, // WE-6: tie, previous digit odd -> up
		{"0.125", "0.12"},               // tie, previous digit even -> stays
		{"0.135", "0.14"},               // tie, previous digit odd -> up
		{"467465.754", "467465.75"},     // WE-4 withholding: below the tie
		{"3116438.356164383", "3116438.36"},
		{"17123.28767123", "17123.29"},
		{"-0.125", "-0.12"},
		{"-0.135", "-0.14"},
		{"2614000.0002", "2614000.00"},
	}
	for _, c := range cases {
		got := num(t, c.in).Money().StringFixed(PresentScale)
		if got != c.want {
			t.Errorf("Money(%s) = %s, want %s", c.in, got, c.want)
		}
	}
}

// The reason this package exists: the figures from the spec's worked examples
// must come out exactly, which float64 does not promise.
func TestTradeArithmeticIsExact(t *testing.T) {
	// WE-1: 100,000 shares at 42.75, commission 1.5%.
	quantity := NewQuantity(num(t, "100000"))
	price := amount(t, "42.75", "KES")
	consideration := quantity.Value(price).Money()
	if got := consideration.Number.StringFixed(PresentScale); got != "4275000.00" {
		t.Errorf("consideration = %s, want 4275000.00", got)
	}

	commission := consideration.Scale(num(t, "0.015")).Money()
	if got := commission.Number.StringFixed(PresentScale); got != "64125.00" {
		t.Errorf("commission = %s, want 64125.00", got)
	}

	settlement, err := consideration.Add(commission)
	if err != nil {
		t.Fatalf("Add: %v", err)
	}
	if got := settlement.Money().Number.StringFixed(PresentScale); got != "4339125.00" {
		t.Errorf("settlement = %s, want 4339125.00", got)
	}
}

// WE-2: cost relief is proportional to cost, never average cost times
// quantity. The second form is off by two ten-thousandths here, which is the
// whole point of the rule.
func TestProportionalCostReliefIsExact(t *testing.T) {
	cost := amount(t, "6535000", "KES")
	sold := num(t, "60000")
	held := num(t, "150000")

	relieved, err := cost.ProRate(sold, held)
	if err != nil {
		t.Fatalf("ProRate: %v", err)
	}
	relieved = relieved.Money()
	if got := relieved.Number.StringFixed(PresentScale); got != "2614000.00" {
		t.Errorf("relieved = %s, want 2614000.00", got)
	}

	// The form the rule forbids, kept as a test so the difference is on
	// record rather than folklore.
	averageCost, err := cost.Number.Div(held)
	if err != nil {
		t.Fatalf("Div: %v", err)
	}
	naive := averageCost.Mul(sold)
	if naive.StringFixed(4) != "2614000.0002" {
		t.Errorf("average-cost form = %s, want 2614000.0002", naive.StringFixed(4))
	}
}

// WE-4: the cumulative method. Each day posts the difference between the
// rounded running total and what has already gone out, so the series is exact
// at every date and the naive per-day form is not.
func TestCumulativeAccrualSeriesHasNoResidual(t *testing.T) {
	annual := amount(t, "50000000", "KES").Scale(num(t, "0.125")) // 6,250,000.00
	days := int64(31)

	posted := Zero("KES")
	for day := int64(1); day <= days; day++ {
		// ProRate, not Scale(day/365): the fraction must not be rounded
		// before it meets the principal.
		cumulative, err := annual.ProRate(NumericFromInt(day), NumericFromInt(365))
		if err != nil {
			t.Fatalf("ProRate: %v", err)
		}
		cumulative = cumulative.Money()
		delta, err := cumulative.Sub(posted)
		if err != nil {
			t.Fatalf("Sub: %v", err)
		}
		posted, err = posted.Add(delta)
		if err != nil {
			t.Fatalf("Add: %v", err)
		}
	}
	if got := posted.Number.StringFixed(PresentScale); got != "530821.92" {
		t.Errorf("31 days accrued = %s, want 530821.92", got)
	}

	// The naive form: one rounded daily figure, posted 31 times.
	perDay, err := annual.Number.Div(NumericFromInt(365))
	if err != nil {
		t.Fatalf("Div: %v", err)
	}
	naive := perDay.Money().Mul(NumericFromInt(31))
	if got := naive.StringFixed(PresentScale); got != "530821.99" {
		t.Errorf("naive form = %s, want 530821.99", got)
	}

	// The other way to get it wrong, and the reason ProRate exists: round the
	// year fraction to the calculation scale first, and the principal
	// multiplies the lost digits back up into cents.
	fraction, err := NumericFromInt(31).Div(NumericFromInt(365))
	if err != nil {
		t.Fatalf("Div: %v", err)
	}
	fractionFirst := annual.Scale(fraction).Money()
	if got := fractionFirst.Number.StringFixed(PresentScale); got != "530821.94" {
		t.Errorf("fraction-first form = %s, want 530821.94 (2 cents high)", got)
	}
}

func TestCurrencyMismatchIsRefused(t *testing.T) {
	shillings := amount(t, "100", "KES")
	dollars := amount(t, "100", "USD")

	if _, err := shillings.Add(dollars); !errors.Is(err, ErrCurrencyMismatch) {
		t.Errorf("Add across currencies = %v, want ErrCurrencyMismatch", err)
	}
	if _, err := shillings.Sub(dollars); !errors.Is(err, ErrCurrencyMismatch) {
		t.Errorf("Sub across currencies = %v, want ErrCurrencyMismatch", err)
	}
	if _, err := Sum(shillings, shillings, dollars); !errors.Is(err, ErrCurrencyMismatch) {
		t.Errorf("Sum across currencies = %v, want ErrCurrencyMismatch", err)
	}

	// An amount with no currency cannot be added to anything either: "0" is
	// not a universal donor.
	if _, err := shillings.Add(Amount{Number: num(t, "1")}); !errors.Is(err, ErrNoCurrency) {
		t.Errorf("Add with no currency = %v, want ErrNoCurrency", err)
	}
}

// WE-6: an FX conversion, and the realised gain the rate difference produces.
func TestConvertAndRealisedGain(t *testing.T) {
	held := amount(t, "100000", "USD")
	converted := held.Convert(num(t, "129.4550"), "KES").Money()
	if got := converted.Number.StringFixed(PresentScale); got != "12945500.00" {
		t.Errorf("converted = %s, want 12945500.00", got)
	}
	if converted.Currency != "KES" {
		t.Errorf("converted currency = %s, want KES", converted.Currency)
	}

	atCost := held.Convert(num(t, "128.9000"), "KES").Money()
	gain, err := converted.Sub(atCost)
	if err != nil {
		t.Fatalf("Sub: %v", err)
	}
	if got := gain.Number.StringFixed(PresentScale); got != "55500.00" {
		t.Errorf("realised gain = %s, want 55500.00", got)
	}
}

// Splitting must not lose or invent a cent, whatever the remainder.
func TestAllocateKeepsEveryCent(t *testing.T) {
	cases := []struct {
		total string
		parts int
		first string
		last  string
	}{
		{"100.00", 3, "33.34", "33.33"},
		{"0.05", 3, "0.02", "0.01"},
		{"10.00", 4, "2.50", "2.50"},
		{"-100.00", 3, "-33.34", "-33.33"},
	}
	for _, c := range cases {
		split, err := Allocate(amount(t, c.total, "KES"), c.parts)
		if err != nil {
			t.Fatalf("Allocate(%s, %d) = %v", c.total, c.parts, err)
		}
		total, err := Sum(split...)
		if err != nil {
			t.Fatalf("Sum: %v", err)
		}
		if got := total.Number.StringFixed(PresentScale); got != num(t, c.total).Money().StringFixed(PresentScale) {
			t.Errorf("Allocate(%s, %d) sums to %s", c.total, c.parts, got)
		}
		if got := split[0].Number.StringFixed(PresentScale); got != c.first {
			t.Errorf("Allocate(%s, %d) first part = %s, want %s", c.total, c.parts, got, c.first)
		}
		if got := split[len(split)-1].Number.StringFixed(PresentScale); got != c.last {
			t.Errorf("Allocate(%s, %d) last part = %s, want %s", c.total, c.parts, got, c.last)
		}
	}

	if _, err := Allocate(amount(t, "10", "KES"), 0); err == nil {
		t.Error("Allocate into 0 parts should be refused")
	}
}

func TestDivideByZeroIsRefused(t *testing.T) {
	if _, err := num(t, "10").Div(num(t, "0")); !errors.Is(err, ErrDivideByZero) {
		t.Errorf("Div by zero = %v, want ErrDivideByZero", err)
	}
}

// Money crosses the wire as a string: a JSON number is a float as soon as a
// browser parses it.
func TestJSONRoundTripIsAString(t *testing.T) {
	encoded, err := json.Marshal(num(t, "4339125.004"))
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	if string(encoded) != `"4339125.00"` {
		t.Errorf("marshalled = %s, want \"4339125.00\"", encoded)
	}

	// Both a quoted string and a bare number are accepted on the way in.
	for _, raw := range []string{`"4339125.00"`, `4339125.00`, `"4339125"`} {
		var decoded Numeric
		if err := json.Unmarshal([]byte(raw), &decoded); err != nil {
			t.Fatalf("Unmarshal(%s): %v", raw, err)
		}
		if got := decoded.Money().StringFixed(PresentScale); got != "4339125.00" {
			t.Errorf("Unmarshal(%s) = %s, want 4339125.00", raw, got)
		}
	}
}

// What the driver hands back, in every shape it might.
func TestScanAcceptsEveryDriverShape(t *testing.T) {
	cases := []struct {
		raw  any
		want string
	}{
		{nil, "0.00"},
		{"4339125.00", "4339125.00"},
		{[]byte("4339125.00"), "4339125.00"},
		{int64(4339125), "4339125.00"},
		{float64(4339125), "4339125.00"},
		{"", "0.00"},
	}
	for _, c := range cases {
		var scanned Numeric
		if err := scanned.Scan(c.raw); err != nil {
			t.Fatalf("Scan(%v): %v", c.raw, err)
		}
		if got := scanned.Money().StringFixed(PresentScale); got != c.want {
			t.Errorf("Scan(%v) = %s, want %s", c.raw, got, c.want)
		}
	}

	var scanned Numeric
	if err := scanned.Scan(struct{}{}); err == nil {
		t.Error("Scan of an unknown type should fail rather than read as zero")
	}
}

// The driver is given the full calculation scale, not a rounded figure: the
// column decides its own precision.
func TestValueKeepsCalculationScale(t *testing.T) {
	value, err := num(t, "17123.28767123").Value()
	if err != nil {
		t.Fatalf("Value: %v", err)
	}
	if value != "17123.28767123" {
		t.Errorf("Value = %v, want 17123.28767123", value)
	}
}

func TestCurrencyIsNormalised(t *testing.T) {
	if got := New(num(t, "1"), " kes ").Currency; got != "KES" {
		t.Errorf("currency = %q, want KES", got)
	}
}

// The bridge from the legacy float64 columns, which is the one place the two
// representations meet.
func TestNumericFromFloatBridgesTheLegacyColumns(t *testing.T) {
	if got := NumericFromFloat(4339125.00).Money().StringFixed(PresentScale); got != "4339125.00" {
		t.Errorf("from float = %s, want 4339125.00", got)
	}
	if got := NumericFromFloat(0.1 + 0.2).Money().StringFixed(PresentScale); got != "0.30" {
		t.Errorf("from float = %s, want 0.30", got)
	}
}
