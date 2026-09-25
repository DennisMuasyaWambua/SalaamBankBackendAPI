package services

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"fundmanagementbackend/internal/models"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// The portfolio gate. One function decides whether a client may have a
// portfolio activated, and the wizard and the API both call it — the server
// never trusts the screen's answer.
//
// A client onboarded through the system must have a complete KYC file, a
// cleared and current compliance screening and, where the financial gate
// applies, a reviewed books assessment. A historical client is outside the
// gate entirely: KYC at today's standard was not a requirement when they were
// taken on, so their file is monitored rather than enforced.

// Eligibility states, in the order the wizard shows them.
const (
	EligibilityEligible       = "ELIGIBLE"
	EligibilityLegacy         = "LEGACY"
	EligibilityNeedsOverride  = "NEEDS_OVERRIDE"
	EligibilityNeedsScreening = "NEEDS_COMPLIANCE_SCREENING"
	EligibilityNeedsDecision  = "NEEDS_COMPLIANCE_DECISION"
	EligibilityNeedsFinancial = "NEEDS_FINANCIAL_ASSESSMENT"
	EligibilityBlocked        = "BLOCKED"
)

// Error codes the API returns so a caller can act on the reason.
const (
	CodeKycBelowThreshold = "KYC_BELOW_THRESHOLD"
	CodeScreeningRequired = "COMPLIANCE_SCREENING_REQUIRED"
	CodeScreeningBlocked  = "COMPLIANCE_BLOCKED"
	CodeFinancialRequired = "FINANCIAL_ASSESSMENT_REQUIRED"
	CodeFinancialBlocked  = "FINANCIAL_BLOCKED"
	CodeClientNotActive   = "CLIENT_NOT_ACTIVE"
	CodeClientProhibited  = "CLIENT_PROHIBITED"
)

// KycSummary is the completeness half of the panel.
type KycSummary struct {
	Score       float64  `json:"score"`
	Threshold   float64  `json:"threshold"`
	Status      string   `json:"status"`
	Outstanding []string `json:"outstanding"`
	Met         bool     `json:"met"`
}

// ComplianceSummary is where the screening stands.
type ComplianceSummary struct {
	ScreeningID string `json:"screening_id,omitempty"`
	Outcome     string `json:"outcome,omitempty"`
	Score       int    `json:"score"`
	Decision    string `json:"decision,omitempty"`
	ReviewState string `json:"provider_review_state,omitempty"`
	ValidUntil  string `json:"valid_until,omitempty"`
	Stale       bool   `json:"stale"`
	Rating      string `json:"rating"`
	State       string `json:"state"`
	Met         bool   `json:"met"`
}

// FinancialSummary is where the books assessment stands, against the
// placement being contemplated.
type FinancialSummary struct {
	AssessmentID     string  `json:"assessment_id,omitempty"`
	Result           string  `json:"result,omitempty"`
	Rating           string  `json:"rating"`
	ValidUntil       string  `json:"valid_until,omitempty"`
	AssessedCapacity float64 `json:"assessed_capacity"`
	Placement        float64 `json:"placement"`
	Exceeded         bool    `json:"exceeded"`
	Required         bool    `json:"required"`
	State            string  `json:"state"`
	Met              bool    `json:"met"`
}

// Eligibility is the whole panel: the three rows and the verdict.
type Eligibility struct {
	ClientID              string               `json:"client_id"`
	ClientName            string               `json:"client_name"`
	ClientType            string               `json:"client_type"`
	OnboardingSource      string               `json:"onboarding_source"`
	OnboardingStatus      string               `json:"onboarding_status"`
	Eligible              bool                 `json:"eligible"`
	State                 string               `json:"state"`
	Reason                string               `json:"reason,omitempty"`
	Code                  string               `json:"code,omitempty"`
	Advisory              bool                 `json:"advisory"` // the rows are shown but not enforced
	KYC                   KycSummary           `json:"kyc"`
	Compliance            ComplianceSummary    `json:"compliance"`
	Financial             FinancialSummary     `json:"financial"`
	OverallRating         string               `json:"overall_risk_rating"`
	Exception             *models.KycException `json:"kyc_exception,omitempty"`
	RiskAppetiteVersionID string               `json:"risk_appetite_version_id"`
}

// CheckPortfolioEligibility scores a client against the gate for a given
// placement. Pass 0 for the placement when no particular amount is in view.
func CheckPortfolioEligibility(clientID string, placement float64) (*Eligibility, error) {
	profile, err := loadClient(DB, clientID)
	if err != nil {
		return nil, err
	}
	return evaluateEligibility(profile, placement)
}

func evaluateEligibility(profile *models.ClientProfile, placement float64) (*Eligibility, error) {
	today := time.Now()
	assessment := AssessKyc(profile, today)
	threshold := LimitOr(LimitKycCompleteness, KycApprovalThreshold)

	result := &Eligibility{
		ClientID:              profile.ClientID,
		ClientName:            clientDisplayName(*profile),
		ClientType:            profile.ClientType,
		OnboardingSource:      profile.OnboardingSource,
		OnboardingStatus:      profile.OnboardingStatus,
		OverallRating:         emptyAs(profile.OverallRiskRating, RatingUnassessed),
		RiskAppetiteVersionID: CurrentRiskAppetiteVersionID(),
		KYC: KycSummary{
			Score:       assessment.Score,
			Threshold:   threshold,
			Status:      assessment.Status,
			Outstanding: assessment.Outstanding,
			Met:         assessment.Score >= threshold,
		},
	}

	// The compliance and financial rows are filled for everyone — a legacy
	// client's file is shown, just not enforced.
	if err := fillComplianceSummary(result, profile, today); err != nil {
		return nil, err
	}
	if err := fillFinancialSummary(result, profile, placement); err != nil {
		return nil, err
	}

	exception, err := activeException(profile.ClientID)
	if err != nil {
		return nil, err
	}
	result.Exception = exception

	// Rule 1 applies to everyone: the client must have been approved.
	if profile.OnboardingStatus != StatusActive {
		result.State, result.Code = EligibilityBlocked, CodeClientNotActive
		result.Reason = "The client is " + strings.ToLower(profile.OnboardingStatus) + "; only an approved client can hold a portfolio"
		return result, nil
	}

	// A confirmed sanctions hit stops everyone, historical or not.
	if result.Compliance.Outcome == models.OutcomeRed || result.Compliance.Decision == models.DecisionDeclined ||
		profile.ComplianceRiskRating == RatingProhibited {
		result.State, result.Code = EligibilityBlocked, CodeScreeningBlocked
		result.Reason = "Compliance screening returned RED — a portfolio cannot be activated and there is no override"
		return result, nil
	}

	// Rule 0: a historical client is outside the gate.
	if profile.OnboardingSource == OnboardingSourceHardCopy {
		result.Eligible, result.State, result.Advisory = true, EligibilityLegacy, true
		result.Reason = fmt.Sprintf("Historical client — no KYC precondition. KYC %.1f%% is informational; the file is monitored.", assessment.Score)
		return result, nil
	}

	// An approved override carries the client past a file that is not yet
	// complete: the KYC score, and a screening still outstanding. It never
	// carries a RED or declined screening — that is refused above, before this
	// runs, and no override reaches it.
	//
	// The operator flag stands in for an override across every client at
	// once — same reach, same boundary: it never touches the RED/declined/
	// prohibited block above, or the prohibited-rating refusal below.
	disabled := riskGatesDisabled()
	override := hasApprovedException(exception) || disabled

	switch {
	case !result.KYC.Met && !override:
		result.State, result.Code = EligibilityNeedsOverride, CodeKycBelowThreshold
		result.Reason = fmt.Sprintf("KYC is %.0f%% complete; portfolio activation needs %.0f%%. Outstanding: %s",
			assessment.Score, threshold, outstandingList(assessment.Outstanding))
	case !result.Compliance.Met && !override && result.Compliance.State == "NEEDS_DECISION":
		result.State, result.Code = EligibilityNeedsDecision, CodeScreeningRequired
		result.Reason = "The compliance screening is recorded but undecided"
	case !result.Compliance.Met && !override:
		result.State, result.Code = EligibilityNeedsScreening, CodeScreeningRequired
		result.Reason = complianceReason(result.Compliance)
	case result.Financial.Required && !result.Financial.Met && !disabled && result.Financial.State == "BLOCKED":
		result.State, result.Code = EligibilityBlocked, CodeFinancialBlocked
		result.Reason = "The financial risk assessment is unsatisfactory; a new assessment must be reviewed before a portfolio is activated"
	case result.Financial.Required && !result.Financial.Met && !disabled:
		result.State, result.Code = EligibilityNeedsFinancial, CodeFinancialRequired
		result.Reason = financialReason(result.Financial)
	case profile.OverallRiskRating == RatingProhibited:
		result.State, result.Code = EligibilityBlocked, CodeClientProhibited
		result.Reason = "The client is rated prohibited"
	default:
		result.Eligible, result.State = true, EligibilityEligible
	}
	return result, nil
}

func outstandingList(items []string) string {
	if len(items) == 0 {
		return "—"
	}
	if len(items) > 6 {
		return strings.Join(items[:6], ", ") + fmt.Sprintf(" and %d more", len(items)-6)
	}
	return strings.Join(items, ", ")
}

func complianceReason(summary ComplianceSummary) string {
	switch summary.State {
	case "NONE":
		return "No compliance screening has been recorded for this client"
	case "IN_PROGRESS":
		return "A compliance screening is in progress"
	case "STALE":
		return "The directors changed after the last screening — re-screen the client"
	case "EXPIRED":
		return "The last compliance screening expired on " + summary.ValidUntil
	default:
		return "The compliance screening is not current"
	}
}

func financialReason(summary FinancialSummary) string {
	switch summary.State {
	case "NONE":
		return "No financial risk assessment has been prepared for this client"
	case "DRAFT":
		return "The financial risk assessment is still in draft"
	case "AWAITING_REVIEW":
		return "The financial risk assessment is awaiting the Finance Manager's review"
	case "REJECTED":
		return "The financial risk assessment was returned for correction"
	case "EXCEEDED":
		return fmt.Sprintf("The placement of %.2f exceeds the assessed capacity of %.2f — a new assessment is needed",
			summary.Placement, summary.AssessedCapacity)
	case "EXPIRED":
		return "The financial risk assessment expired on " + summary.ValidUntil
	default:
		return "The financial risk assessment is not current"
	}
}

func fillComplianceSummary(result *Eligibility, profile *models.ClientProfile, today time.Time) error {
	result.Compliance.Rating = emptyAs(profile.ComplianceRiskRating, RatingUnassessed)
	result.Compliance.State = "NONE"

	record, err := LatestScreening(profile.ClientID)
	if err != nil || record == nil {
		return err
	}
	result.Compliance.ScreeningID = record.ID
	result.Compliance.Outcome = record.Outcome
	result.Compliance.Score = record.Score
	result.Compliance.Decision = record.Decision
	result.Compliance.ReviewState = record.ProviderReviewState
	result.Compliance.Stale = record.Stale
	if record.ValidUntil != nil {
		result.Compliance.ValidUntil = *record.ValidUntil
	}

	day := today.Format(dateLayout)
	result.Compliance.State = screeningState(*record, day, int(LimitOr(LimitScreeningWarnDays, 30)))
	result.Compliance.Met = record.Status == models.ScreeningCompleted &&
		record.Decision == models.DecisionCleared && !record.Stale &&
		record.ValidUntil != nil && *record.ValidUntil >= day
	return nil
}

func fillFinancialSummary(result *Eligibility, profile *models.ClientProfile, placement float64) error {
	result.Financial.Rating = emptyAs(profile.FinancialRiskRating, RatingUnassessed)
	result.Financial.Placement = placement
	result.Financial.State = "NONE"
	result.Financial.Required = financialAssessmentRequired(profile, placement)

	assessment, err := LatestFinancialRisk(profile.ClientID)
	if err != nil || assessment == nil {
		result.Financial.Met = !result.Financial.Required
		return err
	}

	ratios := computeRatios(assessment)
	result.Financial.AssessmentID = assessment.ID
	result.Financial.Result = assessment.Result
	result.Financial.AssessedCapacity = ratios.AssessedCapacity
	if assessment.ValidUntil != nil {
		result.Financial.ValidUntil = *assessment.ValidUntil
	}
	// The assessment covers the placement it was judged against; anything
	// larger needs looking at again.
	result.Financial.Exceeded = assessment.Exceeded || (placement > 0 && placement > assessment.PlacementAmountRef)

	today := time.Now().Format(dateLayout)
	result.Financial.State = financialState(*assessment, result.Financial.Exceeded, today)
	current := assessment.Status == models.FinancialReviewed &&
		assessment.ValidUntil != nil && *assessment.ValidUntil >= today &&
		!result.Financial.Exceeded
	acceptable := assessment.Result == models.FinancialSatisfactory ||
		(assessment.Result == models.FinancialQualified && strings.TrimSpace(assessment.ReviewNote) != "")
	result.Financial.Met = !result.Financial.Required || (current && acceptable)
	return nil
}

// financialAssessmentRequired: corporates and pension schemes always, an
// individual once the placement passes the register's floor.
func financialAssessmentRequired(profile *models.ClientProfile, placement float64) bool {
	if !featureFinancialGate() || profile.OnboardingSource == OnboardingSourceHardCopy {
		return false
	}
	if profile.ClientType != ClientTypeIndividual {
		return true
	}
	return placement > 0 && placement >= LimitOr(LimitFinancialGateFloor, 5_000_000)
}

/* ---- KYC override (new clients only) ---- */

type ExceptionRequest struct {
	Justification string `json:"justification"`
	RiskAccepted  bool   `json:"risk_accepted"`
}

// RequestKycException opens an override request for a new client below the
// threshold. A historical client has nothing to override.
func RequestKycException(actor *models.User, clientID string, input ExceptionRequest) (*models.KycException, error) {
	profile, err := loadClient(DB, clientID)
	if err != nil {
		return nil, err
	}
	if profile.OnboardingSource == OnboardingSourceHardCopy {
		return nil, BadRequest("A historical client is outside the KYC gate; no override applies")
	}
	if strings.TrimSpace(input.Justification) == "" || len(strings.TrimSpace(input.Justification)) < 20 {
		return nil, BadRequest("Give a justification of at least 20 characters")
	}
	if !input.RiskAccepted {
		return nil, BadRequest("The residual risk must be accepted to request an override")
	}

	assessment := AssessKyc(profile, time.Now())
	if assessment.Score >= LimitOr(LimitKycCompleteness, KycApprovalThreshold) {
		return nil, BadRequest("The file already meets the KYC threshold; no override is needed")
	}

	var open models.KycException
	err = DB.Where("client_id = ? AND status = ?", clientID, models.ExceptionPending).First(&open).Error
	if err == nil {
		return nil, Conflict("An override request for this client is already pending")
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}

	exception := models.KycException{
		ID:                uuid.NewString(),
		ClientID:          clientID,
		Kind:              models.ExceptionKindOverride,
		KycScoreAtRequest: assessment.Score,
		Justification:     strings.TrimSpace(input.Justification),
		RiskAccepted:      true,
		RequestedBy:       actor.ID,
		RequestedAt:       time.Now(),
		Status:            models.ExceptionPending,
	}
	if err := DB.Create(&exception).Error; err != nil {
		return nil, err
	}
	RecordAudit(actor, AuditModuleClients, "Requested KYC override", clientID,
		fmt.Sprintf("KYC %.1f%%: %s", assessment.Score, exception.Justification))
	return &exception, nil
}

// ApproveKycException is Compliance's decision. The requester may not approve
// their own request.
func ApproveKycException(actor *models.User, exceptionID, note string) (*models.KycException, error) {
	exception, err := getException(exceptionID)
	if err != nil {
		return nil, err
	}
	if exception.Status != models.ExceptionPending {
		return nil, Conflict("This request has already been decided")
	}
	if exception.RequestedBy == actor.ID {
		return nil, Forbidden("The person who requested an override cannot approve it")
	}

	now := time.Now()
	expires, err := addDays(now.Format(dateLayout), 90)
	if err != nil {
		return nil, err
	}
	exception.Status = models.ExceptionApproved
	exception.ApprovedBy = &actor.ID
	exception.ApprovedAt = &now
	exception.ExpiresAt = &expires
	if err := DB.Save(exception).Error; err != nil {
		return nil, err
	}
	RecordAudit(actor, AuditModuleClients, "Approved KYC override", exception.ClientID,
		fmt.Sprintf("Valid to %s. %s", expires, strings.TrimSpace(note)))
	return exception, nil
}

// AcknowledgeKycException is the CEO's or Finance Manager's sign-off, which
// an override needs before a portfolio can be activated on it.
func AcknowledgeKycException(actor *models.User, exceptionID string) (*models.KycException, error) {
	exception, err := getException(exceptionID)
	if err != nil {
		return nil, err
	}
	if exception.Status != models.ExceptionApproved {
		return nil, Conflict("Only an approved override can be acknowledged")
	}
	now := time.Now()
	exception.AcknowledgedBy = &actor.ID
	exception.AcknowledgedAt = &now
	if err := DB.Save(exception).Error; err != nil {
		return nil, err
	}
	RecordAudit(actor, AuditModuleClients, "Acknowledged KYC override", exception.ClientID, "")
	return exception, nil
}

// RejectKycException turns the request down.
func RejectKycException(actor *models.User, exceptionID, reason string) (*models.KycException, error) {
	exception, err := getException(exceptionID)
	if err != nil {
		return nil, err
	}
	if exception.Status != models.ExceptionPending {
		return nil, Conflict("This request has already been decided")
	}
	if strings.TrimSpace(reason) == "" {
		return nil, BadRequest("Say why the override is refused")
	}
	exception.Status = models.ExceptionRejected
	exception.RejectionReason = strings.TrimSpace(reason)
	if err := DB.Save(exception).Error; err != nil {
		return nil, err
	}
	RecordAudit(actor, AuditModuleClients, "Rejected KYC override", exception.ClientID, exception.RejectionReason)
	return exception, nil
}

// ListKycExceptions returns a client's override requests, or every open one.
func ListKycExceptions(clientID, status string) ([]models.KycException, error) {
	rows := []models.KycException{}
	query := DB.Order("requested_at DESC")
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
		if rows[i].ExpiresAt != nil {
			trimmed := normaliseDate(*rows[i].ExpiresAt)
			rows[i].ExpiresAt = &trimmed
		}
	}
	return rows, nil
}

func getException(id string) (*models.KycException, error) {
	var exception models.KycException
	if err := DB.Where("id = ?", id).First(&exception).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, NotFound("Override request not found")
		}
		return nil, err
	}
	return &exception, nil
}

// activeException returns the client's override if one stands today.
func activeException(clientID string) (*models.KycException, error) {
	var exception models.KycException
	err := DB.Where("client_id = ? AND status IN ?", clientID,
		[]string{models.ExceptionPending, models.ExceptionApproved}).
		Order("requested_at DESC").First(&exception).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, err
	}
	if exception.ExpiresAt != nil {
		trimmed := normaliseDate(*exception.ExpiresAt)
		exception.ExpiresAt = &trimmed
	}
	return &exception, nil
}

// hasApprovedException reports whether an override stands and is in date —
// approved, acknowledged, and not expired.
func hasApprovedException(exception *models.KycException) bool {
	if exception == nil || exception.Status != models.ExceptionApproved {
		return false
	}
	if exception.AcknowledgedAt == nil {
		return false
	}
	if exception.ExpiresAt != nil && *exception.ExpiresAt < time.Now().Format(dateLayout) {
		return false
	}
	return true
}

// ExpireKycExceptions closes overrides that have run out, and those whose
// client no longer needs one.
func ExpireKycExceptions(now time.Time) (int, error) {
	var exceptions []models.KycException
	if err := DB.Where("status = ?", models.ExceptionApproved).Find(&exceptions).Error; err != nil {
		return 0, err
	}
	today := now.Format(dateLayout)
	expired := 0
	for _, exception := range exceptions {
		lapsed := exception.ExpiresAt != nil && normaliseDate(*exception.ExpiresAt) < today
		if !lapsed {
			if profile, err := loadClient(DB, exception.ClientID); err == nil {
				if AssessKyc(profile, now).Score >= LimitOr(LimitKycCompleteness, KycApprovalThreshold) {
					lapsed = true // the file caught up; the override is spent
				}
			}
		}
		if lapsed {
			if err := DB.Model(&models.KycException{}).Where("id = ?", exception.ID).
				Update("status", models.ExceptionExpired).Error; err != nil {
				return expired, err
			}
			expired++
		}
	}
	return expired, nil
}
