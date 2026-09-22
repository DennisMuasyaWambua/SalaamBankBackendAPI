package services

import (
	"strings"
	"testing"

	"fundmanagementbackend/internal/models"
)

// The financial assessment is arithmetic over the figures the accountant
// keyed, judged against limits from the risk appetite register. Both are in
// memory, so none of this needs a database.

// solvent is a client whose books comfortably support a 5m placement.
func solvent() *models.FinancialRiskAssessment {
	return &models.FinancialRiskAssessment{
		PlacementAmountRef: 5_000_000,
		Turnover:           60_000_000,
		PriorYearTurnover:  50_000_000,
		LiquidAssets:       30_000_000,
		TotalDebt:          12_000_000,
		Equity:             40_000_000,
		CurrentAssets:      24_000_000,
		CurrentLiabs:       12_000_000,
	}
}

func TestComputeRatiosReadsItsLimitsFromTheRegister(t *testing.T) {
	withLimits(t, nil)

	ratios := computeRatios(solvent())
	if ratios.PlacementToTurnover != 0.0833 {
		t.Fatalf("placement to turnover: got %v, want 0.0833", ratios.PlacementToTurnover)
	}
	if ratios.DebtToEquity != 0.3 || ratios.CurrentRatio != 2 {
		t.Fatalf("leverage figures wrong: D/E %v, current %v", ratios.DebtToEquity, ratios.CurrentRatio)
	}
	if ratios.TurnoverTrendPct != 20 {
		t.Fatalf("turnover trend: got %v%%, want 20%%", ratios.TurnoverTrendPct)
	}
	// Capacity is the tighter of 30 % of turnover (18m) and 50 % of liquid
	// assets (15m).
	if ratios.AssessedCapacity != 15_000_000 {
		t.Fatalf("assessed capacity: got %v, want 15000000", ratios.AssessedCapacity)
	}

	// Tighten the register and the same books yield a smaller capacity.
	withLimits(t, map[string]float64{LimitPlacementLiquid: 0.20})
	if got := computeRatios(solvent()).AssessedCapacity; got != 6_000_000 {
		t.Fatalf("capacity after tightening the liquidity limit: got %v, want 6000000", got)
	}
}

func TestComputeRatiosLeavesMissingFiguresAtZero(t *testing.T) {
	withLimits(t, nil)

	ratios := computeRatios(&models.FinancialRiskAssessment{PlacementAmountRef: 1_000_000})
	if ratios.PlacementToTurnover != 0 || ratios.AssessedCapacity != 0 || ratios.CurrentRatio != 0 {
		t.Fatalf("an empty set of books should divide by nothing: %+v", ratios)
	}
	if ratios.PlacementToTurnoverMax == 0 {
		t.Fatal("the limits themselves should still be reported")
	}
}

func statusOf(checks []FinancialCheck, key string) FinancialCheck {
	for _, check := range checks {
		if check.Key == key {
			return check
		}
	}
	return FinancialCheck{}
}

func TestApplyAutoChecksMarksWhatTheFiguresDecide(t *testing.T) {
	withLimits(t, nil)

	assessment := solvent()
	applyAutoChecks(assessment)
	checks := decodeChecks(assessment.Checks)

	if got := statusOf(checks, "source_of_funds"); got.Status != CheckPass {
		t.Fatalf("source of funds: got %q (%s), want PASS", got.Status, got.Note)
	}
	if got := statusOf(checks, "going_concern"); got.Status != CheckPass {
		t.Fatalf("going concern: got %q (%s), want PASS", got.Status, got.Note)
	}
	// The hand-marked items are still blank, so there is no verdict yet.
	if assessment.Result != "" || assessment.Rating != RatingUnassessed {
		t.Fatalf("a half-filled draft should have no result: got %q/%s", assessment.Result, assessment.Rating)
	}
}

func TestApplyAutoChecksFailsAnOversizedPlacement(t *testing.T) {
	withLimits(t, nil)

	assessment := solvent()
	assessment.PlacementAmountRef = 40_000_000 // two thirds of turnover
	applyAutoChecks(assessment)

	check := statusOf(decodeChecks(assessment.Checks), "source_of_funds")
	if check.Status != CheckFail {
		t.Fatalf("source of funds: got %q, want FAIL", check.Status)
	}
	if !strings.Contains(check.Note, "limit is 30%") {
		t.Fatalf("the note should name the limit it broke: %q", check.Note)
	}
	// source_of_funds is critical, so one failure condemns the file.
	if assessment.Result != models.FinancialUnsatisfactory || assessment.Rating != RatingHigh {
		t.Fatalf("got %s/%s, want UNSATISFACTORY/HIGH", assessment.Result, assessment.Rating)
	}
}

func TestApplyAutoChecksFailsNegativeEquity(t *testing.T) {
	withLimits(t, nil)

	assessment := solvent()
	assessment.Equity = -1
	applyAutoChecks(assessment)

	check := statusOf(decodeChecks(assessment.Checks), "going_concern")
	if check.Status != CheckFail || !strings.Contains(check.Note, "Equity") {
		t.Fatalf("going concern: got %q (%s), want a FAIL naming equity", check.Status, check.Note)
	}
}

// An auto item with nothing to go on stays blank rather than guessing.
func TestApplyAutoChecksWaitsForTheFigures(t *testing.T) {
	withLimits(t, nil)

	assessment := &models.FinancialRiskAssessment{PlacementAmountRef: 1_000_000}
	applyAutoChecks(assessment)
	checks := decodeChecks(assessment.Checks)

	if got := statusOf(checks, "source_of_funds"); got.Status != "" || got.Note != "Awaiting turnover" {
		t.Fatalf("source of funds: got %q (%s), want blank and awaiting turnover", got.Status, got.Note)
	}
	if got := statusOf(checks, "going_concern"); got.Status != "" || got.Note != "Awaiting balance sheet" {
		t.Fatalf("going concern: got %q (%s), want blank and awaiting the balance sheet", got.Status, got.Note)
	}
}

func TestGradeAssessment(t *testing.T) {
	checklist := func(statuses map[string]string) []FinancialCheck {
		checks := append([]FinancialCheck(nil), financialChecklist...)
		for i := range checks {
			if status, ok := statuses[checks[i].Key]; ok {
				checks[i].Status = status
				continue
			}
			checks[i].Status = CheckPass
		}
		return checks
	}

	cases := []struct {
		name           string
		checks         []FinancialCheck
		result, rating string
	}{
		{"everything answered and passing", checklist(nil), models.FinancialSatisfactory, RatingLow},
		{"one critical failure condemns the file",
			checklist(map[string]string{"kra_tcc": CheckFail}), models.FinancialUnsatisfactory, RatingHigh},
		{"one lesser failure qualifies it",
			checklist(map[string]string{"related_party": CheckFail}), models.FinancialQualified, RatingMedium},
		{"two lesser failures still qualify it",
			checklist(map[string]string{"related_party": CheckFail, "unexplained_credits": CheckFail}),
			models.FinancialQualified, RatingMedium},
		{"three lesser failures condemn it",
			checklist(map[string]string{"related_party": CheckFail, "unexplained_credits": CheckFail, "board_resolution": CheckFail}),
			models.FinancialUnsatisfactory, RatingHigh},
		{"not applicable is not a failure",
			checklist(map[string]string{"board_resolution": CheckNA}), models.FinancialSatisfactory, RatingLow},
		{"nothing answered yet", make([]FinancialCheck, 3), "", RatingUnassessed},
		{"a recorded failure is decisive before the rest is filled in",
			[]FinancialCheck{{Key: "kra_tcc", Critical: true, Status: CheckFail}, {Key: "related_party"}},
			models.FinancialUnsatisfactory, RatingHigh},
		{"passes do not add up to a verdict while an item is blank",
			[]FinancialCheck{{Key: "kra_tcc", Critical: true, Status: CheckPass}, {Key: "related_party"}},
			"", RatingUnassessed},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			result, rating := gradeAssessment(c.checks)
			if result != c.result || rating != c.rating {
				t.Fatalf("got %q/%s, want %q/%s", result, rating, c.result, c.rating)
			}
		})
	}
}

func TestFinancialState(t *testing.T) {
	const today = "2026-09-22"
	until := func(date string) *string { return &date }
	reviewed := func(apply func(a *models.FinancialRiskAssessment)) models.FinancialRiskAssessment {
		assessment := models.FinancialRiskAssessment{
			Status: models.FinancialReviewed, Result: models.FinancialSatisfactory,
			ValidUntil: until("2027-09-22"),
		}
		apply(&assessment)
		return assessment
	}

	cases := []struct {
		name       string
		assessment models.FinancialRiskAssessment
		exceeded   bool
		want       string
	}{
		{"being prepared", models.FinancialRiskAssessment{Status: models.FinancialDraft}, false, "DRAFT"},
		{"with the reviewer", models.FinancialRiskAssessment{Status: models.FinancialSubmitted}, false, "AWAITING_REVIEW"},
		{"sent back", models.FinancialRiskAssessment{Status: models.FinancialRejected}, false, "REJECTED"},
		{"condemned", reviewed(func(a *models.FinancialRiskAssessment) { a.Result = models.FinancialUnsatisfactory }), false, "BLOCKED"},
		{"lapsed", reviewed(func(a *models.FinancialRiskAssessment) { a.ValidUntil = until("2026-09-21") }), false, "EXPIRED"},
		{"outgrown by the placement", reviewed(func(a *models.FinancialRiskAssessment) {}), true, "EXCEEDED"},
		{"lapsing", reviewed(func(a *models.FinancialRiskAssessment) { a.ValidUntil = until("2026-10-20") }), false, "EXPIRING"},
		{"current", reviewed(func(a *models.FinancialRiskAssessment) {}), false, "CURRENT"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := financialState(c.assessment, c.exceeded, today); got != c.want {
				t.Fatalf("got %s, want %s", got, c.want)
			}
		})
	}
}

// A corporate is always assessed. An individual only once the placement is
// large enough for the register to ask for it, and a historical client never.
func TestFinancialAssessmentRequired(t *testing.T) {
	withLimits(t, nil)

	corporate := &models.ClientProfile{ClientType: ClientTypeCorporate, OnboardingSource: OnboardingSourceNew}
	individual := &models.ClientProfile{ClientType: ClientTypeIndividual, OnboardingSource: OnboardingSourceNew}
	historical := &models.ClientProfile{ClientType: ClientTypeCorporate, OnboardingSource: OnboardingSourceHardCopy}

	if !financialAssessmentRequired(corporate, 1_000) {
		t.Fatal("a corporate is assessed whatever the placement")
	}
	if financialAssessmentRequired(individual, 4_999_999) {
		t.Fatal("an individual below the floor needs no assessment")
	}
	if !financialAssessmentRequired(individual, 5_000_000) {
		t.Fatal("an individual at the floor needs one")
	}
	if financialAssessmentRequired(historical, 100_000_000) {
		t.Fatal("a historical client is outside the gate entirely")
	}

	// Lower the floor in the register and smaller placements start to qualify.
	withLimits(t, map[string]float64{LimitFinancialGateFloor: 1_000_000})
	if !financialAssessmentRequired(individual, 1_000_000) {
		t.Fatal("the floor should come from the register, not from a constant")
	}
}

func TestDecodeChecksFallsBackToTheChecklist(t *testing.T) {
	if got := len(decodeChecks("")); got != len(financialChecklist) {
		t.Fatalf("an unanswered assessment should start from the full checklist: got %d items", got)
	}
	if got := len(decodeChecks("not json")); got != len(financialChecklist) {
		t.Fatalf("unreadable checks should fall back to the checklist: got %d items", got)
	}
	critical := 0
	for _, check := range decodeChecks("") {
		if check.Critical {
			critical++
		}
	}
	if critical != 5 {
		t.Fatalf("critical items: got %d, want 5", critical)
	}
}
