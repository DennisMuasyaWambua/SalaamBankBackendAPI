package services

import (
	"strings"
	"testing"
	"time"

	"fundmanagementbackend/internal/models"
)

// The risk appetite register and the screening roll-up decide everything they
// decide from values already in hand, so these tests need no database: the
// limits come from a primed cache and the screening from a struct literal.

// primeLimits loads the limit cache by hand, starting from the statement's own
// figures and overriding whichever codes a test cares about. The timestamp is
// set ahead so the cache never expires mid-run and reaches for a database.
func primeLimits(overrides map[string]float64) {
	values := map[string]models.RiskAppetiteLimit{}
	for _, limit := range limitDefaults {
		values[limit.Code] = limit
	}
	for code, value := range overrides {
		limit := values[code]
		limit.Code, limit.Value = code, f(value)
		values[code] = limit
	}
	limitCache.Lock()
	limitCache.versionID = "test-version"
	limitCache.values = values
	limitCache.loadedAt = time.Now().Add(time.Hour)
	limitCache.Unlock()
}

// withLimits primes the cache for one test and puts the defaults back after.
func withLimits(t *testing.T, overrides map[string]float64) {
	t.Helper()
	primeLimits(overrides)
	t.Cleanup(func() { primeLimits(nil) })
}

func TestMeasurementStatus(t *testing.T) {
	ceiling := models.RiskAppetiteLimit{Operator: models.LimitOperatorLTE, Value: f(5), EarlyWarning: f(4)}
	floor := models.RiskAppetiteLimit{Operator: models.LimitOperatorGTE, Value: f(110), EarlyWarning: f(115)}
	zeroTolerance := models.RiskAppetiteLimit{Operator: models.LimitOperatorEQ, Value: f(0)}
	unset := models.RiskAppetiteLimit{Operator: models.LimitOperatorLTE}

	cases := []struct {
		name  string
		limit models.RiskAppetiteLimit
		value float64
		want  string
	}{
		{"ceiling not approached", ceiling, 3, models.MeasurementWithin},
		{"ceiling at the early warning", ceiling, 4, models.MeasurementEarlyWarning},
		{"ceiling exactly on the limit", ceiling, 5, models.MeasurementEarlyWarning},
		{"ceiling breached", ceiling, 5.01, models.MeasurementBreach},
		{"floor comfortably met", floor, 130, models.MeasurementWithin},
		{"floor at the early warning", floor, 115, models.MeasurementEarlyWarning},
		{"floor breached", floor, 109.99, models.MeasurementBreach},
		{"zero tolerance clean", zeroTolerance, 0, models.MeasurementWithin},
		{"zero tolerance breached by one", zeroTolerance, 1, models.MeasurementBreach},
		{"an unset limit cannot be breached", unset, 9999, models.MeasurementWithin},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := MeasurementStatus(c.limit, c.value); got != c.want {
				t.Fatalf("got %s, want %s", got, c.want)
			}
		})
	}
}

// A gate reads its threshold from the register rather than from a constant,
// so changing the register changes the gate.
func TestLimitValueComesFromTheRegister(t *testing.T) {
	withLimits(t, nil)
	if value, ok := LimitValue(LimitKycCompleteness); !ok || value != 98 {
		t.Fatalf("seeded KYC threshold: got %v (set=%v), want 98", value, ok)
	}

	withLimits(t, map[string]float64{LimitKycCompleteness: 90})
	if value, _ := LimitValue(LimitKycCompleteness); value != 90 {
		t.Fatalf("edited KYC threshold: got %v, want 90", value)
	}
	if got := LimitOr("NO_SUCH_LIMIT", 42); got != 42 {
		t.Fatalf("unknown code should fall back: got %v, want 42", got)
	}
}

/* ---- Screening ---- */

func subject(kind, outcome string, score, sanctions, pep, adverse, watchlist int) models.ScreeningSubject {
	return models.ScreeningSubject{
		ID: "00000000-0000-0000-0000-00000000000" + outcome[:1], SubjectType: kind, Outcome: outcome,
		Score: score, HitsSanctions: sanctions, HitsPEP: pep, HitsAdverseMedia: adverse, HitsWatchlist: watchlist,
	}
}

func TestRollUpScreeningTakesTheWorstSubject(t *testing.T) {
	record := &models.ScreeningRecord{
		Outcome: models.OutcomeGreen, Score: 1,
		Subjects: []models.ScreeningSubject{
			subject(models.SubjectClient, models.OutcomeGreen, 1, 0, 0, 0, 0),
			subject(models.SubjectDirector, models.OutcomeAmber, 6, 0, 1, 2, 0),
		},
	}
	rollUpScreening(record)

	if record.Outcome != models.OutcomeAmber {
		t.Fatalf("outcome: got %s, want AMBER: a director's hit decides the case", record.Outcome)
	}
	if record.Score != 6 {
		t.Fatalf("score: got %d, want 6 (the worst subject's)", record.Score)
	}
	if record.HitsPEP != 1 || record.HitsAdverseMedia != 2 {
		t.Fatalf("hits not totalled: pep=%d adverse=%d", record.HitsPEP, record.HitsAdverseMedia)
	}
	for _, flag := range []string{"PEP", "ADVERSE_MEDIA", "ASSOCIATE_HIT"} {
		if !strings.Contains(record.Flags, flag) {
			t.Fatalf("flags %q missing %s", record.Flags, flag)
		}
	}
	if strings.Contains(record.Flags, "SANCTIONS_HIT") {
		t.Fatalf("flags %q claim a sanctions hit that was not found", record.Flags)
	}
}

// The officer may rate a case worse than its subjects do, because the portal
// sees more than the subject rows carry, and that rating stands.
func TestRollUpScreeningKeepsTheWorseCaseRating(t *testing.T) {
	record := &models.ScreeningRecord{
		Outcome: models.OutcomeRed, Score: 9, ProviderReviewState: models.ReviewNeedsReview,
		Subjects: []models.ScreeningSubject{
			subject(models.SubjectClient, models.OutcomeGreen, 1, 2, 0, 0, 0),
		},
	}
	rollUpScreening(record)

	if record.Outcome != models.OutcomeRed || record.Score != 9 {
		t.Fatalf("the recorded rating was overwritten: %s/%d", record.Outcome, record.Score)
	}
	if !strings.Contains(record.Flags, "SANCTIONS_HIT") {
		t.Fatalf("a RED case with sanctions hits should be flagged: %q", record.Flags)
	}
	if !strings.Contains(record.Flags, "PORTAL_REVIEW_OPEN") {
		t.Fatalf("an open portal review should be flagged: %q", record.Flags)
	}
}

func TestComplianceRatingFor(t *testing.T) {
	completed := models.ScreeningRecord{Status: models.ScreeningCompleted}
	with := func(apply func(r *models.ScreeningRecord)) models.ScreeningRecord {
		record := completed
		apply(&record)
		return record
	}

	cases := []struct {
		name   string
		record models.ScreeningRecord
		want   string
	}{
		{"still being recorded", models.ScreeningRecord{Status: models.ScreeningInProgress, Outcome: models.OutcomeGreen}, RatingUnassessed},
		{"clean", with(func(r *models.ScreeningRecord) { r.Outcome = models.OutcomeGreen }), RatingLow},
		{"inconclusive", with(func(r *models.ScreeningRecord) { r.Outcome = models.OutcomeGrey }), RatingMedium},
		{"possible match", with(func(r *models.ScreeningRecord) { r.Outcome = models.OutcomeAmber }), RatingHigh},
		{"politically exposed", with(func(r *models.ScreeningRecord) { r.Outcome, r.HitsPEP = models.OutcomeGreen, 1 }), RatingHigh},
		{"confirmed match", with(func(r *models.ScreeningRecord) { r.Outcome = models.OutcomeRed }), RatingProhibited},
		{"declined by the officer", with(func(r *models.ScreeningRecord) {
			r.Outcome, r.Decision = models.OutcomeGreen, models.DecisionDeclined
		}), RatingProhibited},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			record := c.record
			if got := complianceRatingFor(&record); got != c.want {
				t.Fatalf("got %s, want %s", got, c.want)
			}
		})
	}
}

// The overall rating is the worse of the two assessments, never an average.
func TestWorseRating(t *testing.T) {
	cases := []struct{ compliance, financial, want string }{
		{RatingLow, RatingLow, RatingLow},
		{RatingLow, RatingMedium, RatingMedium},
		{RatingHigh, RatingLow, RatingHigh},
		{RatingProhibited, RatingLow, RatingProhibited},
		{RatingUnassessed, RatingLow, RatingLow},
		{"", RatingMedium, RatingMedium},
		{"", "", RatingUnassessed},
	}
	for _, c := range cases {
		if got := worseRating(c.compliance, c.financial); got != c.want {
			t.Fatalf("worseRating(%q, %q): got %s, want %s", c.compliance, c.financial, got, c.want)
		}
	}
}

func TestScreeningState(t *testing.T) {
	const today = "2026-09-22"
	until := func(date string) *string { return &date }

	cases := []struct {
		name   string
		record models.ScreeningRecord
		want   string
	}{
		{"open", models.ScreeningRecord{Status: models.ScreeningInProgress}, "IN_PROGRESS"},
		{"confirmed match", models.ScreeningRecord{Status: models.ScreeningCompleted, Outcome: models.OutcomeRed}, "BLOCKED"},
		{"directors changed", models.ScreeningRecord{Status: models.ScreeningCompleted, Stale: true, Decision: models.DecisionCleared}, "STALE"},
		{"awaiting a decision", models.ScreeningRecord{Status: models.ScreeningCompleted, Outcome: models.OutcomeGreen}, "NEEDS_DECISION"},
		{"lapsed", models.ScreeningRecord{Status: models.ScreeningCompleted, Decision: models.DecisionCleared, ValidUntil: until("2026-09-21")}, "EXPIRED"},
		{"lapsing", models.ScreeningRecord{Status: models.ScreeningCompleted, Decision: models.DecisionCleared, ValidUntil: until("2026-10-10")}, "EXPIRING"},
		{"current", models.ScreeningRecord{Status: models.ScreeningCompleted, Decision: models.DecisionCleared, ValidUntil: until("2026-12-20")}, "CURRENT"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := screeningState(c.record, today, 30); got != c.want {
				t.Fatalf("got %s, want %s", got, c.want)
			}
		})
	}
}

// The portal writes its review state in prose. Whatever it says, an open
// review must never be read as closed.
func TestMatchReviewState(t *testing.T) {
	cases := map[string]string{
		"Closed":        models.ReviewClosed,
		"closed - done": models.ReviewClosed,
		"Needs Review":  models.ReviewNeedsReview,
		"need review":   models.ReviewNeedsReview,
		"Open":          models.ReviewOpen,
		"":              models.ReviewOpen,
		"anything else": models.ReviewOpen,
	}
	for value, want := range cases {
		if got := matchReviewState(value); got != want {
			t.Fatalf("matchReviewState(%q): got %s, want %s", value, got, want)
		}
	}
}

/* ---- The portal subject sheet ---- */

func corporateWithDirectors() *models.ClientProfile {
	return &models.ClientProfile{
		ClientID: "c9", ClientType: ClientTypeCorporate, OnboardingSource: OnboardingSourceNew,
		CorporateDetails: &models.ClientCorporateDetail{
			CorporateID: "corp9", CompanyName: "Rafiki Traders Limited",
			RegistrationNumber: str("PVT-1234"), KRAPIN: str("P051234567X"),
			DateOfIncorporation: str("2014-03-01"), PlaceOfIncorporation: "Kenya",
			BeneficialOwners: []models.CorporateBeneficialOwner{
				{OwnerID: "own1", FullLegalName: "Amina Yusuf", Nationality: "Kenyan",
					KRAPIN: "A00112233B", IDPassportNumber: "31234567", DateOfBirth: str("1980-02-02")},
				{OwnerID: "own2", FullLegalName: "Brian Otieno", Nationality: "Kenyan"},
			},
		},
	}
}

func TestSubjectSheetCoversTheEntityAndEveryDirector(t *testing.T) {
	profile := corporateWithDirectors()
	subjects := buildScreeningSubjects("rec1", profile)
	if len(subjects) != 3 {
		t.Fatalf("subjects: got %d, want 3 (the company and two directors)", len(subjects))
	}

	sheet := subjectSheet(profile, subjects)
	if sheet[0].EntityType != "Organization" || sheet[0].RegistrationNo != "PVT-1234" {
		t.Fatalf("the company row is wrong: %+v", sheet[0])
	}
	if sheet[0].Incorporated != "2014-03-01" || sheet[0].Country != "Kenya" {
		t.Fatalf("incorporation details missing from the company row: %+v", sheet[0])
	}
	if sheet[1].EntityType != "Individual" || sheet[1].IDNumber != "31234567" || sheet[1].DateOfBirth != "1980-02-02" {
		t.Fatalf("the director row should carry what a search needs: %+v", sheet[1])
	}
	if sheet[2].EntityName != "Brian Otieno" {
		t.Fatalf("second director: got %q", sheet[2].EntityName)
	}
}

/* ---- Date helpers the validity windows lean on ---- */

func TestValidityDateHelpers(t *testing.T) {
	if got, err := addDays("2026-09-22", 90); err != nil || got != "2026-12-21" {
		t.Fatalf("addDays: got %q (%v), want 2026-12-21", got, err)
	}
	if _, err := addDays("22/09/2026", 1); err == nil {
		t.Fatal("addDays should refuse a date that is not YYYY-MM-DD")
	}
	if !withinDays("2026-10-10", "2026-09-22", 30) {
		t.Fatal("a date 18 days out is within 30 days")
	}
	if withinDays("2026-12-01", "2026-09-22", 30) {
		t.Fatal("a date 70 days out is not within 30 days")
	}
	if got := daysBetween("2026-09-20", "2026-09-22"); got != -2 {
		t.Fatalf("daysBetween should go negative once the date has passed: got %d", got)
	}
}
