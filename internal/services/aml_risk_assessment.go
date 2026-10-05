package services

// The customer AML/CFT/CPF risk assessment, run at onboarding.
//
// How it scores, which is the whole of it:
//
//	dimension score = Σ(weight × rating) ÷ Σ(weight), over the factors in
//	                  that dimension — a weighted mean, so the score sits
//	                  in 1–3 whatever the weights are
//	total score     = the four dimension scores added, so 4–12
//	risk level      = LOW below 7, MEDIUM below 10, HIGH at 10 and above
//
// Those bands are the firm's template's own — Low 4–6, Medium 7–9, High
// 10–12 — read as thresholds so a fractional score has somewhere to fall.
// With every factor in a dimension weighted alike the weighted mean is the
// plain mean, and the arithmetic is exactly the template's.
//
// The scoring summary and the weight every factor carried are written onto
// the assessment when it is scored. A later retuning of the weights changes
// what the next assessment scores; it must never restate the rating a
// customer was taken on under, which is a decision the firm made on a day
// and has to be able to show.

import (
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"fundmanagementbackend/internal/branding"
	"fundmanagementbackend/internal/models"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// The band thresholds, on the 4–12 scale the four dimensions add up to.
// A score below amlMediumFrom is low; below amlHighFrom, medium; at or above
// it, high.
const (
	amlMediumFrom = 7.0
	amlHighFrom   = 10.0
)

// The due diligence each band calls for, in the template's own words.
const (
	AmlDueDiligenceStandard = "Standard KYC/CDD"
	AmlDueDiligenceEnhanced = "Enhanced documentation, closer monitoring"
	AmlDueDiligenceEDD      = "EDD, senior approval, STRs"
)

// AmlRiskBand is one row of the template's due diligence table.
type AmlRiskBand struct {
	Level string `json:"level"`
	// The band as it reads on the template, e.g. "4 – 6".
	Range string `json:"range"`
	// Inclusive lower bound and exclusive upper bound on the total score.
	From         float64 `json:"from"`
	To           float64 `json:"to"`
	DueDiligence string  `json:"due_diligence"`
}

// AmlRiskBands is the due diligence table, lowest band first. The ranges are
// worked out from the number of dimensions rather than written down twice, so
// they stay true to the scale the scores are actually on.
func AmlRiskBands() []AmlRiskBand {
	dimensions := float64(len(models.AmlDimensions))
	return []AmlRiskBand{
		{
			Level: RatingLow, From: dimensions, To: amlMediumFrom,
			Range:        fmt.Sprintf("%g – %g", dimensions, amlMediumFrom-1),
			DueDiligence: AmlDueDiligenceStandard,
		},
		{
			Level: RatingMedium, From: amlMediumFrom, To: amlHighFrom,
			Range:        fmt.Sprintf("%g – %g", amlMediumFrom, amlHighFrom-1),
			DueDiligence: AmlDueDiligenceEnhanced,
		},
		{
			Level: RatingHigh, From: amlHighFrom, To: dimensions * 3,
			Range:        fmt.Sprintf("%g – %g", amlHighFrom, dimensions*3),
			DueDiligence: AmlDueDiligenceEDD,
		},
	}
}

// amlLevelFor places a total score in its band.
func amlLevelFor(total float64) (level, dueDiligence string) {
	switch {
	case total >= amlHighFrom:
		return RatingHigh, AmlDueDiligenceEDD
	case total >= amlMediumFrom:
		return RatingMedium, AmlDueDiligenceEnhanced
	default:
		return RatingLow, AmlDueDiligenceStandard
	}
}

// AmlScore is what a set of ratings comes to.
type AmlScore struct {
	Dimensions   map[string]float64
	Total        float64
	Level        string
	DueDiligence string
}

// scoreAmlRatings works the ratings up into the scoring summary. Only
// dimensions with something rated in them contribute: a half-finished draft
// scores what it has, and submission is what insists on the whole grid.
func scoreAmlRatings(ratings []models.AmlRiskAssessmentRating) AmlScore {
	type bucket struct{ weighted, weight float64 }
	buckets := map[string]*bucket{}
	for _, rating := range ratings {
		if rating.Rating <= 0 || rating.Weight <= 0 {
			continue
		}
		entry, ok := buckets[rating.Dimension]
		if !ok {
			entry = &bucket{}
			buckets[rating.Dimension] = entry
		}
		entry.weighted += rating.Weight * float64(rating.Rating)
		entry.weight += rating.Weight
	}

	score := AmlScore{Dimensions: map[string]float64{}}
	for _, dimension := range models.AmlDimensions {
		entry, ok := buckets[dimension]
		if !ok || entry.weight == 0 {
			continue
		}
		value := round4(entry.weighted / entry.weight)
		score.Dimensions[dimension] = value
		score.Total += value
	}
	score.Total = round4(score.Total)
	score.Level, score.DueDiligence = amlLevelFor(score.Total)
	return score
}

/* ---- Reading an assessment ---- */

// AmlAssessmentView is an assessment with the grid it was scored on, grouped
// as the template prints it.
type AmlAssessmentView struct {
	models.AmlRiskAssessment
	ClientName string                 `json:"client_name"`
	Dimensions []AmlAssessedDimension `json:"dimensions"`
	Bands      []AmlRiskBand          `json:"bands"`
	// Factors on the current grid this assessment carries no rating for —
	// added after it was opened. It cannot be submitted while any remain.
	Unrated []models.AmlRiskFactor `json:"unrated_factors"`
}

// AmlAssessedDimension is one dimension of an assessment: its factors as
// rated, the weights they carried, and what that came to.
type AmlAssessedDimension struct {
	Dimension   string                           `json:"dimension"`
	Name        string                           `json:"name"`
	Ratings     []models.AmlRiskAssessmentRating `json:"ratings"`
	TotalWeight float64                          `json:"total_weight"`
	Score       float64                          `json:"score"`
}

func viewAmlAssessment(assessment models.AmlRiskAssessment, clientName string) *AmlAssessmentView {
	score := scoreAmlRatings(assessment.Ratings)

	byDimension := map[string][]models.AmlRiskAssessmentRating{}
	for _, rating := range assessment.Ratings {
		byDimension[rating.Dimension] = append(byDimension[rating.Dimension], rating)
	}

	view := &AmlAssessmentView{
		AmlRiskAssessment: assessment,
		ClientName:        clientName,
		Dimensions:        make([]AmlAssessedDimension, 0, len(models.AmlDimensions)),
		Bands:             AmlRiskBands(),
		Unrated:           []models.AmlRiskFactor{},
	}
	for _, dimension := range models.AmlDimensions {
		rows := byDimension[dimension]
		sort.SliceStable(rows, func(i, j int) bool {
			if rows[i].SortOrder != rows[j].SortOrder {
				return rows[i].SortOrder < rows[j].SortOrder
			}
			return rows[i].FactorCode < rows[j].FactorCode
		})
		if rows == nil {
			rows = []models.AmlRiskAssessmentRating{}
		}
		total := 0.0
		for _, row := range rows {
			total += row.Weight
		}
		view.Dimensions = append(view.Dimensions, AmlAssessedDimension{
			Dimension:   dimension,
			Name:        models.AmlDimensionNames[dimension],
			Ratings:     rows,
			TotalWeight: round4(total),
			Score:       score.Dimensions[dimension],
		})
	}
	return view
}

func getAmlAssessment(assessmentID string) (*models.AmlRiskAssessment, error) {
	var assessment models.AmlRiskAssessment
	err := DB.Preload("Ratings").Where("id = ?", assessmentID).First(&assessment).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, NotFound("Risk assessment not found")
		}
		return nil, err
	}
	assessment.AssessmentDate = normaliseDate(assessment.AssessmentDate)
	if assessment.NextReviewDate != nil {
		trimmed := normaliseDate(*assessment.NextReviewDate)
		assessment.NextReviewDate = &trimmed
	}
	return &assessment, nil
}

// GetAmlAssessment returns one assessment in full.
func GetAmlAssessment(assessmentID string) (*AmlAssessmentView, error) {
	assessment, err := getAmlAssessment(assessmentID)
	if err != nil {
		return nil, err
	}
	profile, err := loadClient(DB, assessment.ClientID)
	if err != nil {
		return nil, err
	}
	view := viewAmlAssessment(*assessment, clientDisplayName(*profile))
	unrated, err := unratedFactors(*assessment)
	if err != nil {
		return nil, err
	}
	view.Unrated = unrated
	return view, nil
}

// unratedFactors are the active factors this assessment has no rating for —
// ones added to the grid after it was opened.
func unratedFactors(assessment models.AmlRiskAssessment) ([]models.AmlRiskFactor, error) {
	factors, err := activeAmlFactors()
	if err != nil {
		return nil, err
	}
	rated := make(map[string]bool, len(assessment.Ratings))
	for _, rating := range assessment.Ratings {
		rated[rating.FactorCode] = true
	}
	missing := []models.AmlRiskFactor{}
	for _, factor := range factors {
		if !rated[factor.Code] {
			missing = append(missing, factor)
		}
	}
	return missing, nil
}

// ListClientAmlAssessments returns a client's assessments, newest first.
func ListClientAmlAssessments(clientID string) ([]AmlAssessmentView, error) {
	profile, err := loadClient(DB, clientID)
	if err != nil {
		return nil, err
	}
	var assessments []models.AmlRiskAssessment
	if err := DB.Preload("Ratings").Where("client_id = ?", clientID).
		Order("assessment_date DESC, created_at DESC").Find(&assessments).Error; err != nil {
		return nil, err
	}
	name := clientDisplayName(*profile)
	views := make([]AmlAssessmentView, 0, len(assessments))
	for _, assessment := range assessments {
		assessment.AssessmentDate = normaliseDate(assessment.AssessmentDate)
		if assessment.NextReviewDate != nil {
			trimmed := normaliseDate(*assessment.NextReviewDate)
			assessment.NextReviewDate = &trimmed
		}
		views = append(views, *viewAmlAssessment(assessment, name))
	}
	return views, nil
}

/* ---- Opening one ---- */

// StartAmlAssessment opens an assessment against a client, with the grid laid
// out ready to rate and the identification block filled from the client's own
// file. The assessor corrects what the file got wrong rather than keying the
// customer in again, and the assessment then stands on its own: a later edit
// to the client record does not reach back into a document already made.
func StartAmlAssessment(actor *models.User, clientID string) (*AmlAssessmentView, error) {
	profile, err := loadClient(DB, clientID)
	if err != nil {
		return nil, err
	}

	var open int64
	if err := DB.Model(&models.AmlRiskAssessment{}).
		Where("client_id = ? AND status IN ?", clientID,
			[]string{models.AmlAssessmentDraft, models.AmlAssessmentSubmitted}).
		Count(&open).Error; err != nil {
		return nil, err
	}
	if open > 0 {
		return nil, Conflict("This client already has an assessment in progress. Finish or reject that one before opening another.")
	}

	factors, err := activeAmlFactors()
	if err != nil {
		return nil, err
	}
	if len(factors) == 0 {
		return nil, ServiceUnavailable("No risk factors are configured, so there is nothing to assess against. The risk desk sets these up under the AML risk model.")
	}

	today := time.Now()
	kyc := AssessKyc(profile, today)

	assessment := models.AmlRiskAssessment{
		ID:              uuid.NewString(),
		ClientID:        clientID,
		InstitutionName: branding.LegalName,
		AssessmentDate:  today.Format(dateLayout),
		AssessedByID:    actor.ID,
		AssessedByName:  actor.Name,
		Status:          models.AmlAssessmentDraft,
		CreatedAt:       today,
		UpdatedAt:       today,
	}
	fillIdentificationFrom(&assessment, profile, kyc)

	ratings := make([]models.AmlRiskAssessmentRating, 0, len(factors))
	for _, factor := range factors {
		ratings = append(ratings, models.AmlRiskAssessmentRating{
			ID:           uuid.NewString(),
			AssessmentID: assessment.ID,
			FactorID:     factor.ID,
			FactorCode:   factor.Code,
			Dimension:    factor.Dimension,
			FactorName:   factor.Name,
			Weight:       factor.Weight,
			SortOrder:    factor.SortOrder,
			CreatedAt:    today,
			UpdatedAt:    today,
		})
	}

	err = DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(&assessment).Error; err != nil {
			return err
		}
		return tx.Create(&ratings).Error
	})
	if err != nil {
		return nil, err
	}

	RecordAudit(actor, AuditModuleRisk, "Opened AML risk assessment", clientID,
		fmt.Sprintf("%s — %d factor(s) to rate", clientDisplayName(*profile), len(factors)))

	return GetAmlAssessment(assessment.ID)
}

// fillIdentificationFrom copies the template's identification block off the
// client's file. What the file does not hold — who introduced the customer —
// is left for the assessor.
func fillIdentificationFrom(assessment *models.AmlRiskAssessment, profile *models.ClientProfile, kyc KycAssessment) {
	assessment.EntityName = clientDisplayName(*profile)
	assessment.CustomerType = profile.ClientType
	assessment.KycDocumentsReceived = kyc.MeetsThreshold

	if detail := profile.IndividualDetails; detail != nil {
		assessment.Nationality = detail.Nationality
		assessment.NatureOfBusiness = strings.TrimSpace(strings.Join(
			[]string{detail.Occupation, detail.EmployerName}, " · "))
		assessment.SourceOfWealth = detail.SourceOfFunds
		if detail.IDPassportNumber != nil {
			assessment.IdentityNumber = *detail.IDPassportNumber
		}
		if detail.KRAPIN != nil {
			assessment.TaxNumber = *detail.KRAPIN
		}
	}
	if detail := profile.CorporateDetails; detail != nil {
		assessment.Nationality = detail.PlaceOfIncorporation
		assessment.NatureOfBusiness = detail.NatureOfBusiness
		assessment.SourceOfWealth = detail.SourceOfFunds
		if detail.RegistrationNumber != nil {
			assessment.IdentityNumber = *detail.RegistrationNumber
		}
		if detail.KRAPIN != nil {
			assessment.TaxNumber = *detail.KRAPIN
		}
	}
	assessment.NatureOfBusiness = strings.Trim(assessment.NatureOfBusiness, " ·")
}

/* ---- Filling it in ---- */

// AmlRatingInput is one factor as the assessor rates it.
type AmlRatingInput struct {
	FactorCode string `json:"factor_code"`
	Rating     int    `json:"rating"`
	Note       string `json:"note"`
}

// AmlAssessmentInput is what the assessor may change on a draft. A nil
// pointer leaves the current value alone; Ratings carries only the factors
// being rated, so the form can save as it goes.
type AmlAssessmentInput struct {
	EntityName           *string `json:"entity_name"`
	CustomerType         *string `json:"customer_type"`
	Nationality          *string `json:"nationality"`
	IdentityNumber       *string `json:"identity_number"`
	TaxNumber            *string `json:"tax_number"`
	NatureOfBusiness     *string `json:"nature_of_business"`
	KycDocumentsReceived *bool   `json:"kyc_documents_received"`
	SourceOfWealth       *string `json:"source_of_wealth"`
	IntroducedBy         *string `json:"introduced_by"`

	NextReviewDate      *string `json:"next_review_date"`
	MonitoringFrequency *string `json:"monitoring_frequency"`
	FlagsRaised         *string `json:"flags_raised"`
	SuspiciousFiled     *string `json:"suspicious_transactions_filed"`

	Ratings []AmlRatingInput `json:"ratings"`
}

// UpdateAmlAssessment saves the assessor's work and rescores it. Only a draft
// may be edited: once submitted the document is evidence, and a correction to
// it is a rejection and a fresh assessment rather than a quiet rewrite.
func UpdateAmlAssessment(actor *models.User, assessmentID string, input AmlAssessmentInput) (*AmlAssessmentView, error) {
	assessment, err := getAmlAssessment(assessmentID)
	if err != nil {
		return nil, err
	}
	if assessment.Status != models.AmlAssessmentDraft {
		return nil, Conflict("This assessment has been " + strings.ToLower(assessment.Status) +
			" and is no longer a draft. Reject it and open a fresh one to assess the customer again.")
	}

	setText := func(target *string, value *string, label string, max int) error {
		if value == nil {
			return nil
		}
		trimmed := strings.TrimSpace(*value)
		if len(trimmed) > max {
			return BadRequest(fmt.Sprintf("%s must be %d characters or fewer", label, max))
		}
		*target = trimmed
		return nil
	}

	for _, field := range []struct {
		target *string
		value  *string
		label  string
		max    int
	}{
		{&assessment.EntityName, input.EntityName, "The entity name", 255},
		{&assessment.CustomerType, input.CustomerType, "The customer type", 40},
		{&assessment.Nationality, input.Nationality, "The nationality or country of incorporation", 120},
		{&assessment.IdentityNumber, input.IdentityNumber, "The ID, passport or registration number", 80},
		{&assessment.TaxNumber, input.TaxNumber, "The KRA PIN or TIN", 80},
		{&assessment.NatureOfBusiness, input.NatureOfBusiness, "The nature of business", 200},
		{&assessment.SourceOfWealth, input.SourceOfWealth, "The source of wealth or funds", 200},
		{&assessment.IntroducedBy, input.IntroducedBy, "Who introduced the customer", 200},
		{&assessment.MonitoringFrequency, input.MonitoringFrequency, "The monitoring frequency", 40},
		{&assessment.FlagsRaised, input.FlagsRaised, "The flags raised", 2000},
		{&assessment.SuspiciousFiled, input.SuspiciousFiled, "The suspicious transactions filed", 2000},
	} {
		if err := setText(field.target, field.value, field.label, field.max); err != nil {
			return nil, err
		}
	}
	if input.KycDocumentsReceived != nil {
		assessment.KycDocumentsReceived = *input.KycDocumentsReceived
	}
	if input.NextReviewDate != nil {
		if err := setDate(&assessment.NextReviewDate, *input.NextReviewDate, "The next review date"); err != nil {
			return nil, err
		}
	}

	// The ratings, matched to the rows the assessment already carries. A code
	// it does not carry is refused rather than ignored: a rating that silently
	// went nowhere would leave the assessor believing they had scored it.
	byCode := make(map[string]*models.AmlRiskAssessmentRating, len(assessment.Ratings))
	for i := range assessment.Ratings {
		byCode[assessment.Ratings[i].FactorCode] = &assessment.Ratings[i]
	}
	touched := make([]*models.AmlRiskAssessmentRating, 0, len(input.Ratings))
	for _, rating := range input.Ratings {
		code := strings.ToUpper(strings.TrimSpace(rating.FactorCode))
		row, ok := byCode[code]
		if !ok {
			return nil, BadRequest("This assessment carries no factor called " + code)
		}
		if rating.Rating < models.AmlRatingLow || rating.Rating > models.AmlRatingHigh {
			return nil, BadRequest(fmt.Sprintf("%s must be rated %d (low), %d (medium) or %d (high)",
				row.FactorName, models.AmlRatingLow, models.AmlRatingMedium, models.AmlRatingHigh))
		}
		if len(rating.Note) > 2000 {
			return nil, BadRequest("A note must be 2000 characters or fewer")
		}
		row.Rating = rating.Rating
		row.Note = strings.TrimSpace(rating.Note)
		row.UpdatedAt = time.Now()
		touched = append(touched, row)
	}

	applyAmlScore(assessment)
	assessment.UpdatedAt = time.Now()

	err = DB.Transaction(func(tx *gorm.DB) error {
		for _, row := range touched {
			if err := tx.Model(&models.AmlRiskAssessmentRating{}).Where("id = ?", row.ID).
				Updates(map[string]any{
					"rating": row.Rating, "note": row.Note, "updated_at": row.UpdatedAt,
				}).Error; err != nil {
				return err
			}
		}
		return tx.Model(&models.AmlRiskAssessment{}).Where("id = ?", assessment.ID).
			Updates(amlAssessmentFields(assessment)).Error
	})
	if err != nil {
		return nil, err
	}

	return GetAmlAssessment(assessment.ID)
}

// applyAmlScore writes the scoring summary onto the assessment.
func applyAmlScore(assessment *models.AmlRiskAssessment) {
	score := scoreAmlRatings(assessment.Ratings)
	assessment.CustomerScore = score.Dimensions[models.AmlDimensionCustomer]
	assessment.ProductScore = score.Dimensions[models.AmlDimensionProduct]
	assessment.GeographicScore = score.Dimensions[models.AmlDimensionGeographic]
	assessment.TransactionalScore = score.Dimensions[models.AmlDimensionTransactional]
	assessment.TotalScore = score.Total
	assessment.RiskLevel = score.Level
	assessment.DueDiligence = score.DueDiligence
}

// amlAssessmentFields are the columns an edit writes, named so a save never
// disturbs the status or the review block.
func amlAssessmentFields(assessment *models.AmlRiskAssessment) map[string]any {
	return map[string]any{
		"entity_name":            assessment.EntityName,
		"customer_type":          assessment.CustomerType,
		"nationality":            assessment.Nationality,
		"identity_number":        assessment.IdentityNumber,
		"tax_number":             assessment.TaxNumber,
		"nature_of_business":     assessment.NatureOfBusiness,
		"kyc_documents_received": assessment.KycDocumentsReceived,
		"source_of_wealth":       assessment.SourceOfWealth,
		"introduced_by":          assessment.IntroducedBy,
		"next_review_date":       assessment.NextReviewDate,
		"monitoring_frequency":   assessment.MonitoringFrequency,
		"flags_raised":           assessment.FlagsRaised,
		"suspicious_filed":       assessment.SuspiciousFiled,
		"customer_score":         assessment.CustomerScore,
		"product_score":          assessment.ProductScore,
		"geographic_score":       assessment.GeographicScore,
		"transactional_score":    assessment.TransactionalScore,
		"total_score":            assessment.TotalScore,
		"risk_level":             assessment.RiskLevel,
		"due_diligence":          assessment.DueDiligence,
		"updated_at":             assessment.UpdatedAt,
	}
}

/* ---- Submitting and reviewing ---- */

// SubmitAmlAssessment hands a finished assessment to the reviewer. Every
// factor on the grid must be rated: a dimension is the weighted mean of its
// factors, so one left unrated would quietly change what that dimension —
// and the total, and the band the customer is taken on under — came to.
func SubmitAmlAssessment(actor *models.User, assessmentID string) (*AmlAssessmentView, error) {
	assessment, err := getAmlAssessment(assessmentID)
	if err != nil {
		return nil, err
	}
	if assessment.Status != models.AmlAssessmentDraft {
		return nil, Conflict("Only a draft assessment can be submitted; this one is " +
			strings.ToLower(assessment.Status) + ".")
	}

	var unrated []string
	for _, rating := range assessment.Ratings {
		if rating.Rating < models.AmlRatingLow {
			unrated = append(unrated, rating.FactorName)
		}
	}
	missing, err := unratedFactors(*assessment)
	if err != nil {
		return nil, err
	}
	for _, factor := range missing {
		unrated = append(unrated, factor.Name)
	}
	if len(unrated) > 0 {
		return nil, BadRequest("Every factor has to be rated before the assessment is submitted. Still to rate: " +
			strings.Join(unrated, ", "))
	}
	if strings.TrimSpace(assessment.SourceOfWealth) == "" {
		return nil, BadRequest("The source of wealth or funds is required on the assessment")
	}

	applyAmlScore(assessment)
	now := time.Now()

	err = DB.Transaction(func(tx *gorm.DB) error {
		fields := amlAssessmentFields(assessment)
		fields["status"] = models.AmlAssessmentSubmitted
		fields["submitted_at"] = now
		fields["updated_at"] = now
		return tx.Model(&models.AmlRiskAssessment{}).Where("id = ?", assessment.ID).
			Updates(fields).Error
	})
	if err != nil {
		return nil, err
	}

	RecordAudit(actor, AuditModuleRisk, "Submitted AML risk assessment", assessment.ClientID,
		fmt.Sprintf("Total %.2f — %s (%s)", assessment.TotalScore, assessment.RiskLevel, assessment.DueDiligence))

	return GetAmlAssessment(assessment.ID)
}

// AmlReviewInput is the reviewer's decision.
type AmlReviewInput struct {
	// APPROVE or REJECT.
	Decision string `json:"decision"`
	// The reviewer's designation, as the template's approvals block records
	// it — Risk Manager, Compliance Manager, and so on.
	Designation string `json:"designation"`
	Note        string `json:"note"`
}

const (
	AmlReviewApprove = "APPROVE"
	AmlReviewReject  = "REJECT"
)

// ReviewAmlAssessment records the second pair of eyes. An approved
// assessment is what the onboarding gate reads; a rejected one sends the
// assessor back to open a fresh assessment.
//
// Four eyes: the assessor may not review their own work, which is the point
// of the step. The same switch the screening uses governs it, so a
// single-officer deployment can stand it down rather than deadlock.
func ReviewAmlAssessment(actor *models.User, assessmentID string, input AmlReviewInput) (*AmlAssessmentView, error) {
	decision, ok := matchChoice(input.Decision, []string{AmlReviewApprove, AmlReviewReject})
	if !ok {
		return nil, BadRequest("Decision must be APPROVE or REJECT")
	}
	note := strings.TrimSpace(input.Note)
	if decision == AmlReviewReject && note == "" {
		return nil, BadRequest("Say what is wrong with the assessment you are rejecting")
	}

	assessment, err := getAmlAssessment(assessmentID)
	if err != nil {
		return nil, err
	}
	if assessment.Status != models.AmlAssessmentSubmitted {
		return nil, Conflict("Only a submitted assessment can be reviewed; this one is " +
			strings.ToLower(assessment.Status) + ".")
	}
	if screeningFourEyes() && assessment.AssessedByID == actor.ID {
		return nil, Forbidden("The officer who prepared an assessment cannot also review it")
	}

	now := time.Now()
	status := models.AmlAssessmentReviewed
	if decision == AmlReviewReject {
		status = models.AmlAssessmentRejected
	}

	err = DB.Model(&models.AmlRiskAssessment{}).Where("id = ?", assessment.ID).
		Updates(map[string]any{
			"status":           status,
			"reviewed_by":      actor.ID,
			"reviewed_by_name": actor.Name,
			"reviewer_role":    strings.TrimSpace(input.Designation),
			"reviewed_at":      now,
			"review_note":      note,
			"updated_at":       now,
		}).Error
	if err != nil {
		return nil, err
	}

	RecordAudit(actor, AuditModuleRisk, "Reviewed AML risk assessment", assessment.ClientID,
		fmt.Sprintf("%s — total %.2f, %s", strings.ToLower(decision), assessment.TotalScore, assessment.RiskLevel))

	if decision == AmlReviewApprove {
		advanceOnAmlRiskReviewed(actor, assessment.ClientID)
	}

	return GetAmlAssessment(assessment.ID)
}

/* ---- What the onboarding gate reads ---- */

// LatestReviewedAmlAssessment is the client's current assessment, or nil
// where they have none.
func LatestReviewedAmlAssessment(clientID string) (*models.AmlRiskAssessment, error) {
	var assessment models.AmlRiskAssessment
	err := DB.Where("client_id = ? AND status = ?", clientID, models.AmlAssessmentReviewed).
		Order("assessment_date DESC, created_at DESC").First(&assessment).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, err
	}
	assessment.AssessmentDate = normaliseDate(assessment.AssessmentDate)
	return &assessment, nil
}
