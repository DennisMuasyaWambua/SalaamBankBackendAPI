package money

// Property-based invariants over the decimal primitives — Sprint 8 of
// docs/PHASE_3_4_SPEC.md's hardening pass.
//
// Every other test in this package pins a handful of worked figures: 100.00
// split three ways, 530,821.92 of accrued profit, and so on. That proves the
// arithmetic is right on the cases somebody thought to write down. A
// property test asks a different question — is it right on cases nobody
// thought to write down — by generating many random inputs and checking an
// invariant that must hold for every one of them, rather than a particular
// answer for one of them.
//
// Seeded deterministically, so a failure is reproducible and CI never flakes
// on an unlucky draw: the same seed always generates the same cases.

import (
	"math/rand"
	"testing"
)

const propertyIterations = 500

// oneCent and halfCent are the tolerances the tests below measure against —
// one hundredth of a unit at the presentation scale, which is what "a cent"
// means for any currency this system carries at two decimal places.
var oneCent = mustParseNumeric("0.01")
var halfCent = mustParseNumeric("0.005")

func mustParseNumeric(value string) Numeric {
	parsed, err := NumericFromString(value)
	if err != nil {
		panic("money: bad literal " + value)
	}
	return parsed
}

// TestAllocateInvariant: whatever amount is split into however many parts,
// the parts always sum back to exactly the original — the one guarantee
// Allocate exists to make — and no part sits more than a cent away from the
// plain, undistributed share, which is what "spread the remainder a cent at
// a time" is supposed to bound.
func TestAllocateInvariant(t *testing.T) {
	random := rand.New(rand.NewSource(20261108))

	for i := 0; i < propertyIterations; i++ {
		wholeAmount := randomAmount(random, -500_000_00, 500_000_00)
		parts := random.Intn(30) + 1

		split, err := Allocate(wholeAmount, parts)
		if err != nil {
			t.Fatalf("Allocate(%s, %d): %v", wholeAmount, parts, err)
		}
		if len(split) != parts {
			t.Fatalf("Allocate returned %d parts, asked for %d", len(split), parts)
		}

		summed, err := Sum(split...)
		if err != nil {
			t.Fatalf("Sum: %v", err)
		}
		if !summed.Number.Equal(wholeAmount.Money().Number) {
			t.Fatalf("Allocate(%s, %d) sums to %s, want %s",
				wholeAmount, parts, summed.Number.StringFixed(PresentScale),
				wholeAmount.Money().Number.StringFixed(PresentScale))
		}

		share, err := wholeAmount.Money().Number.Div(NumericFromInt(int64(parts)))
		if err != nil {
			continue
		}
		for _, part := range split {
			deviation := part.Number.Sub(share).Abs()
			if deviation.GreaterThan(oneCent) {
				t.Errorf("Allocate(%s, %d): part %s sits %s away from the plain share %s",
					wholeAmount, parts, part.Number.StringFixed(PresentScale),
					deviation.StringFixed(PresentScale), share.StringFixed(8))
			}
		}
	}
}

// TestProRateScaleInvariance: scaling a fraction's numerator and denominator
// by the same positive factor must never change what ProRate returns — the
// defining property of a fraction, and the reason the day-count and fee
// engines are allowed to defer the division at all. If this did not hold,
// expressing "31 days of 365" as "62 of 730" could silently give a different
// answer, and nothing downstream would notice.
func TestProRateScaleInvariance(t *testing.T) {
	random := rand.New(rand.NewSource(20261109))

	for i := 0; i < propertyIterations; i++ {
		base := randomAmount(random, 1, 999_999_999_99)
		numerator := NumericFromInt(random.Int63n(1000) + 1)
		denominator := NumericFromInt(random.Int63n(1000) + 1)
		factor := NumericFromInt(random.Int63n(50) + 1)

		direct, err := base.ProRate(numerator, denominator)
		if err != nil {
			t.Fatalf("ProRate: %v", err)
		}
		scaled, err := base.ProRate(numerator.Mul(factor), denominator.Mul(factor))
		if err != nil {
			t.Fatalf("scaled ProRate: %v", err)
		}
		if !direct.Number.Equal(scaled.Number) {
			t.Errorf("ProRate(%s, %s/%s) = %s but the same fraction scaled by %s = %s",
				base, numerator.String(), denominator.String(), direct, factor.String(), scaled)
		}
	}
}

// TestProRateNeverExceedsTheWhole: a fraction no greater than one of a
// non-negative amount is never more than the whole amount and never
// negative — the sanity bound every day-count and allocation fraction in
// this system relies on without restating it per call site.
func TestProRateNeverExceedsTheWhole(t *testing.T) {
	random := rand.New(rand.NewSource(20261110))

	for i := 0; i < propertyIterations; i++ {
		base := randomAmount(random, 0, 999_999_999_99)
		denominator := NumericFromInt(random.Int63n(1000) + 1)
		numerator := NumericFromInt(random.Int63n(denominator.Decimal().IntPart() + 1))

		share, err := base.ProRate(numerator, denominator)
		if err != nil {
			t.Fatalf("ProRate: %v", err)
		}
		if share.IsNegative() {
			t.Errorf("ProRate(%s, %s/%s) went negative: %s",
				base, numerator.String(), denominator.String(), share)
		}
		if share.Number.GreaterThan(base.Number) {
			t.Errorf("ProRate(%s, %s/%s) = %s exceeds the whole",
				base, numerator.String(), denominator.String(), share)
		}
	}
}

// TestMoneyRoundingIsIdempotent: rounding an already-rounded figure must
// leave it unchanged. A present-scale amount is what gets posted and
// printed; if rounding it twice could move it, every second read of a
// stored figure would risk disagreeing with the first.
func TestMoneyRoundingIsIdempotent(t *testing.T) {
	random := rand.New(rand.NewSource(20261111))

	for i := 0; i < propertyIterations; i++ {
		raw := randomNumeric(random, 8)
		onceRounded := raw.Money()
		twiceRounded := onceRounded.Money()
		if !onceRounded.Equal(twiceRounded) {
			t.Errorf("rounding %s twice gave %s then %s",
				raw.StringFixed(8), onceRounded.StringFixed(PresentScale),
				twiceRounded.StringFixed(PresentScale))
		}

		// The rounding error is bounded: never more than half a unit at the
		// presentation scale, which is the whole definition of rounding.
		deviation := raw.Sub(onceRounded).Abs()
		if deviation.GreaterThan(halfCent) {
			t.Errorf("%s rounded to %s, which is more than half a cent away",
				raw.StringFixed(8), onceRounded.StringFixed(PresentScale))
		}
	}
}

/* ---- generators --------------------------------------------------------- */

// randomAmount draws a figure in [minCents, maxCents] cents, as a KES Amount
// — the currency is arbitrary for these tests, which never compare across
// currencies.
func randomAmount(random *rand.Rand, minCents, maxCents int64) Amount {
	span := maxCents - minCents
	cents := minCents
	if span > 0 {
		cents += random.Int63n(span)
	}
	value, _ := NumericFromInt(cents).Div(NumericFromInt(100))
	return New(value, "KES")
}

// randomNumeric draws a figure with the given number of decimal places,
// roughly centred on zero.
func randomNumeric(random *rand.Rand, decimals int) Numeric {
	scale := int64(1)
	for i := 0; i < decimals; i++ {
		scale *= 10
	}
	units := random.Int63n(1_000_000_000) - 500_000_000
	value, _ := NumericFromInt(units).Div(NumericFromInt(scale))
	return value
}
