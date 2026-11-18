package services

// Day-count conventions: how much of a year has passed between two dates.
//
// Every accrual rests on this, and the guide (§6) is explicit that the
// convention is agreed per instrument type rather than assumed — a sukuk on
// ACT/365 and one on 30/360 earn different amounts over the same two dates,
// and the difference is real money.
//
// The fraction is returned as a numerator over a denominator rather than as a
// decimal, which is the whole point of the type. Working the division out
// first rounds the fraction before it meets the principal, and the principal
// then multiplies those lost digits back up into cents: 6,250,000 x (31/365)
// comes out two cents high that way. Deferring the division is what keeps the
// series exact — see money.Amount.ProRate and the worked example in
// docs/PHASE_3_4_SPEC.md §6 WE-4.

import (
	"strings"
	"time"

	"fundmanagementbackend/internal/money"
)

// The conventions this book uses. Held as strings on the security master so
// a new one is reference data rather than a release.
const (
	DayCountACT365 = "ACT_365"
	DayCountACT360 = "ACT_360"
	DayCount30360  = "D30_360"
	DayCountACTACT = "ACT_ACT"
)

// YearFraction is a day count waiting to be divided.
type YearFraction struct {
	Numerator   money.Numeric
	Denominator money.Numeric
	// What the numerator counts, for a schedule that has to show its working.
	Days       int
	Convention string
}

// Zero reports a fraction that spans nothing, which is the honest answer for
// two identical dates and is not an error.
func (f YearFraction) Zero() bool {
	return f.Numerator.IsZero() || f.Denominator.IsZero()
}

// Apply takes the fraction of an amount, multiplying first and dividing last.
func (f YearFraction) Apply(amount money.Amount) (money.Amount, error) {
	if f.Zero() {
		return money.Zero(amount.Currency), nil
	}
	return amount.ProRate(f.Numerator, f.Denominator)
}

// YearFractionFor counts the period between two dates under one convention.
//
// `from` is exclusive and `to` inclusive, which is the market convention for
// an accrual: the day a holding is bought earns nothing, the day it is sold
// earns a day. Getting that backwards is a day of profit on every position.
func YearFractionFor(convention string, from, to time.Time) YearFraction {
	convention = strings.ToUpper(strings.TrimSpace(convention))
	if convention == "" {
		convention = DayCountACT365
	}

	from, to = truncateToDay(from), truncateToDay(to)
	fraction := YearFraction{Convention: convention}
	if !to.After(from) {
		return fraction
	}

	switch convention {
	case DayCountACT360:
		fraction.Days = actualDays(from, to)
		fraction.Numerator = money.NumericFromInt(int64(fraction.Days))
		fraction.Denominator = money.NumericFromInt(360)

	case DayCount30360:
		// 30/360 US bond basis. Both month-ends are pulled back to the 30th,
		// so February earns the same as March — which is the point of the
		// convention and the reason a sukuk quoted on it cannot be accrued
		// with actual days.
		d1, d2 := from.Day(), to.Day()
		if d1 > 30 {
			d1 = 30
		}
		if d2 == 31 && d1 >= 30 {
			d2 = 30
		}
		days := 360*(to.Year()-from.Year()) +
			30*(int(to.Month())-int(from.Month())) + (d2 - d1)
		fraction.Days = days
		fraction.Numerator = money.NumericFromInt(int64(days))
		fraction.Denominator = money.NumericFromInt(360)

	case DayCountACTACT:
		// ISDA: each calendar year's days over that year's own length, so a
		// period spanning a leap year is split rather than averaged. Summed
		// over a common denominator so the result stays an exact fraction.
		fraction.Days = actualDays(from, to)
		numerator, denominator := actualActual(from, to)
		fraction.Numerator, fraction.Denominator = numerator, denominator

	default: // ACT/365, and anything unrecognised
		fraction.Convention = DayCountACT365
		fraction.Days = actualDays(from, to)
		fraction.Numerator = money.NumericFromInt(int64(fraction.Days))
		fraction.Denominator = money.NumericFromInt(365)
	}
	return fraction
}

func actualDays(from, to time.Time) int {
	return int(to.Sub(from).Hours() / 24)
}

// actualActual splits the period at each year boundary and sums the parts
// over a common denominator.
//
// A period crossing from a 365-day year into a 366-day one is two fractions,
// and adding them needs 365 x 366 underneath. Done as integers so nothing is
// rounded before the principal is applied.
func actualActual(from, to time.Time) (money.Numeric, money.Numeric) {
	numerator := money.Numeric{}
	denominator := money.NumericFromInt(1)

	for cursor := from; cursor.Before(to); {
		yearEnd := time.Date(cursor.Year()+1, time.January, 1, 0, 0, 0, 0, time.UTC)
		segmentEnd := yearEnd
		if yearEnd.After(to) {
			segmentEnd = to
		}
		days := actualDays(cursor, segmentEnd)
		yearLength := 365
		if isLeapYear(cursor.Year()) {
			yearLength = 366
		}

		// numerator/denominator + days/yearLength, kept exact.
		length := money.NumericFromInt(int64(yearLength))
		numerator = numerator.Mul(length).Add(
			money.NumericFromInt(int64(days)).Mul(denominator))
		denominator = denominator.Mul(length)

		cursor = segmentEnd
	}
	return numerator, denominator
}

func isLeapYear(year int) bool {
	return year%4 == 0 && (year%100 != 0 || year%400 == 0)
}

// ValidDayCount reports whether a convention is one this book accrues on.
func ValidDayCount(convention string) bool {
	switch strings.ToUpper(strings.TrimSpace(convention)) {
	case DayCountACT365, DayCountACT360, DayCount30360, DayCountACTACT:
		return true
	}
	return false
}
