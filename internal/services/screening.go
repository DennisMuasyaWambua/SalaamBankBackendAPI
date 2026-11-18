package services

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"fundmanagementbackend/internal/models"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// Compliance risk: sanctions, PEP, adverse media and watchlists on the client
// and every listed director. The officer runs the case in the PreScreening.io
// portal and records its outcome here; the fields are the portal's own, so the
// API integration later fills the same record. The portfolio gate reads the
// latest cleared, current, non-stale run.

// Client risk ratings, worst last.
const (
	RatingUnassessed = "UNASSESSED"
	RatingLow        = "LOW"
	RatingMedium     = "MEDIUM"
	RatingHigh       = "HIGH"
	RatingProhibited = "PROHIBITED"
)

var ratingOrder = map[string]int{
	RatingUnassessed: 0, RatingLow: 1, RatingMedium: 2, RatingHigh: 3, RatingProhibited: 4,
}

// The portal's case references look like PS.00035898104 or CA12577790L.
var portalCasePattern = regexp.MustCompile(`^(PS\.|CA)[0-9A-Za-z.]{4,}$`)

var (
	screeningOutcomes  = []string{models.OutcomeGreen, models.OutcomeAmber, models.OutcomeRed, models.OutcomeGrey}
	reviewStates       = []string{models.ReviewNeedsReview, models.ReviewOpen, models.ReviewClosed}
	screeningDecisions = []string{models.DecisionCleared, models.DecisionEscalated, models.DecisionDeclined}
)

// ScreeningSubjectSheet is what the officer keys into the portal: the same
// people, in the portal's field order, so the two systems screen alike.
type ScreeningSubjectSheet struct {
	SubjectID      string `json:"subject_id"`
	SubjectType    string `json:"subject_type"`
	EntityName     string `json:"entity_name"`
	EntityType     string `json:"entity_type"` // Organization | Individual, as the portal names them
	Country        string `json:"country"`
	Nationality    string `json:"nationality,omitempty"`
	IDNumber       string `json:"identification_number,omitempty"`
	RegistrationNo string `json:"registration_number,omitempty"`
	TaxPIN         string `json:"tax_identification_number,omitempty"`
	DateOfBirth    string `json:"date_of_birth,omitempty"`
	Incorporated   string `json:"date_of_incorporation,omitempty"`
	ClientRef      string `json:"client_reference"`
}

// ScreeningView is a record with its subjects, evidence and the sheet.
type ScreeningView struct {
	models.ScreeningRecord
	ClientName   string                  `json:"client_name"`
	SubjectSheet []ScreeningSubjectSheet `json:"subject_sheet"`
	PortalURL    string                  `json:"portal_url"`
}

// StartScreening opens a record and its subjects, and hands back the sheet.
func StartScreening(actor *models.User, clientID string) (*ScreeningView, error) {
	profile, err := loadClient(DB, clientID)
	if err != nil {
		return nil, err
	}
	if profile.ScreeningConsentAt == nil {
		return nil, BadRequest("The client has not consented to screening; record the Part C terms or a screening consent first")
	}

	var open models.ScreeningRecord
	err = DB.Where("client_id = ? AND status = ?", clientID, models.ScreeningInProgress).First(&open).Error
	if err == nil {
		return nil, Conflict("A screening for this client is already in progress")
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}

	record := models.ScreeningRecord{
		ID:                  uuid.NewString(),
		ClientID:            clientID,
		Provider:            models.ScreeningProviderPortal,
		Status:              models.ScreeningInProgress,
		RecordedBy:          actor.ID,
		StartedAt:           time.Now(),
		RiskAppetiteVersion: CurrentRiskAppetiteVersionID(),
	}
	subjects := buildScreeningSubjects(record.ID, profile)

	err = DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Omit("Subjects", "Evidence").Create(&record).Error; err != nil {
			return err
		}
		return tx.Create(&subjects).Error
	})
	if err != nil {
		return nil, err
	}

	RecordAudit(actor, AuditModuleRisk, "Started compliance screening", record.ID,
		fmt.Sprintf("%s — %d subject(s)", clientDisplayName(*profile), len(subjects)))
	return GetScreening(record.ID)
}

// buildScreeningSubjects lists the entity and every director.
func buildScreeningSubjects(recordID string, profile *models.ClientProfile) []models.ScreeningSubject {
	subjects := []models.ScreeningSubject{{
		ID:                uuid.NewString(),
		ScreeningRecordID: recordID,
		SubjectType:       models.SubjectClient,
		DisplayName:       clientDisplayName(*profile),
	}}
	if profile.CorporateDetails != nil {
		for _, owner := range profile.CorporateDetails.BeneficialOwners {
			ownerID := owner.OwnerID
			subjects = append(subjects, models.ScreeningSubject{
				ID:                uuid.NewString(),
				ScreeningRecordID: recordID,
				SubjectType:       models.SubjectDirector,
				OwnerID:           &ownerID,
				DisplayName:       owner.FullLegalName,
			})
		}
	}
	return subjects
}

// subjectSheet renders what to key into the portal.
func subjectSheet(profile *models.ClientProfile, subjects []models.ScreeningSubject) []ScreeningSubjectSheet {
	text := func(v *string) string {
		if v == nil {
			return ""
		}
		return normaliseDate(*v)
	}
	sheet := make([]ScreeningSubjectSheet, 0, len(subjects))
	owners := map[string]models.CorporateBeneficialOwner{}
	if profile.CorporateDetails != nil {
		for _, owner := range profile.CorporateDetails.BeneficialOwners {
			owners[owner.OwnerID] = owner
		}
	}

	for _, subject := range subjects {
		row := ScreeningSubjectSheet{
			SubjectID:   subject.ID,
			SubjectType: subject.SubjectType,
			EntityName:  subject.DisplayName,
			Country:     "Kenya",
			ClientRef:   subject.ID[:8],
		}
		if subject.SubjectType == models.SubjectClient {
			if profile.ClientType == ClientTypeIndividual {
				row.EntityType = "Individual"
				if detail := profile.IndividualDetails; detail != nil {
					row.Nationality = detail.Nationality
					row.IDNumber = valueOrEmpty(detail.IDPassportNumber)
					row.TaxPIN = valueOrEmpty(detail.KRAPIN)
					row.DateOfBirth = text(detail.DateOfBirth)
					if detail.Nationality != "" {
						row.Country = detail.Nationality
					}
				}
			} else {
				row.EntityType = "Organization"
				if detail := profile.CorporateDetails; detail != nil {
					row.RegistrationNo = valueOrEmpty(detail.RegistrationNumber)
					row.TaxPIN = valueOrEmpty(detail.KRAPIN)
					row.Incorporated = text(detail.DateOfIncorporation)
					if detail.PlaceOfIncorporation != "" {
						row.Country = detail.PlaceOfIncorporation
					}
					if detail.ScreeningRef != "" {
						row.ClientRef = detail.ScreeningRef
					}
				}
			}
		} else {
			row.EntityType = "Individual"
			if subject.OwnerID != nil {
				if owner, ok := owners[*subject.OwnerID]; ok {
					row.Nationality = owner.Nationality
					row.IDNumber = owner.IDPassportNumber
					row.TaxPIN = owner.KRAPIN
					row.DateOfBirth = text(owner.DateOfBirth)
					if owner.ScreeningRef != "" {
						row.ClientRef = owner.ScreeningRef
					}
					if owner.Nationality != "" {
						row.Country = owner.Nationality
					}
				}
			}
		}
		sheet = append(sheet, row)
	}
	return sheet
}

func valueOrEmpty(v *string) string {
	if v == nil {
		return ""
	}
	return *v
}

// GetScreening returns one record with everything the screen shows.
func GetScreening(recordID string) (*ScreeningView, error) {
	var record models.ScreeningRecord
	err := DB.Preload("Subjects").Preload("Evidence.Document").
		Where("id = ?", recordID).First(&record).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, NotFound("Screening not found")
		}
		return nil, err
	}
	normaliseScreeningDates(&record)

	profile, err := loadClient(DB, record.ClientID)
	if err != nil {
		return nil, err
	}
	return &ScreeningView{
		ScreeningRecord: record,
		ClientName:      clientDisplayName(*profile),
		SubjectSheet:    subjectSheet(profile, record.Subjects),
		PortalURL:       screeningPortalURL(),
	}, nil
}

// ListScreenings returns a client's screenings, newest first.
func ListScreenings(clientID string) ([]models.ScreeningRecord, error) {
	records := []models.ScreeningRecord{}
	query := DB.Preload("Subjects").Order("started_at DESC")
	if clientID != "" {
		query = query.Where("client_id = ?", clientID)
	}
	if err := query.Find(&records).Error; err != nil {
		return nil, err
	}
	for i := range records {
		normaliseScreeningDates(&records[i])
	}
	return records, nil
}

// LatestScreening is the current run for a client: the newest completed one
// that nothing has superseded.
func LatestScreening(clientID string) (*models.ScreeningRecord, error) {
	var record models.ScreeningRecord
	err := DB.Preload("Subjects").
		Where("client_id = ? AND superseded_by_id IS NULL", clientID).
		Order("started_at DESC").First(&record).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, err
	}
	normaliseScreeningDates(&record)
	return &record, nil
}

func normaliseScreeningDates(record *models.ScreeningRecord) {
	for _, date := range []**string{&record.ScreenedOn, &record.ValidUntil} {
		if *date != nil {
			trimmed := normaliseDate(**date)
			*date = &trimmed
		}
	}
}

/* ---- Recording the portal's outcome ---- */

type ScreeningSubjectFinding struct {
	SubjectID        string `json:"subject_id"`
	PortalEntityID   string `json:"portal_entity_id"`
	Status           string `json:"status"` // Red | Amber | Green | Grey, as the portal spells it
	Score            int    `json:"score"`
	HitsSanctions    int    `json:"hits_sanctions"`
	HitsPEP          int    `json:"hits_pep"`
	HitsAdverseMedia int    `json:"hits_adverse_media"`
	HitsWatchlist    int    `json:"hits_watchlist"`
	Note             string `json:"note"`
}

// ScreeningFindings is the portal's outcome as the officer records it.
type ScreeningFindings struct {
	PortalProjectID            *int                      `json:"portal_project_id"`
	PortalCaseID               string                    `json:"portal_case_id"`
	PortalEntityID             string                    `json:"portal_entity_id"`
	ScreenedOn                 string                    `json:"screened_on"`
	CaseStatus                 string                    `json:"case_status"`
	CaseScore                  *int                      `json:"case_score"`
	CompositeApplicationStatus string                    `json:"composite_application_status"`
	Subjects                   []ScreeningSubjectFinding `json:"subjects"`
	Summary                    string                    `json:"summary"`
}

// RecordScreeningFindings writes the portal's outcome onto the record. It
// stays open after completion for the portal fields, so a later portal change
// — a review closed, a monitoring hit — can be brought across.
func RecordScreeningFindings(actor *models.User, recordID string, input ScreeningFindings) (*ScreeningView, error) {
	var record models.ScreeningRecord
	if err := DB.Preload("Subjects").Where("id = ?", recordID).First(&record).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, NotFound("Screening not found")
		}
		return nil, err
	}

	before := record
	if caseID := strings.TrimSpace(input.PortalCaseID); caseID != "" {
		if !portalCasePattern.MatchString(caseID) {
			return nil, BadRequest("The portal case id should look like PS.00035898104 or CA12577790L")
		}
		var clash models.ScreeningRecord
		err := DB.Where("portal_case_id = ? AND id <> ?", caseID, record.ID).First(&clash).Error
		if err == nil {
			return nil, Conflict("Portal case " + caseID + " is already recorded against another screening — check the id")
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, err
		}
		record.PortalCaseID = caseID
	}
	if input.PortalProjectID != nil {
		record.PortalProjectID = input.PortalProjectID
	}
	setText(&record.PortalEntityID, input.PortalEntityID)
	if err := setDate(&record.ScreenedOn, input.ScreenedOn, "Screened on"); err != nil {
		return nil, err
	}
	if status := strings.TrimSpace(input.CaseStatus); status != "" {
		outcome, ok := matchChoice(status, screeningOutcomes)
		if !ok {
			return nil, BadRequest("Case status must be Red, Amber, Green or Grey")
		}
		record.Outcome = outcome
	}
	if input.CaseScore != nil {
		if *input.CaseScore < 0 || *input.CaseScore > 10 {
			return nil, BadRequest("Case score runs from 0 to 10")
		}
		record.Score = *input.CaseScore
	}
	if state := strings.TrimSpace(input.CompositeApplicationStatus); state != "" {
		record.ProviderReviewState = matchReviewState(state)
	}
	setText(&record.Summary, input.Summary)

	// Subjects.
	byID := map[string]*models.ScreeningSubject{}
	for i := range record.Subjects {
		byID[record.Subjects[i].ID] = &record.Subjects[i]
	}
	for _, finding := range input.Subjects {
		subject, ok := byID[finding.SubjectID]
		if !ok {
			return nil, BadRequest("Subject " + finding.SubjectID + " does not belong to this screening")
		}
		if status := strings.TrimSpace(finding.Status); status != "" {
			outcome, ok := matchChoice(status, screeningOutcomes)
			if !ok {
				return nil, BadRequest("Subject status must be Red, Amber, Green or Grey")
			}
			subject.Outcome = outcome
		}
		if finding.Score < 0 || finding.Score > 10 {
			return nil, BadRequest("Subject score runs from 0 to 10")
		}
		subject.Score = finding.Score
		subject.HitsSanctions, subject.HitsPEP = finding.HitsSanctions, finding.HitsPEP
		subject.HitsAdverseMedia, subject.HitsWatchlist = finding.HitsAdverseMedia, finding.HitsWatchlist
		setText(&subject.PortalEntityID, finding.PortalEntityID)
		setText(&subject.Note, finding.Note)
	}

	rollUpScreening(&record)

	err := DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Omit("Subjects", "Evidence").Save(&record).Error; err != nil {
			return err
		}
		for i := range record.Subjects {
			if err := tx.Save(&record.Subjects[i]).Error; err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	// A completed record being refreshed can change the client's standing.
	if record.Status == models.ScreeningCompleted && before.Outcome != record.Outcome {
		if err := applyScreeningOutcome(actor, &record, true); err != nil {
			return nil, err
		}
		RecordAudit(actor, AuditModuleRisk, "Refreshed screening from portal", record.ID,
			fmt.Sprintf("Outcome %s → %s (case %s)", before.Outcome, record.Outcome, record.PortalCaseID))
	} else {
		RecordAudit(actor, AuditModuleRisk, "Recorded screening findings", record.ID,
			fmt.Sprintf("Case %s, outcome %s, score %d/10", record.PortalCaseID, record.Outcome, record.Score))
	}
	return GetScreening(record.ID)
}

// matchReviewState maps the portal's composite application status onto ours.
// "Closed - Level 1", "Closed - Project Admin" and the like all mean closed.
func matchReviewState(value string) string {
	folded := foldChoice(value)
	switch {
	case strings.HasPrefix(folded, "closed"):
		return models.ReviewClosed
	case strings.HasPrefix(folded, "needreview"), strings.HasPrefix(folded, "needsreview"):
		return models.ReviewNeedsReview
	default:
		return models.ReviewOpen
	}
}

// rollUpScreening derives the record's outcome, score, hit counts and flags
// from its subjects: the worst subject decides the case.
func rollUpScreening(record *models.ScreeningRecord) {
	worst, score := "", 0
	sanctions, pep, adverse, watchlist := 0, 0, 0, 0
	associateHit := false

	for _, subject := range record.Subjects {
		if outcomeRank(subject.Outcome) > outcomeRank(worst) {
			worst = subject.Outcome
		}
		if subject.Score > score {
			score = subject.Score
		}
		sanctions += subject.HitsSanctions
		pep += subject.HitsPEP
		adverse += subject.HitsAdverseMedia
		watchlist += subject.HitsWatchlist
		if subject.SubjectType == models.SubjectDirector && outcomeRank(subject.Outcome) >= outcomeRank(models.OutcomeAmber) {
			associateHit = true
		}
	}

	// The case status the officer recorded wins where it is worse than the
	// subjects imply — the portal may rate a case on more than its subjects.
	if outcomeRank(record.Outcome) < outcomeRank(worst) {
		record.Outcome = worst
	}
	if record.Score < score {
		record.Score = score
	}
	record.HitsSanctions, record.HitsPEP = sanctions, pep
	record.HitsAdverseMedia, record.HitsWatchlist = adverse, watchlist

	flags := []string{}
	if sanctions > 0 && record.Outcome == models.OutcomeRed {
		flags = append(flags, "SANCTIONS_HIT")
	}
	if pep > 0 {
		flags = append(flags, "PEP")
	}
	if adverse > 0 {
		flags = append(flags, "ADVERSE_MEDIA")
	}
	if watchlist > 0 {
		flags = append(flags, "WATCHLIST")
	}
	if associateHit {
		flags = append(flags, "ASSOCIATE_HIT")
	}
	if record.ProviderReviewState == models.ReviewNeedsReview {
		flags = append(flags, "PORTAL_REVIEW_OPEN")
	}
	if record.Stale {
		flags = append(flags, "STALE")
	}
	record.Flags = strings.Join(flags, ",")
}

func outcomeRank(outcome string) int {
	switch outcome {
	case models.OutcomeGreen:
		return 1
	case models.OutcomeGrey:
		return 2
	case models.OutcomeAmber:
		return 3
	case models.OutcomeRed:
		return 4
	}
	return 0
}

// CompleteScreening closes the recording step. The portal's PDF report is the
// evidence of record, so it must be attached.
func CompleteScreening(actor *models.User, recordID string) (*ScreeningView, error) {
	var record models.ScreeningRecord
	if err := DB.Preload("Subjects").Preload("Evidence").
		Where("id = ?", recordID).First(&record).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, NotFound("Screening not found")
		}
		return nil, err
	}
	if record.Status == models.ScreeningCompleted {
		return nil, Conflict("This screening is already complete")
	}
	if record.PortalCaseID == "" {
		return nil, BadRequest("Record the portal case id before completing the screening")
	}
	if record.Outcome == "" {
		return nil, BadRequest("Record the case status (Red, Amber, Green or Grey)")
	}
	for _, subject := range record.Subjects {
		if subject.Outcome == "" {
			return nil, BadRequest("Record a status for " + subject.DisplayName)
		}
	}
	hasReport := false
	for _, evidence := range record.Evidence {
		if evidence.Kind == models.EvidenceReport {
			hasReport = true
			break
		}
	}
	if hasReport == false && screeningEvidenceRequired() {
		return nil, BadRequest("Attach the portal's PDF report before completing the screening")
	}

	if record.ScreenedOn == nil {
		today := time.Now().Format(dateLayout)
		record.ScreenedOn = &today
	}
	validUntil, err := addDays(*record.ScreenedOn, int(LimitOr(LimitScreeningValidity, 90)))
	if err != nil {
		return nil, err
	}

	now := time.Now()
	record.Status = models.ScreeningCompleted
	record.CompletedAt = &now
	record.ValidUntil = &validUntil
	record.Stale = false
	rollUpScreening(&record)

	// A clean case needs no further judgement; anything else waits for the
	// officer's decision, and RED can never be cleared.
	if record.Outcome == models.OutcomeGreen {
		record.Decision = models.DecisionCleared
		record.DecidedBy = &actor.ID
		record.DecidedAt = &now
		record.DecisionNote = "No hits; cleared on completion."
	}

	err = DB.Transaction(func(tx *gorm.DB) error {
		// Anything earlier is now history.
		if err := tx.Model(&models.ScreeningRecord{}).
			Where("client_id = ? AND id <> ? AND superseded_by_id IS NULL", record.ClientID, record.ID).
			Update("superseded_by_id", record.ID).Error; err != nil {
			return err
		}
		return tx.Omit("Subjects", "Evidence").Save(&record).Error
	})
	if err != nil {
		return nil, err
	}

	if err := applyScreeningOutcome(actor, &record, true); err != nil {
		return nil, err
	}
	RecordAudit(actor, AuditModuleRisk, "Completed compliance screening", record.ID,
		fmt.Sprintf("Case %s, outcome %s, score %d/10, valid to %s",
			record.PortalCaseID, record.Outcome, record.Score, validUntil))
	return GetScreening(record.ID)
}

// DecideScreening records what Compliance concluded.
func DecideScreening(actor *models.User, recordID, decision, note string) (*ScreeningView, error) {
	var record models.ScreeningRecord
	if err := DB.Preload("Subjects").Where("id = ?", recordID).First(&record).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, NotFound("Screening not found")
		}
		return nil, err
	}
	if record.Status != models.ScreeningCompleted {
		return nil, BadRequest("Complete the screening before deciding on it")
	}
	match, ok := matchChoice(decision, screeningDecisions)
	if !ok {
		return nil, BadRequest("Decision must be CLEARED, ESCALATED or DECLINED")
	}
	if match == models.DecisionCleared {
		if record.Outcome == models.OutcomeRed {
			return nil, BadRequest("A RED screening cannot be cleared — it can only be escalated or declined")
		}
		if record.ProviderReviewState == models.ReviewNeedsReview {
			return nil, BadRequest("The portal still has this case under review; close it there, refresh the record, then clear it")
		}
	}
	if match != models.DecisionCleared && strings.TrimSpace(note) == "" {
		return nil, BadRequest("Say why the screening was " + strings.ToLower(match))
	}
	if screeningFourEyes() && record.RecordedBy == actor.ID {
		return nil, Forbidden("The officer who recorded a screening cannot also decide it")
	}

	before := record.Decision
	now := time.Now()
	record.Decision = match
	record.DecidedBy = &actor.ID
	record.DecidedAt = &now
	record.DecisionNote = strings.TrimSpace(note)

	if err := DB.Omit("Subjects", "Evidence").Save(&record).Error; err != nil {
		return nil, err
	}
	if err := applyScreeningOutcome(actor, &record, false); err != nil {
		return nil, err
	}
	RecordAudit(actor, AuditModuleRisk, "Decided compliance screening", record.ID,
		fmt.Sprintf("%s → %s. %s", emptyAs(before, "undecided"), match, record.DecisionNote))

	// A file waiting on this screening moves with the decision — on to the
	// risk assessment when it is cleared, on hold for compliance review when
	// it is not. The officer decides once; the process follows.
	advanceOnScreeningDecision(actor, record.ClientID, match)

	return GetScreening(record.ID)
}

func emptyAs(value, fallback string) string {
	if strings.TrimSpace(value) == "" {
		return fallback
	}
	return value
}

// applyScreeningOutcome writes the compliance rating onto the client and, on
// a RED outcome, suspends their portfolios for review. A legacy client is
// suspended too when the deployment says a sanctions hit should bite — that
// is a sanctions obligation, not a KYC gap.
func applyScreeningOutcome(actor *models.User, record *models.ScreeningRecord, alert bool) error {
	profile, err := getClientProfile(record.ClientID)
	if err != nil {
		return err
	}

	rating := complianceRatingFor(record)
	updates := map[string]any{
		"compliance_risk_rating": rating,
		"compliance_risk_at":     time.Now(),
		"last_screening_id":      record.ID,
	}
	if actor != nil {
		updates["compliance_risk_set_by"] = actor.ID
	}
	updates["overall_risk_rating"] = worseRating(rating, profile.FinancialRiskRating)

	if err := DB.Model(&models.ClientProfile{}).
		Where("client_id = ?", record.ClientID).Updates(updates).Error; err != nil {
		return err
	}

	if record.Outcome == models.OutcomeRed {
		if profile.OnboardingSource != OnboardingSourceHardCopy || legacyRedSuspends() {
			if err := DB.Model(&models.Portfolio{}).
				Where("client_id = ? AND status = ?", record.ClientID, PortfolioActive).
				Updates(map[string]any{"status": PortfolioSuspendedReview}).Error; err != nil {
				return err
			}
		}
		if alert {
			raiseKycAlert(profile, "SCREENING_RED", "Compliance screening",
				fmt.Sprintf("%s: compliance screening returned RED (case %s). Portfolios are suspended for review.",
					clientDisplayName(*profile), record.PortalCaseID))
		}
	}
	return nil
}

// complianceRatingFor reads the client's compliance rating off a screening.
func complianceRatingFor(record *models.ScreeningRecord) string {
	if record.Status != models.ScreeningCompleted {
		return RatingUnassessed
	}
	switch {
	case record.Outcome == models.OutcomeRed || record.Decision == models.DecisionDeclined:
		return RatingProhibited
	case record.HitsPEP > 0 || record.Outcome == models.OutcomeAmber:
		return RatingHigh
	case record.Outcome == models.OutcomeGrey:
		return RatingMedium
	default:
		return RatingLow
	}
}

// worseRating is the overall rating: the worse of the two components.
func worseRating(a, b string) string {
	if a == "" {
		a = RatingUnassessed
	}
	if b == "" {
		b = RatingUnassessed
	}
	if ratingOrder[a] >= ratingOrder[b] {
		return a
	}
	return b
}

/* ---- Evidence ---- */

var screeningDocuments = documentOwner{
	Type:        models.DocumentOwnerScreening,
	StoragePath: "screenings",
	AuditModule: AuditModuleRisk,
	NotFound:    "Document not found on this screening",
	Exists: func(recordID string) error {
		var record models.ScreeningRecord
		if err := DB.Where("id = ?", recordID).First(&record).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return NotFound("Screening not found")
			}
			return err
		}
		return nil
	},
}

// AttachScreeningEvidence files the portal's report or a supporting capture.
func AttachScreeningEvidence(ctx context.Context, actor *models.User, recordID, kind string, upload DocumentUpload) (*models.ScreeningEvidence, error) {
	kind = strings.ToUpper(strings.TrimSpace(kind))
	if kind != models.EvidenceReport {
		kind = models.EvidenceScreenshot
	}
	if strings.TrimSpace(upload.Category) == "" {
		upload.Category = "Screening " + strings.ToLower(kind)
	}

	document, err := attachDocument(ctx, actor, screeningDocuments, recordID, upload)
	if err != nil {
		return nil, err
	}
	evidence := models.ScreeningEvidence{
		ID:                uuid.NewString(),
		ScreeningRecordID: recordID,
		DocumentID:        document.ID,
		Kind:              kind,
		Label:             strings.TrimSpace(upload.Description),
		UploadedBy:        actor.ID,
	}
	if err := DB.Create(&evidence).Error; err != nil {
		return nil, err
	}
	evidence.Document = document
	return &evidence, nil
}

// OpenScreeningEvidence returns an evidence file for download or preview.
func OpenScreeningEvidence(ctx context.Context, recordID, evidenceID string) (*models.Document, ioReadCloser, error) {
	var evidence models.ScreeningEvidence
	err := DB.Where("id = ? AND screening_record_id = ?", evidenceID, recordID).First(&evidence).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil, NotFound("Evidence not found on this screening")
		}
		return nil, nil, err
	}
	return openDocument(ctx, screeningDocuments, recordID, evidence.DocumentID)
}

/* ---- Staleness and expiry ---- */

// MarkScreeningStale is called when a client's directors change: the portal
// case no longer covers the same people.
func MarkScreeningStale(clientID string) error {
	return DB.Model(&models.ScreeningRecord{}).
		Where("client_id = ? AND superseded_by_id IS NULL AND status = ?", clientID, models.ScreeningCompleted).
		Update("stale", true).Error
}

// ScreeningQueueRow is one line of the compliance queue.
type ScreeningQueueRow struct {
	ClientID         string  `json:"client_id"`
	ClientName       string  `json:"client_name"`
	ClientType       string  `json:"client_type"`
	OnboardingSource string  `json:"onboarding_source"`
	OnboardingStatus string  `json:"onboarding_status"`
	ScreeningID      string  `json:"screening_id,omitempty"`
	Status           string  `json:"status,omitempty"`
	Outcome          string  `json:"outcome,omitempty"`
	Score            int     `json:"score"`
	Decision         string  `json:"decision,omitempty"`
	ReviewState      string  `json:"provider_review_state,omitempty"`
	ValidUntil       string  `json:"valid_until,omitempty"`
	Stale            bool    `json:"stale"`
	State            string  `json:"state"` // NONE, IN_PROGRESS, NEEDS_DECISION, EXPIRING, EXPIRED, CURRENT, BLOCKED
	Rating           string  `json:"compliance_risk_rating"`
	PlacementTotal   float64 `json:"placement_total"`
}

// ComplianceQueue lists every client not declined, with where their screening
// stands — new clients first, then legacy clients by size.
func ComplianceQueue(state string) ([]ScreeningQueueRow, error) {
	var profiles []models.ClientProfile
	if err := DB.Preload("IndividualDetails").Preload("CorporateDetails").
		Where("onboarding_status <> ?", StatusRejected).
		Find(&profiles).Error; err != nil {
		return nil, err
	}

	var records []models.ScreeningRecord
	if err := DB.Where("superseded_by_id IS NULL").Order("started_at DESC").Find(&records).Error; err != nil {
		return nil, err
	}
	latest := map[string]models.ScreeningRecord{}
	for _, record := range records {
		if _, seen := latest[record.ClientID]; !seen {
			latest[record.ClientID] = record
		}
	}

	type placementRow struct {
		ClientID string  `gorm:"column:client_id"`
		Total    float64 `gorm:"column:total"`
	}
	var placements []placementRow
	if err := DB.Model(&models.Portfolio{}).
		Select("client_id, COALESCE(SUM(placement_amount), 0) AS total").
		Group("client_id").Scan(&placements).Error; err != nil {
		return nil, err
	}
	placementByClient := map[string]float64{}
	for _, row := range placements {
		placementByClient[row.ClientID] = row.Total
	}

	today := time.Now().Format(dateLayout)
	warnDays := int(LimitOr(LimitScreeningWarnDays, 30))
	want := strings.ToUpper(strings.TrimSpace(state))

	rows := []ScreeningQueueRow{}
	for _, profile := range profiles {
		row := ScreeningQueueRow{
			ClientID:         profile.ClientID,
			ClientName:       clientDisplayName(profile),
			ClientType:       profile.ClientType,
			OnboardingSource: profile.OnboardingSource,
			OnboardingStatus: profile.OnboardingStatus,
			Rating:           emptyAs(profile.ComplianceRiskRating, RatingUnassessed),
			PlacementTotal:   placementByClient[profile.ClientID],
			State:            "NONE",
		}
		if record, ok := latest[profile.ClientID]; ok {
			normaliseScreeningDates(&record)
			row.ScreeningID, row.Status, row.Outcome = record.ID, record.Status, record.Outcome
			row.Score, row.Decision, row.Stale = record.Score, record.Decision, record.Stale
			row.ReviewState = record.ProviderReviewState
			if record.ValidUntil != nil {
				row.ValidUntil = *record.ValidUntil
			}
			row.State = screeningState(record, today, warnDays)
		}
		if want != "" && row.State != want {
			continue
		}
		rows = append(rows, row)
	}

	sortQueue(rows)
	return rows, nil
}

// screeningState places a record for the queue.
func screeningState(record models.ScreeningRecord, today string, warnDays int) string {
	switch {
	case record.Status == models.ScreeningInProgress:
		return "IN_PROGRESS"
	case record.Outcome == models.OutcomeRed || record.Decision == models.DecisionDeclined:
		return "BLOCKED"
	case record.Stale:
		return "STALE"
	case record.Decision == "":
		return "NEEDS_DECISION"
	case record.ValidUntil != nil && *record.ValidUntil < today:
		return "EXPIRED"
	case record.ValidUntil != nil && withinDays(*record.ValidUntil, today, warnDays):
		return "EXPIRING"
	default:
		return "CURRENT"
	}
}

// sortQueue puts new clients before legacy ones, and the largest first.
func sortQueue(rows []ScreeningQueueRow) {
	for i := 1; i < len(rows); i++ {
		for j := i; j > 0; j-- {
			a, b := rows[j-1], rows[j]
			aLegacy := a.OnboardingSource == OnboardingSourceHardCopy
			bLegacy := b.OnboardingSource == OnboardingSourceHardCopy
			if (aLegacy == bLegacy && a.PlacementTotal >= b.PlacementTotal) || (!aLegacy && bLegacy) {
				break
			}
			rows[j-1], rows[j] = rows[j], rows[j-1]
		}
	}
}
