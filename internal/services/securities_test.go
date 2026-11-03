package services

// The rules the security master enforces, as far as they can be tested
// without a database: what an instrument needs before it can be approved,
// what counts as a change of terms, and what makes one tradeable.

import (
	"strings"
	"testing"

	"fundmanagementbackend/internal/models"
)

func rate(value float64) *float64 { return &value }
func count(value int) *int        { return &value }

// A sukuk that pays twice a year, fully specified.
func datedSukuk() models.Security {
	return models.Security{
		Code:                  "SK-SIBK-01",
		Name:                  "SIBK Sukuk 2031",
		AssetClassCode:        "SUKUK",
		InstrumentType:        models.InstrumentSukuk,
		Currency:              "KES",
		FaceValue:             rate(50000000),
		ProfitRatePct:         rate(12.5),
		DistributionFrequency: count(2),
		DayCountConvention:    "ACT_365",
		PriceQuotation:        models.QuotationPctPar,
		UniverseStatus:        models.UniversePending,
		ShariahStatus:         models.ShariahApproved,
	}
}

// Both gates have to pass. A commercially approved instrument that fails the
// Shariah screen is not tradeable, and neither is a Shariah-approved one the
// firm has not admitted to its universe.
func TestTradeableNeedsBothGates(t *testing.T) {
	cases := []struct {
		universe, shariah string
		want              bool
	}{
		{models.UniverseApproved, models.ShariahApproved, true},
		{models.UniverseApproved, models.ShariahUnderReview, false},
		{models.UniverseApproved, models.ShariahExcluded, false},
		{models.UniversePending, models.ShariahApproved, false},
		{models.UniverseSuspended, models.ShariahApproved, false},
		{models.UniverseRetired, models.ShariahApproved, false},
	}
	for _, c := range cases {
		security := models.Security{UniverseStatus: c.universe, ShariahStatus: c.shariah}
		if got := security.Tradeable(); got != c.want {
			t.Errorf("Tradeable(%s, %s) = %v, want %v", c.universe, c.shariah, got, c.want)
		}
	}
}

func TestDatedOnlyWhenItPays(t *testing.T) {
	if (models.Security{}).Dated() {
		t.Error("an instrument with no distribution frequency is not dated")
	}
	if (models.Security{DistributionFrequency: count(0)}).Dated() {
		t.Error("zero distributions a year is not dated")
	}
	if !(models.Security{DistributionFrequency: count(2)}).Dated() {
		t.Error("two distributions a year is dated")
	}
}

// Terms are required at approval rather than at capture: an instrument can be
// put on the master while its terms are being confirmed, but it cannot be
// traded until they are, because the accrual engine has no defaults.
func TestApprovalRequiresTheTermsAnAccrualNeeds(t *testing.T) {
	if err := requireTermsForAccrual(datedSukuk()); err != nil {
		t.Errorf("a fully specified sukuk should be approvable: %v", err)
	}

	// An instrument that pays nothing needs none of them.
	cash := models.Security{Code: "CASH-KES", InstrumentType: models.InstrumentCash}
	if err := requireTermsForAccrual(cash); err != nil {
		t.Errorf("a cash line needs no accrual terms: %v", err)
	}

	cases := []struct {
		name    string
		mutate  func(*models.Security)
		wantHas string
	}{
		{"no day count", func(s *models.Security) { s.DayCountConvention = "" }, "day-count convention"},
		{"no rate", func(s *models.Security) { s.ProfitRatePct = nil }, "profit rate"},
		{"no face value", func(s *models.Security) { s.FaceValue = nil }, "face value"},
		{"zero face value", func(s *models.Security) { s.FaceValue = rate(0) }, "face value"},
	}
	for _, c := range cases {
		security := datedSukuk()
		c.mutate(&security)
		err := requireTermsForAccrual(security)
		if err == nil {
			t.Errorf("%s: approval should be refused", c.name)
			continue
		}
		if !strings.Contains(err.Error(), c.wantHas) {
			t.Errorf("%s: error %q should mention %q", c.name, err.Error(), c.wantHas)
		}
	}
}

// Amending terms withdraws an approval, so what counts as a change of terms
// is the thing that decides it. A corrected spelling must not; a moved
// maturity must.
func TestDescribeTermChanges(t *testing.T) {
	before := datedSukuk()

	unchanged := before
	if changes := describeTermChanges(before, unchanged); len(changes) != 0 {
		t.Errorf("an identical record reports changes: %v", changes)
	}

	// The name is not a term: correcting it leaves an approval standing.
	renamed := before
	renamed.Name = "SIBK Sukuk 2031 (Series A)"
	if changes := describeTermChanges(before, renamed); len(changes) != 0 {
		t.Errorf("renaming is not a change of terms: %v", changes)
	}

	cases := []struct {
		name    string
		mutate  func(*models.Security)
		wantHas string
	}{
		{"rate", func(s *models.Security) { s.ProfitRatePct = rate(13) }, "profit rate"},
		{"face value", func(s *models.Security) { s.FaceValue = rate(60000000) }, "face value"},
		{"maturity", func(s *models.Security) { m := "2032-03-31"; s.MaturityDate = &m }, "maturity"},
		{"currency", func(s *models.Security) { s.Currency = "USD" }, "currency"},
		{"day count", func(s *models.Security) { s.DayCountConvention = "ACT_360" }, "day count"},
		{"asset class", func(s *models.Security) { s.AssetClassCode = "CASH" }, "asset class"},
		{"quotation", func(s *models.Security) { s.PriceQuotation = models.QuotationUnit }, "quotation"},
		{"withholding", func(s *models.Security) { s.WithholdingRatePct = 15 }, "withholding"},
		{"frequency", func(s *models.Security) { s.DistributionFrequency = count(4) }, "distribution frequency"},
		{"issuer", func(s *models.Security) { s.IssuerID = "another-issuer" }, "issuer"},
		{"instrument type", func(s *models.Security) { s.InstrumentType = models.InstrumentUnitTrust }, "instrument type"},
		{"IFRS", func(s *models.Security) { s.IFRSClassification = models.IFRSAmortisedCost }, "IFRS"},
	}
	for _, c := range cases {
		after := before
		c.mutate(&after)
		changes := describeTermChanges(before, after)
		if len(changes) == 0 {
			t.Errorf("%s: should be reported as a change of terms", c.name)
			continue
		}
		if !strings.Contains(strings.Join(changes, "; "), c.wantHas) {
			t.Errorf("%s: changes %v should mention %q", c.name, changes, c.wantHas)
		}
	}
}

// Setting a term that was unset, and clearing one that was set, both count —
// a maturity removed is as much a change as a maturity moved.
func TestDescribeTermChangesHandlesUnsetTerms(t *testing.T) {
	withMaturity := datedSukuk()
	maturity := "2031-03-31"
	withMaturity.MaturityDate = &maturity

	without := datedSukuk()

	if changes := describeTermChanges(without, withMaturity); len(changes) == 0 {
		t.Error("setting a maturity that was unset is a change")
	}
	if changes := describeTermChanges(withMaturity, without); len(changes) == 0 {
		t.Error("clearing a maturity that was set is a change")
	}

	// A date read back as a timestamp is the same date, not a change.
	asTimestamp := withMaturity
	stamped := "2031-03-31T00:00:00Z"
	asTimestamp.MaturityDate = &stamped
	if changes := describeTermChanges(withMaturity, asTimestamp); len(changes) != 0 {
		t.Errorf("the same date in timestamp form is not a change: %v", changes)
	}
}

func TestCountryCodeFallsBackToKenya(t *testing.T) {
	cases := map[string]string{
		"":      "KE",
		"ke":    "KE",
		" ae ":  "AE",
		"KENYA": "KE", // not two letters, so not a country code
		"X":     "KE",
	}
	for input, want := range cases {
		if got := countryOr(input); got != want {
			t.Errorf("countryOr(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestPointerComparisonHelpers(t *testing.T) {
	if !sameFloat(nil, nil) {
		t.Error("two unset floats are the same")
	}
	if sameFloat(rate(1), nil) || sameFloat(nil, rate(1)) {
		t.Error("set and unset are not the same")
	}
	if !sameFloat(rate(1.5), rate(1.5)) {
		t.Error("equal floats are the same")
	}

	if !sameInt(nil, nil) || sameInt(count(1), nil) || !sameInt(count(2), count(2)) {
		t.Error("sameInt disagrees with itself")
	}

	iso, stamped := "2026-03-31", "2026-03-31T00:00:00Z"
	if !sameDate(&iso, &stamped) {
		t.Error("the same date in two shapes is the same date")
	}
	other := "2026-04-01"
	if sameDate(&iso, &other) {
		t.Error("different dates are not the same")
	}
}
