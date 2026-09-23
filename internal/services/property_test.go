package services

import (
	"testing"
	"time"

	"fundmanagementbackend/internal/models"
)

// The lease terms are pure: where a lease stands against a date, and what one
// rent bill carries. Both are pinned here without a database.

func TestLeaseStatusIsInclusiveAtBothEnds(t *testing.T) {
	start, end := "2026-01-01", "2026-12-31"
	cases := []struct {
		day  string
		want string
	}{
		{"2025-12-31", LeaseUpcoming},
		{"2026-01-01", LeaseActive}, // first day counts
		{"2026-06-15", LeaseActive},
		{"2026-12-31", LeaseActive}, // last day counts
		{"2027-01-01", LeaseExpired},
	}
	for _, c := range cases {
		today, _ := time.Parse(dateLayout, c.day)
		if got := leaseStatus(start, end, today); got != c.want {
			t.Errorf("on %s lease %s..%s = %s, want %s", c.day, start, end, got, c.want)
		}
	}
}

func TestRentPerPeriod(t *testing.T) {
	cases := []struct {
		annual    float64
		frequency string
		want      float64
	}{
		{52894.40, models.RentQuarterly, 13223.6},
		{52894.40, models.RentMonthly, 4407.87},
		{52894.40, models.RentSemiAnnual, 26447.2},
		{52894.40, models.RentAnnual, 52894.4},
		{1000, "UNKNOWN", 1000}, // an unrecognised frequency bills the year at once rather than nothing
	}
	for _, c := range cases {
		if got := rentPerPeriod(c.annual, c.frequency); got != c.want {
			t.Errorf("rentPerPeriod(%v, %s) = %v, want %v", c.annual, c.frequency, got, c.want)
		}
	}
}

func TestDecorateValuationVariance(t *testing.T) {
	row := decorateValuation(models.PropertyValuation{
		ValuationDate: "2026-06-30T00:00:00Z",
		PreviousValue: 230_000_000,
		CurrentValue:  240_000_000,
	}, "ABC Commercial Centre")
	if row.ValuationDate != "2026-06-30" {
		t.Fatalf("valuation date = %q, want the plain date", row.ValuationDate)
	}
	if row.VariancePercent == nil || *row.VariancePercent != 4.35 {
		t.Fatalf("variance = %v, want 4.35", row.VariancePercent)
	}

	first := decorateValuation(models.PropertyValuation{CurrentValue: 100}, "New")
	if first.VariancePercent != nil {
		t.Fatalf("a first valuation has no previous value to vary from, got %v", *first.VariancePercent)
	}
}

func TestDecorateRentInvoiceOverdue(t *testing.T) {
	names := map[string]string{"p1": "Salaam 45 Building"}
	propertyID := "p1"
	base := models.Invoice{Customer: "Ulesson", PropertyID: &propertyID, Amount: 13223.6, Paid: 3223.6, DueDate: "2026-09-01"}

	late := decorateRentInvoice(base, names, "2026-09-17")
	if !late.Overdue || late.Outstanding != 10000 || late.PropertyName != "Salaam 45 Building" || late.TenantName != "Ulesson" {
		t.Fatalf("unexpected row %+v", late)
	}

	early := decorateRentInvoice(base, names, "2026-08-31")
	if early.Overdue {
		t.Fatal("an invoice is not overdue before its due date")
	}

	settled := base
	settled.Paid = settled.Amount
	if paid := decorateRentInvoice(settled, names, "2026-12-31"); paid.Overdue || paid.Outstanding != 0 {
		t.Fatalf("a settled invoice is never overdue, got %+v", paid)
	}
}
