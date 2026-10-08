package services

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"fundmanagementbackend/internal/models"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// Financial risk: can the client fund the placement, and do the books support
// where the money comes from? The Accountant prepares the assessment from the
// client's financial evidence; the Finance Manager reviews it. Separate from
// the compliance screening in owner, method and rating — the two together
// give the client's overall risk rating.

// Check outcomes.
const (
	CheckPass = "PASS"
	CheckFail = "FAIL"
	CheckNA   = "NA"
)

// FinancialCheck is one line of the books checklist.
type FinancialCheck struct {
	Key                string `json:"key"`
	Label              string `json:"label"`
	Critical           bool   `json:"critical"`
	Auto               bool   `json:"auto"` // decided from the figures, not by hand
	Status             string `json:"status"`
	Note               string `json:"note"`
	EvidenceDocumentID string `json:"evidence_document_id,omitempty"`
}

// financialChecklist is the ten items every assessment answers. The starred
// ones are critical: a single failure makes the file unsatisfactory.
var financialChecklist = []FinancialCheck{
	{Key: "audited_financials", Label: "Audited financial statements for the last two financial years", Critical: true},
	{Key: "auditor_icpak", Label: "Auditor is ICPAK-registered (name and practising certificate number recorded)", Critical: true},
	{Key: "kra_tcc", Label: "KRA Tax Compliance Certificate valid at period end", Critical: true},
	{Key: "bank_statements", Label: "Bank statements for the funding account covering six months", Critical: true},
	{Key: "source_of_funds", Label: "Source of funds consistent with turnover", Critical: true, Auto: true},
	{Key: "board_resolution", Label: "Board resolution authorising the placement (corporate)"},
	{Key: "related_party", Label: "Related-party transactions disclosed"},
	{Key: "going_concern", Label: "Going concern: no negative equity or material uncertainty", Auto: true},
	{Key: "unexplained_credits", Label: "Unexplained large credits listed and explained"},
	{Key: "ownership_cr12", Label: "Ownership consistent with the CR12"},
}

// FinancialRatios are what the figures say about capacity, each against the
// limit the risk appetite register currently sets.
type FinancialRatios struct {
	PlacementToTurnover    float64 `json:"placement_to_turnover"`
	PlacementToTurnoverMax float64 `json:"placement_to_turnover_max"`
	PlacementToLiquid      float64 `json:"placement_to_liquid_assets"`
	PlacementToLiquidMax   float64 `json:"placement_to_liquid_assets_max"`
	DebtToEquity           float64 `json:"debt_to_equity"`
	DebtToEquityMax        float64 `json:"debt_to_equity_max"`
	CurrentRatio           float64 `json:"current_ratio"`
	CurrentRatioMin        float64 `json:"current_ratio_min"`
	TurnoverTrendPct       float64 `json:"turnover_trend_pct"`
	AssessedCapacity       float64 `json:"assessed_capacity"`
}

// FinancialRiskView is an assessment with its checklist and computed figures.
type FinancialRiskView struct {
	models.FinancialRiskAssessment
	ClientName string           `json:"client_name"`
	Checks     []FinancialCheck `json:"checks"`
	Ratios     FinancialRatios  `json:"ratios"`
	Reasons    []string         `json:"reasons"`
}

/* ---- Lifecycle ---- */

type StartFinancialRiskInput struct {
	PeriodFrom         string  `json:"period_from"`
	PeriodTo           string  `json:"period_to"`
	PlacementAmountRef float64 `json:"placement_amount_ref"`
	Currency           string  `json:"currency"`
}

// StartFinancialRisk opens a draft assessment for a client.
func StartFinancialRisk(actor *models.User, clientID string, input StartFinancialRiskInput) (*FinancialRiskView, error) {
	if _, err := getClientProfile(clientID); err != nil {
		return nil, err
	}
	var open models.FinancialRiskAssessment
	err := DB.Where("client_id = ? AND status = ?", clientID, models.FinancialDraft).First(&open).Error
	if err == nil {
		return nil, Conflict("A draft assessment for this client is already open")
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}
	if input.PlacementAmountRef <= 0 {
		return nil, BadRequest("The placement the assessment is judged against is required")
	}
	periodFrom, err := optionalDate(input.PeriodFrom)
	if err != nil {
		return nil, err
	}
	periodTo, err := optionalDate(input.PeriodTo)
	if err != nil {
		return nil, err
	}
	if periodTo != nil && *periodTo > time.Now().Format(dateLayout) {
		return nil, BadRequest("The period cannot end in the future")
	}

	currency := strings.ToUpper(strings.TrimSpace(input.Currency))
	if currency == "" {
		currency = baseCurrency
	}
	checks, _ := json.Marshal(financialChecklist)

	assessment := models.FinancialRiskAssessment{
		ID:                  uuid.NewString(),
		ClientID:            clientID,
		PeriodFrom:          periodFrom,
		PeriodTo:            periodTo,
		PlacementAmountRef:  input.PlacementAmountRef,
		Currency:            currency,
		Checks:              string(checks),
		Status:              models.FinancialDraft,
		PreparedBy:          actor.ID,
		RiskAppetiteVersion: CurrentRiskAppetiteVersionID(),
	}
	if err := DB.Create(&assessment).Error; err != nil {
		return nil, err
	}

	RecordAudit(actor, AuditModuleRisk, "Started financial risk assessment", assessment.ID,
		fmt.Sprintf("Placement reference %.2f %s", assessment.PlacementAmountRef, currency))
	return viewFinancialRisk(&assessment)
}

// FinancialFiguresInput is the client's accounts as the accountant reads them.
type FinancialFiguresInput struct {
	Turnover           *float64 `json:"turnover"`
	PriorYearTurnover  *float64 `json:"prior_year_turnover"`
	NetAssets          *float64 `json:"net_assets"`
	LiquidAssets       *float64 `json:"liquid_assets"`
	TotalDebt          *float64 `json:"total_debt"`
	Equity             *float64 `json:"equity"`
	CurrentAssets      *float64 `json:"current_assets"`
	CurrentLiabilities *float64 `json:"current_liabilities"`
	PlacementAmountRef *float64 `json:"placement_amount_ref"`
}

// UpdateFinancialFigures records the figures and recomputes the ratios, the
// auto-marked checks and the result.
func UpdateFinancialFigures(actor *models.User, id string, input FinancialFiguresInput) (*FinancialRiskView, error) {
	assessment, err := editableAssessment(id)
	if err != nil {
		return nil, err
	}

	set := func(target *float64, value *float64, label string) error {
		if value == nil {
			return nil
		}
		if *value < 0 {
			return BadRequest(label + " cannot be negative")
		}
		*target = *value
		return nil
	}
	for _, pair := range []struct {
		target *float64
		value  *float64
		label  string
	}{
		{&assessment.Turnover, input.Turnover, "Turnover"},
		{&assessment.PriorYearTurnover, input.PriorYearTurnover, "Prior year turnover"},
		{&assessment.NetAssets, input.NetAssets, "Net assets"},
		{&assessment.LiquidAssets, input.LiquidAssets, "Liquid assets"},
		{&assessment.TotalDebt, input.TotalDebt, "Total debt"},
		{&assessment.CurrentAssets, input.CurrentAssets, "Current assets"},
		{&assessment.CurrentLiabs, input.CurrentLiabilities, "Current liabilities"},
	} {
		if err := set(pair.target, pair.value, pair.label); err != nil {
			return nil, err
		}
	}
	// Equity may be negative — that is exactly what the going-concern check
	// is looking for.
	if input.Equity != nil {
		assessment.Equity = *input.Equity
	}
	if input.PlacementAmountRef != nil {
		if *input.PlacementAmountRef <= 0 {
			return nil, BadRequest("The placement reference must be above zero")
		}
		assessment.PlacementAmountRef = *input.PlacementAmountRef
	}

	applyAutoChecks(assessment)
	if err := DB.Save(assessment).Error; err != nil {
		return nil, err
	}
	return viewFinancialRisk(assessment)
}

// UpdateFinancialChecks records the accountant's answers.
func UpdateFinancialChecks(actor *models.User, id string, updates []FinancialCheck) (*FinancialRiskView, error) {
	assessment, err := editableAssessment(id)
	if err != nil {
		return nil, err
	}
	checks := decodeChecks(assessment.Checks)
	byKey := map[string]int{}
	for i, check := range checks {
		byKey[check.Key] = i
	}

	for _, update := range updates {
		index, ok := byKey[update.Key]
		if !ok {
			return nil, BadRequest("Unknown checklist item " + update.Key)
		}
		status := strings.ToUpper(strings.TrimSpace(update.Status))
		if status != "" && status != CheckPass && status != CheckFail && status != CheckNA {
			return nil, BadRequest("A checklist item is PASS, FAIL or NA")
		}
		// The ratio-driven items follow the figures; the reviewer, not the
		// preparer, is the one who may accept a shortfall.
		if checks[index].Auto && status != "" {
			return nil, BadRequest(checks[index].Label + " follows the figures and cannot be set by hand")
		}
		if status != "" {
			checks[index].Status = status
		}
		if strings.TrimSpace(update.Note) != "" {
			checks[index].Note = strings.TrimSpace(update.Note)
		}
		if strings.TrimSpace(update.EvidenceDocumentID) != "" {
			checks[index].EvidenceDocumentID = strings.TrimSpace(update.EvidenceDocumentID)
		}
	}

	encoded, _ := json.Marshal(checks)
	assessment.Checks = string(encoded)
	applyAutoChecks(assessment)
	if err := DB.Save(assessment).Error; err != nil {
		return nil, err
	}
	return viewFinancialRisk(assessment)
}

// SubmitFinancialRisk hands the assessment to the Finance Manager.
func SubmitFinancialRisk(actor *models.User, id string) (*FinancialRiskView, error) {
	assessment, err := editableAssessment(id)
	if err != nil {
		return nil, err
	}
	checks := decodeChecks(assessment.Checks)
	for _, check := range checks {
		if check.Status == "" {
			return nil, BadRequest("Answer every checklist item before submitting — " + check.Label + " is blank")
		}
		if check.Critical && check.Status == CheckPass && check.EvidenceDocumentID == "" && !check.Auto {
			return nil, BadRequest("Attach the evidence for " + check.Label)
		}
	}
	if assessment.Turnover <= 0 {
		return nil, BadRequest("Record the client's turnover before submitting")
	}

	now := time.Now()
	applyAutoChecks(assessment)
	assessment.Status = models.FinancialSubmitted
	assessment.SubmittedAt = &now
	if err := DB.Save(assessment).Error; err != nil {
		return nil, err
	}

	RecordAudit(actor, AuditModuleRisk, "Submitted financial risk assessment", assessment.ID,
		fmt.Sprintf("Result %s (%s)", assessment.Result, assessment.Rating))
	return viewFinancialRisk(assessment)
}

// ReviewFinancialRisk is the Finance Manager's decision. Only a reviewed
// assessment sets the client's financial rating.
//
// The preparer may review their own work. That separation is not enforced
// here by choice: the firm runs small enough that waiting on a second person
// stops assessments being finished at all. Who prepared it and who reviewed it
// are both recorded on the assessment and in the audit log either way, so the
// fact is still there to be read even though nothing refuses it.
func ReviewFinancialRisk(actor *models.User, id, decision, note string) (*FinancialRiskView, error) {
	var assessment models.FinancialRiskAssessment
	if err := DB.Where("id = ?", id).First(&assessment).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, NotFound("Assessment not found")
		}
		return nil, err
	}
	if assessment.Status != models.FinancialSubmitted {
		return nil, BadRequest("Only a submitted assessment can be reviewed")
	}

	approve := strings.EqualFold(strings.TrimSpace(decision), "APPROVE")
	if !approve && !strings.EqualFold(strings.TrimSpace(decision), "REJECT") {
		return nil, BadRequest("Decision must be APPROVE or REJECT")
	}
	note = strings.TrimSpace(note)
	if !approve && note == "" {
		return nil, BadRequest("Say what must be corrected")
	}
	if approve && assessment.Result == models.FinancialQualified && note == "" {
		return nil, BadRequest("A qualified result needs a note accepting it")
	}

	now := time.Now()
	assessment.ReviewedBy = &actor.ID
	assessment.ReviewedAt = &now
	assessment.ReviewNote = note

	if !approve {
		assessment.Status = models.FinancialRejected
		if err := DB.Save(&assessment).Error; err != nil {
			return nil, err
		}
		RecordAudit(actor, AuditModuleRisk, "Rejected financial risk assessment", assessment.ID, note)
		return viewFinancialRisk(&assessment)
	}

	validity := int(LimitOr(LimitFinancialValidity, 365))
	validUntil, err := addDays(now.Format(dateLayout), validity)
	if err != nil {
		return nil, err
	}
	assessment.Status = models.FinancialReviewed
	assessment.ValidUntil = &validUntil

	err = DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(&models.FinancialRiskAssessment{}).
			Where("client_id = ? AND id <> ? AND superseded_by_id IS NULL", assessment.ClientID, assessment.ID).
			Update("superseded_by_id", assessment.ID).Error; err != nil {
			return err
		}
		return tx.Save(&assessment).Error
	})
	if err != nil {
		return nil, err
	}

	if err := applyFinancialRating(actor, &assessment); err != nil {
		return nil, err
	}
	RecordAudit(actor, AuditModuleRisk, "Reviewed financial risk assessment", assessment.ID,
		fmt.Sprintf("Approved: %s (%s), valid to %s", assessment.Result, assessment.Rating, validUntil))

	// This is the assessment the onboarding process waits on: with it
	// reviewed, a file sitting at that stage goes to legal for approval.
	advanceOnFinancialRiskReviewed(actor, assessment.ClientID)

	return viewFinancialRisk(&assessment)
}

// applyFinancialRating writes the rating onto the client and recomputes the
// overall rating.
func applyFinancialRating(actor *models.User, assessment *models.FinancialRiskAssessment) error {
	profile, err := getClientProfile(assessment.ClientID)
	if err != nil {
		return err
	}
	updates := map[string]any{
		"financial_risk_rating":  assessment.Rating,
		"financial_risk_at":      time.Now(),
		"last_financial_risk_id": assessment.ID,
		"overall_risk_rating":    worseRating(profile.ComplianceRiskRating, assessment.Rating),
	}
	if actor != nil {
		updates["financial_risk_set_by"] = actor.ID
	}
	if err := DB.Model(&models.ClientProfile{}).
		Where("client_id = ?", assessment.ClientID).Updates(updates).Error; err != nil {
		return err
	}

	if assessment.Result == models.FinancialUnsatisfactory {
		raiseKycAlert(profile, "FINANCIAL_RISK_HIGH", "Financial risk assessment",
			fmt.Sprintf("%s: the books-of-accounts assessment is unsatisfactory (%s). New portfolios are blocked until a satisfactory assessment is reviewed.",
				clientDisplayName(*profile), strings.Join(assessmentReasons(assessment), "; ")))
	} else {
		resolveRiskAlerts(assessment.ClientID, "FINANCIAL_RISK_HIGH")
	}
	return nil
}

/* ---- Computation ---- */

// computeRatios reads capacity off the figures, against the current limits.
func computeRatios(assessment *models.FinancialRiskAssessment) FinancialRatios {
	ratios := FinancialRatios{
		PlacementToTurnoverMax: LimitOr(LimitPlacementTurnover, 0.30),
		PlacementToLiquidMax:   LimitOr(LimitPlacementLiquid, 0.50),
		DebtToEquityMax:        LimitOr(LimitDebtToEquity, 2.0),
		CurrentRatioMin:        LimitOr(LimitCurrentRatio, 1.0),
	}
	if assessment.Turnover > 0 {
		ratios.PlacementToTurnover = round4(assessment.PlacementAmountRef / assessment.Turnover)
		ratios.AssessedCapacity = round2(assessment.Turnover * ratios.PlacementToTurnoverMax)
	}
	if assessment.LiquidAssets > 0 {
		ratios.PlacementToLiquid = round4(assessment.PlacementAmountRef / assessment.LiquidAssets)
		capacity := round2(assessment.LiquidAssets * ratios.PlacementToLiquidMax)
		if ratios.AssessedCapacity == 0 || capacity < ratios.AssessedCapacity {
			ratios.AssessedCapacity = capacity
		}
	}
	if assessment.Equity > 0 {
		ratios.DebtToEquity = round4(assessment.TotalDebt / assessment.Equity)
	}
	if assessment.CurrentLiabs > 0 {
		ratios.CurrentRatio = round4(assessment.CurrentAssets / assessment.CurrentLiabs)
	}
	if assessment.PriorYearTurnover > 0 {
		ratios.TurnoverTrendPct = round2((assessment.Turnover - assessment.PriorYearTurnover) / assessment.PriorYearTurnover * 100)
	}
	return ratios
}

// applyAutoChecks marks the items the figures decide, then the result.
func applyAutoChecks(assessment *models.FinancialRiskAssessment) {
	ratios := computeRatios(assessment)
	checks := decodeChecks(assessment.Checks)

	for i := range checks {
		switch checks[i].Key {
		case "source_of_funds":
			// The placement must be proportionate to what the business earns
			// and to what it holds in liquid form.
			switch {
			case assessment.Turnover <= 0:
				checks[i].Status, checks[i].Note = "", "Awaiting turnover"
			case ratios.PlacementToTurnover > ratios.PlacementToTurnoverMax:
				checks[i].Status = CheckFail
				checks[i].Note = fmt.Sprintf("Placement is %.0f%% of turnover; the limit is %.0f%%",
					ratios.PlacementToTurnover*100, ratios.PlacementToTurnoverMax*100)
			case assessment.LiquidAssets > 0 && ratios.PlacementToLiquid > ratios.PlacementToLiquidMax:
				checks[i].Status = CheckFail
				checks[i].Note = fmt.Sprintf("Placement is %.0f%% of liquid assets; the limit is %.0f%%",
					ratios.PlacementToLiquid*100, ratios.PlacementToLiquidMax*100)
			default:
				checks[i].Status = CheckPass
				checks[i].Note = fmt.Sprintf("Placement is %.0f%% of turnover, within the %.0f%% limit",
					ratios.PlacementToTurnover*100, ratios.PlacementToTurnoverMax*100)
			}
		case "going_concern":
			switch {
			case assessment.Equity == 0 && assessment.TotalDebt == 0:
				checks[i].Status, checks[i].Note = "", "Awaiting balance sheet"
			case assessment.Equity <= 0:
				checks[i].Status, checks[i].Note = CheckFail, "Equity is nil or negative"
			case ratios.DebtToEquity > ratios.DebtToEquityMax:
				checks[i].Status = CheckFail
				checks[i].Note = fmt.Sprintf("Debt to equity is %.2f; the limit is %.2f", ratios.DebtToEquity, ratios.DebtToEquityMax)
			case assessment.CurrentLiabs > 0 && ratios.CurrentRatio < ratios.CurrentRatioMin:
				checks[i].Status = CheckFail
				checks[i].Note = fmt.Sprintf("Current ratio is %.2f; the floor is %.2f", ratios.CurrentRatio, ratios.CurrentRatioMin)
			default:
				checks[i].Status, checks[i].Note = CheckPass, "Solvent and within the leverage limits"
			}
		}
	}

	encoded, _ := json.Marshal(checks)
	assessment.Checks = string(encoded)
	assessment.Result, assessment.Rating = gradeAssessment(checks)
}

// gradeAssessment turns the checklist into a result and a rating: one
// critical failure is unsatisfactory; a couple of lesser ones qualify it.
// A failure is decisive as soon as it is recorded, but a pass is not: while
// any item is still blank the assessment has no result yet, so a half-filled
// draft never reads as satisfactory.
func gradeAssessment(checks []FinancialCheck) (string, string) {
	criticalFails, otherFails, unanswered := 0, 0, 0
	for _, check := range checks {
		if check.Status == "" {
			unanswered++
			continue
		}
		if check.Status != CheckFail {
			continue
		}
		if check.Critical {
			criticalFails++
		} else {
			otherFails++
		}
	}
	switch {
	case criticalFails > 0:
		return models.FinancialUnsatisfactory, RatingHigh
	case otherFails > 2:
		return models.FinancialUnsatisfactory, RatingHigh
	case unanswered > 0:
		return "", RatingUnassessed
	case otherFails > 0:
		return models.FinancialQualified, RatingMedium
	default:
		return models.FinancialSatisfactory, RatingLow
	}
}

// assessmentReasons lists what is holding the result down.
func assessmentReasons(assessment *models.FinancialRiskAssessment) []string {
	reasons := []string{}
	for _, check := range decodeChecks(assessment.Checks) {
		if check.Status == CheckFail {
			reason := check.Label
			if check.Note != "" {
				reason += " (" + check.Note + ")"
			}
			reasons = append(reasons, reason)
		}
	}
	return reasons
}

func decodeChecks(encoded string) []FinancialCheck {
	checks := []FinancialCheck{}
	if strings.TrimSpace(encoded) != "" {
		if err := json.Unmarshal([]byte(encoded), &checks); err == nil && len(checks) > 0 {
			return checks
		}
	}
	return append([]FinancialCheck(nil), financialChecklist...)
}

func editableAssessment(id string) (*models.FinancialRiskAssessment, error) {
	var assessment models.FinancialRiskAssessment
	if err := DB.Where("id = ?", id).First(&assessment).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, NotFound("Assessment not found")
		}
		return nil, err
	}
	if assessment.Status != models.FinancialDraft && assessment.Status != models.FinancialRejected {
		return nil, Conflict("A submitted assessment is locked; the reviewer must return it first")
	}
	if assessment.Status == models.FinancialRejected {
		assessment.Status = models.FinancialDraft // a rejection sends it back for correction
	}
	return &assessment, nil
}

/* ---- Reading ---- */

func viewFinancialRisk(assessment *models.FinancialRiskAssessment) (*FinancialRiskView, error) {
	profile, err := getClientProfile(assessment.ClientID)
	if err != nil {
		return nil, err
	}
	normaliseFinancialDates(assessment)
	return &FinancialRiskView{
		FinancialRiskAssessment: *assessment,
		ClientName:              clientDisplayName(*profile),
		Checks:                  decodeChecks(assessment.Checks),
		Ratios:                  computeRatios(assessment),
		Reasons:                 assessmentReasons(assessment),
	}, nil
}

func normaliseFinancialDates(assessment *models.FinancialRiskAssessment) {
	for _, date := range []**string{&assessment.PeriodFrom, &assessment.PeriodTo, &assessment.ValidUntil} {
		if *date != nil {
			trimmed := normaliseDate(**date)
			*date = &trimmed
		}
	}
}

// GetFinancialRisk returns one assessment.
func GetFinancialRisk(id string) (*FinancialRiskView, error) {
	var assessment models.FinancialRiskAssessment
	if err := DB.Where("id = ?", id).First(&assessment).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, NotFound("Assessment not found")
		}
		return nil, err
	}
	return viewFinancialRisk(&assessment)
}

// LatestFinancialRisk is the assessment in force for a client.
func LatestFinancialRisk(clientID string) (*models.FinancialRiskAssessment, error) {
	var assessment models.FinancialRiskAssessment
	err := DB.Where("client_id = ? AND superseded_by_id IS NULL", clientID).
		Order("created_at DESC").First(&assessment).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, err
	}
	normaliseFinancialDates(&assessment)
	return &assessment, nil
}

// ListFinancialRisk returns a client's assessments, or everyone's.
func ListFinancialRisk(clientID, status string) ([]models.FinancialRiskAssessment, error) {
	rows := []models.FinancialRiskAssessment{}
	query := DB.Order("created_at DESC")
	if clientID != "" {
		query = query.Where("client_id = ?", clientID)
	}
	if status != "" {
		query = query.Where("status = ?", strings.ToUpper(status))
	}
	if err := query.Find(&rows).Error; err != nil {
		return nil, err
	}
	for i := range rows {
		normaliseFinancialDates(&rows[i])
	}
	return rows, nil
}

// FinancialQueueRow is one line of the Finance queue.
type FinancialQueueRow struct {
	ClientID         string  `json:"client_id"`
	ClientName       string  `json:"client_name"`
	ClientType       string  `json:"client_type"`
	OnboardingSource string  `json:"onboarding_source"`
	AssessmentID     string  `json:"assessment_id,omitempty"`
	Status           string  `json:"status,omitempty"`
	Result           string  `json:"result,omitempty"`
	Rating           string  `json:"financial_risk_rating"`
	ValidUntil       string  `json:"valid_until,omitempty"`
	AssessedCapacity float64 `json:"assessed_capacity"`
	PlacementTotal   float64 `json:"placement_total"`
	Exceeded         bool    `json:"exceeded"`
	State            string  `json:"state"` // NONE, DRAFT, AWAITING_REVIEW, REJECTED, EXCEEDED, EXPIRING, EXPIRED, CURRENT, BLOCKED
}

// FinancialQueue lists every client with where their assessment stands.
func FinancialQueue(state string) ([]FinancialQueueRow, error) {
	var profiles []models.ClientProfile
	if err := DB.Preload("IndividualDetails").Preload("CorporateDetails").
		Where("onboarding_status <> ?", StatusRejected).Find(&profiles).Error; err != nil {
		return nil, err
	}

	var assessments []models.FinancialRiskAssessment
	if err := DB.Where("superseded_by_id IS NULL").Order("created_at DESC").Find(&assessments).Error; err != nil {
		return nil, err
	}
	latest := map[string]models.FinancialRiskAssessment{}
	for _, assessment := range assessments {
		if _, seen := latest[assessment.ClientID]; !seen {
			latest[assessment.ClientID] = assessment
		}
	}

	type placementRow struct {
		ClientID string  `gorm:"column:client_id"`
		Total    float64 `gorm:"column:total"`
	}
	var placements []placementRow
	if err := DB.Model(&models.Portfolio{}).
		Select("client_id, COALESCE(SUM(placement_amount), 0) AS total").
		Where("status IN ?", []string{PortfolioActive, PortfolioPendingActivation}).
		Group("client_id").Scan(&placements).Error; err != nil {
		return nil, err
	}
	placementByClient := map[string]float64{}
	for _, row := range placements {
		placementByClient[row.ClientID] = row.Total
	}

	today := time.Now().Format(dateLayout)
	want := strings.ToUpper(strings.TrimSpace(state))
	rows := []FinancialQueueRow{}

	for _, profile := range profiles {
		row := FinancialQueueRow{
			ClientID:         profile.ClientID,
			ClientName:       clientDisplayName(profile),
			ClientType:       profile.ClientType,
			OnboardingSource: profile.OnboardingSource,
			Rating:           emptyAs(profile.FinancialRiskRating, RatingUnassessed),
			PlacementTotal:   placementByClient[profile.ClientID],
			State:            "NONE",
		}
		if assessment, ok := latest[profile.ClientID]; ok {
			normaliseFinancialDates(&assessment)
			row.AssessmentID, row.Status, row.Result = assessment.ID, assessment.Status, assessment.Result
			row.AssessedCapacity = computeRatios(&assessment).AssessedCapacity
			row.Exceeded = assessment.Exceeded || row.PlacementTotal > assessment.PlacementAmountRef
			if assessment.ValidUntil != nil {
				row.ValidUntil = *assessment.ValidUntil
			}
			row.State = financialState(assessment, row.Exceeded, today)
		}
		if want != "" && row.State != want {
			continue
		}
		rows = append(rows, row)
	}
	return rows, nil
}

func financialState(assessment models.FinancialRiskAssessment, exceeded bool, today string) string {
	switch {
	case assessment.Status == models.FinancialDraft:
		return "DRAFT"
	case assessment.Status == models.FinancialSubmitted:
		return "AWAITING_REVIEW"
	case assessment.Status == models.FinancialRejected:
		return "REJECTED"
	case assessment.Result == models.FinancialUnsatisfactory:
		return "BLOCKED"
	case assessment.ValidUntil != nil && *assessment.ValidUntil < today:
		return "EXPIRED"
	case exceeded:
		return "EXCEEDED"
	case assessment.ValidUntil != nil && withinDays(*assessment.ValidUntil, today, 60):
		return "EXPIRING"
	default:
		return "CURRENT"
	}
}

func round4(value float64) float64 {
	return float64(int64(value*10000+0.5)) / 10000
}
