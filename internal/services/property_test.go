package services

import (
	"testing"

	"fundmanagementbackend/internal/models"
)

// The Add Lease form shows the term, the end date and the annual rent all
// worked out from one another as they are typed, so the arithmetic behind
// them is pinned here against the form's own worked example: Ulesson
// Education on 10,172 sqft at $1.10 a foot a month, 1 Jan 2026 for five
// years.

func TestLeaseEndFollowsTheTerm(t *testing.T) {
	// Five years from 1 January 2026 ends on the last day of 2030, not on
	// the first of 2031: a term runs to the day before its anniversary.
	end, err := leaseEndFromTerm("2026-01-01", 60)
	if err != nil {
		t.Fatalf("leaseEndFromTerm: %v", err)
	}
	if end != "2030-12-31" {
		t.Errorf("60 months from 2026-01-01 ends %s, want 2030-12-31", end)
	}

	// A term of whole months mid-month behaves the same way.
	if end, _ := leaseEndFromTerm("2026-04-15", 18); end != "2027-10-14" {
		t.Errorf("18 months from 2026-04-15 ends %s, want 2027-10-14", end)
	}
}

func TestLeaseTermFollowsTheDates(t *testing.T) {
	for _, want := range []struct {
		start, end string
		months     int
	}{
		{"2026-01-01", "2030-12-31", 60},
		{"2026-04-15", "2027-10-14", 18},
		// A term that stops short of a whole month is rounded down.
		{"2026-01-01", "2026-12-30", 11},
	} {
		got, err := leaseTermFromDates(want.start, want.end)
		if err != nil {
			t.Fatalf("leaseTermFromDates(%s, %s): %v", want.start, want.end, err)
		}
		if got != want.months {
			t.Errorf("%s to %s = %d months, want %d", want.start, want.end, got, want.months)
		}
	}
}

// The end date and the term are two readings of one fact, so sending either
// through its own formula and back must land where it started.
func TestLeaseTermAndEndDateAgree(t *testing.T) {
	const start = "2026-01-01"
	for _, months := range []int{1, 3, 6, 12, 18, 60, 120} {
		end, err := leaseEndFromTerm(start, months)
		if err != nil {
			t.Fatalf("leaseEndFromTerm(%d): %v", months, err)
		}
		back, err := leaseTermFromDates(start, end)
		if err != nil {
			t.Fatalf("leaseTermFromDates(%s): %v", end, err)
		}
		if back != months {
			t.Errorf("%d months ends %s, which reads back as %d months", months, end, back)
		}
	}
}

// The annual rent a lease carries is worked out from its area and rate
// rather than typed beside them — the figure the form previews as "annual
// rent & parking". The service charge is not in it: it reimburses a cost
// and is never shared, and the rent per bill is struck off this.
func TestAnnualRentIsDerivedFromAreaAndRate(t *testing.T) {
	terms := rentScheduleTermsFor(models.Lease{
		AreaSqft:           10172,
		RentRatePerSqft:    1.10,
		ServiceRatePerSqft: 0.20,
		RateBasis:          models.RateBasisMonthly,
		Frequency:          models.RentQuarterly,
	})

	annual := round2(terms.AreaSqft * terms.MonthlyRentRate * 12)
	if annual != 134_270.40 {
		t.Errorf("annual rent and parking = %.2f, want 134270.40", annual)
	}
	// Which is the quarterly rent the schedule bills, four times over.
	if got := rentPerPeriod(annual, models.RentQuarterly); got != 33_567.60 {
		t.Errorf("rent per quarterly bill = %.2f, want 33567.60", got)
	}

	// A rate quoted per year reaches the same annual rent.
	yearly := rentScheduleTermsFor(models.Lease{
		AreaSqft: 10172, RentRatePerSqft: 13.20,
		RateBasis: models.RateBasisAnnual, Frequency: models.RentQuarterly,
	})
	if got := round2(yearly.AreaSqft * yearly.MonthlyRentRate * 12); got != annual {
		t.Errorf("annual-quoted rate gives %.2f a year, want the same %.2f", got, annual)
	}
}

// Occupancy is what the form previews as the share of the building let once
// the lease is signed, and what the register shows against the property.
func TestOccupancyIsLeasedAreaOverLettableArea(t *testing.T) {
	// The form's own example: 20,000 sqft lettable, nothing let yet, a
	// 10,172 sqft lease about to be signed.
	vacant, occupancy := occupancyFor(20_000, 10_172)
	if vacant != 9_828 {
		t.Errorf("vacant area = %.2f, want 9828", vacant)
	}
	if occupancy == nil || round2(*occupancy) != 50.86 {
		t.Errorf("occupancy = %v, want 50.86%%", occupancy)
	}

	// A building let beyond its stated lettable area reads as full rather
	// than as more than full, and has nothing vacant left.
	vacant, occupancy = occupancyFor(1_000, 1_500)
	if vacant != 0 || occupancy == nil || *occupancy != 100 {
		t.Errorf("over-let building: vacant %.2f, occupancy %v, want 0 and 100%%", vacant, occupancy)
	}

	// Without a lettable area occupancy cannot be worked out, and is left
	// unanswered rather than reported as zero.
	if _, occupancy := occupancyFor(0, 500); occupancy != nil {
		t.Errorf("occupancy without a lettable area = %v, want it left unset", *occupancy)
	}
}
