package services

// The conflicts of interest register — Conduct of Business Regs 2011, reg 12.
//
// The regulation asks for three distinct things: conflicts identified,
// documented, and disclosed. A register that treated those as one field could
// not show which had actually happened, so each is a state with its own
// condition attached:
//
//	IDENTIFIED -> MITIGATED   needs a stated measure (how it is managed)
//	MITIGATED  -> DISCLOSED   needs who was told, when, and how
//	any        -> CLOSED      needs a reason the conflict no longer exists
//
// Reviewing an entry is held apart from raising it, for the same reason
// everything else in this system separates those two: a conflict assessed by
// the only person it concerns is not assessed at all.

import (
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"fundmanagementbackend/internal/models"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

func conflictReviewIntervalDays() int { return int(LimitOr(LimitConflictReviewDays, 180)) }

var conflictCategories = map[string]bool{
	models.ConflictCategoryRelatedParty: true, models.ConflictCategoryPersonal: true,
	models.ConflictCategoryGift: true, models.ConflictCategoryOutsideBiz: true,
	models.ConflictCategoryCrossClient: true, models.ConflictCategoryRemuneration: true,
	models.ConflictCategoryDirectorship: true, models.ConflictCategoryOther: true,
}

var conflictPartyTypes = map[string]bool{
	models.ConflictPartyStaff: true, models.ConflictPartyDirector: true,
	models.ConflictPartyClient: true, models.ConflictPartyCounterparty: true,
	models.ConflictPartyRelatedCompany: true,
}

var conflictSeverities = map[string]bool{
	models.ConflictSeverityLow: true, models.ConflictSeverityMedium: true,
	models.ConflictSeverityHigh: true, models.ConflictSeverityMaterial: true,
}

// ConflictView is one entry with what the register works out about it: which
// of reg 12's three requirements it has actually met, and whether it is due a
// look.
type ConflictView struct {
	models.ConflictOfInterest
	Mitigated     bool `json:"mitigated"`
	Disclosed     bool `json:"disclosed"`
	Open          bool `json:"open"`
	ReviewOverdue bool `json:"review_overdue"`
	DaysToReview  int  `json:"days_to_review"`
	DaysOnFile    int  `json:"days_on_file"`
}

// ConflictsOverview is the register at a glance.
type ConflictsOverview struct {
	Total              int64 `json:"total"`
	Identified         int64 `json:"identified"`
	Mitigated          int64 `json:"mitigated"`
	Disclosed          int64 `json:"disclosed"`
	Closed             int64 `json:"closed"`
	AwaitingMitigation int   `json:"awaiting_mitigation"`
	AwaitingDisclosure int   `json:"awaiting_disclosure"`
	ReviewsOverdue     int   `json:"reviews_overdue"`
	ReviewIntervalDays int   `json:"review_interval_days"`
}

// ListConflicts returns the register, live entries first.
func ListConflicts(status, category string) ([]ConflictView, error) {
	query := DB.Model(&models.ConflictOfInterest{})
	switch strings.ToUpper(strings.TrimSpace(status)) {
	case "", "ALL":
	case "OPEN":
		query = query.Where("status <> ?", models.ConflictClosed)
	default:
		query = query.Where("status = ?", strings.ToUpper(strings.TrimSpace(status)))
	}
	if category = strings.ToUpper(strings.TrimSpace(category)); category != "" {
		query = query.Where("category = ?", category)
	}

	var conflicts []models.ConflictOfInterest
	err := query.Order(`CASE WHEN status = 'CLOSED' THEN 1 ELSE 0 END,
		CASE severity WHEN 'MATERIAL' THEN 0 WHEN 'HIGH' THEN 1 WHEN 'MEDIUM' THEN 2 ELSE 3 END,
		identified_on DESC`).Find(&conflicts).Error
	if err != nil {
		return nil, err
	}

	now := time.Now()
	views := make([]ConflictView, 0, len(conflicts))
	for _, conflict := range conflicts {
		views = append(views, describeConflict(conflict, now))
	}
	return views, nil
}

// GetConflict returns one entry.
func GetConflict(conflictID string) (*ConflictView, error) {
	conflict, err := loadConflict(conflictID)
	if err != nil {
		return nil, err
	}
	view := describeConflict(*conflict, time.Now())
	return &view, nil
}

// RecordConflictInput is a conflict as it is first identified.
type RecordConflictInput struct {
	Title             string  `json:"title"`
	Description       string  `json:"description"`
	Category          string  `json:"category"`
	Severity          string  `json:"severity"`
	PartyType         string  `json:"party_type"`
	PartyName         string  `json:"party_name"`
	StaffUserID       *int64  `json:"staff_user_id"`
	ClientID          *string `json:"client_id"`
	PortfolioID       *string `json:"portfolio_id"`
	Counterparty      string  `json:"counterparty"`
	IdentifiedOn      string  `json:"identified_on"`
	MitigationMeasure string  `json:"mitigation_measure"`
}

// RecordConflict puts a conflict on the register. The measure may be stated
// at the same time — often it is obvious and already in place — and the entry
// then opens at MITIGATED rather than needing a second call to say what was
// already true.
func RecordConflict(actor *models.User, input RecordConflictInput) (*ConflictView, error) {
	title := strings.TrimSpace(input.Title)
	if title == "" {
		return nil, BadRequest("Give the conflict a short title")
	}
	description := strings.TrimSpace(input.Description)
	if len(description) < 20 {
		return nil, BadRequest("Describe the conflict in at least 20 characters")
	}
	category := strings.ToUpper(strings.TrimSpace(input.Category))
	if !conflictCategories[category] {
		return nil, BadRequest("Pick what kind of conflict this is")
	}
	partyType := strings.ToUpper(strings.TrimSpace(input.PartyType))
	if !conflictPartyTypes[partyType] {
		return nil, BadRequest("Say whether the conflict is with staff, a director, a client, a counterparty or a related company")
	}
	partyName := strings.TrimSpace(input.PartyName)
	if partyName == "" {
		return nil, BadRequest("Name the party the conflict is with")
	}
	severity := strings.ToUpper(strings.TrimSpace(input.Severity))
	if severity == "" {
		severity = models.ConflictSeverityMedium
	}
	if !conflictSeverities[severity] {
		return nil, BadRequest("Severity must be LOW, MEDIUM, HIGH or MATERIAL")
	}

	identified := time.Now()
	if stated := strings.TrimSpace(input.IdentifiedOn); stated != "" {
		parsed, err := time.Parse(dateLayout, normaliseDate(stated))
		if err != nil {
			return nil, BadRequest("identified_on must be a date formatted YYYY-MM-DD")
		}
		identified = parsed
	}

	// A staff conflict names the user so the register can be read per person
	// at a review; a name that matches no user would make that silently
	// incomplete, so it is refused rather than stored.
	if input.StaffUserID != nil && *input.StaffUserID != 0 {
		var staff models.User
		if err := DB.Where("id = ?", *input.StaffUserID).First(&staff).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil, BadRequest("The member of staff named does not exist")
			}
			return nil, err
		}
		if partyName == "" {
			partyName = staff.Name
		}
	}

	conflict := models.ConflictOfInterest{
		ID:                 uuid.NewString(),
		Title:              title,
		Description:        description,
		Category:           category,
		Severity:           severity,
		PartyType:          partyType,
		PartyName:          partyName,
		StaffUserID:        input.StaffUserID,
		ClientID:           trimmedPointer(input.ClientID),
		PortfolioID:        trimmedPointer(input.PortfolioID),
		Counterparty:       strings.TrimSpace(input.Counterparty),
		IdentifiedOn:       identified.Format(dateLayout),
		IdentifiedByUserID: actor.ID,
		IdentifiedByName:   actor.Name,
		Status:             models.ConflictIdentified,
	}
	if measure := strings.TrimSpace(input.MitigationMeasure); measure != "" {
		conflict.MitigationMeasure = measure
		mitigated := identified.Format(dateLayout)
		conflict.MitigatedOn = &mitigated
		conflict.Status = models.ConflictMitigated
	}
	reviewDue := identified.AddDate(0, 0, conflictReviewIntervalDays()).Format(dateLayout)
	conflict.ReviewDue = &reviewDue

	err := DB.Transaction(func(tx *gorm.DB) error {
		reference, err := nextGovernanceReference(tx, "conflict_reference_seq", "COI")
		if err != nil {
			return err
		}
		conflict.Reference = reference
		return tx.Create(&conflict).Error
	})
	if err != nil {
		return nil, err
	}

	RecordAudit(actor, AuditModuleGovernance, "Recorded conflict of interest", conflict.Reference,
		fmt.Sprintf("%s, %s, with %s (%s)", category, severity, partyName, partyType))
	NotifyRole(NotifyInput{
		Role:    RoleLegal,
		Kind:    "CONFLICT_RECORDED",
		Title:   "Conflict " + conflict.Reference + " recorded",
		Message: title + " — identified by " + actor.Name + ", with " + partyName + ".",
		Link:    "/conflicts/" + conflict.ID,
		Actor:   actor,
	})
	if severity == models.ConflictSeverityMaterial {
		NotifyRole(NotifyInput{
			Role:    RoleCEO,
			Kind:    "CONFLICT_MATERIAL",
			Title:   "Material conflict " + conflict.Reference,
			Message: title + " has been recorded as material and needs disclosure.",
			Link:    "/conflicts/" + conflict.ID,
			Actor:   actor,
		})
	}

	return GetConflict(conflict.ID)
}

// MitigateConflictInput states how the conflict is managed.
type MitigateConflictInput struct {
	MitigationMeasure string `json:"mitigation_measure"`
	MitigatedOn       string `json:"mitigated_on"`
}

// MitigateConflict records the measure — the second of reg 12's three
// requirements. An entry cannot reach it without a measure actually written
// down: "managed" with nothing stated is the thing the regulation exists to
// prevent.
func MitigateConflict(actor *models.User, conflictID string, input MitigateConflictInput) (*ConflictView, error) {
	conflict, err := loadConflict(conflictID)
	if err != nil {
		return nil, err
	}
	if conflict.Status == models.ConflictClosed {
		return nil, Conflict("This conflict is closed")
	}

	measure := strings.TrimSpace(input.MitigationMeasure)
	if len(measure) < 20 {
		return nil, BadRequest("State how the conflict is managed, in at least 20 characters")
	}

	updates := map[string]any{
		"mitigation_measure": measure,
		"updated_at":         time.Now(),
	}
	var mitigatedOn *string
	if err := setDate(&mitigatedOn, input.MitigatedOn, "Date the measure took effect"); err != nil {
		return nil, err
	}
	if mitigatedOn == nil {
		today := time.Now().Format(dateLayout)
		mitigatedOn = &today
	}
	updates["mitigated_on"] = *mitigatedOn
	// Disclosure is further along than mitigation, so an entry already
	// disclosed is not walked backwards by restating the measure.
	if conflict.Status == models.ConflictIdentified {
		updates["status"] = models.ConflictMitigated
	}

	if err := DB.Model(&models.ConflictOfInterest{}).Where("id = ?", conflict.ID).
		Updates(updates).Error; err != nil {
		return nil, err
	}

	RecordAudit(actor, AuditModuleGovernance, "Recorded conflict mitigation", conflict.Reference, measure)
	return GetConflict(conflict.ID)
}

// DiscloseConflictInput records who was told.
type DiscloseConflictInput struct {
	DisclosedTo      string `json:"disclosed_to"`
	DisclosedOn      string `json:"disclosed_on"`
	DisclosureMethod string `json:"disclosure_method"`
	DisclosureNote   string `json:"disclosure_note"`
}

// DiscloseConflict records the disclosure — the third requirement, and the
// one a firm is most likely to have done and not written down. It cannot be
// recorded before the measure is: disclosing a conflict while saying nothing
// about how it is managed tells the affected party only half of what reg 12
// entitles them to.
func DiscloseConflict(actor *models.User, conflictID string, input DiscloseConflictInput) (*ConflictView, error) {
	conflict, err := loadConflict(conflictID)
	if err != nil {
		return nil, err
	}
	if conflict.Status == models.ConflictClosed {
		return nil, Conflict("This conflict is closed")
	}
	if strings.TrimSpace(conflict.MitigationMeasure) == "" {
		return nil, Conflict("Record how the conflict is managed before disclosing it")
	}

	disclosedTo := strings.TrimSpace(input.DisclosedTo)
	if disclosedTo == "" {
		return nil, BadRequest("Name who the conflict was disclosed to")
	}
	method := strings.TrimSpace(input.DisclosureMethod)
	if method == "" {
		return nil, BadRequest("Say how the disclosure was made")
	}

	var disclosedOn *string
	if err := setDate(&disclosedOn, input.DisclosedOn, "Disclosure date"); err != nil {
		return nil, err
	}
	if disclosedOn == nil {
		today := time.Now().Format(dateLayout)
		disclosedOn = &today
	}

	updates := map[string]any{
		"status":            models.ConflictDisclosed,
		"disclosed_to":      disclosedTo,
		"disclosed_on":      *disclosedOn,
		"disclosure_method": method,
		"disclosure_note":   strings.TrimSpace(input.DisclosureNote),
		"updated_at":        time.Now(),
	}
	if err := DB.Model(&models.ConflictOfInterest{}).Where("id = ?", conflict.ID).
		Updates(updates).Error; err != nil {
		return nil, err
	}

	RecordAudit(actor, AuditModuleGovernance, "Disclosed conflict of interest", conflict.Reference,
		"To "+disclosedTo+" on "+*disclosedOn+" by "+method)
	return GetConflict(conflict.ID)
}

// ReviewConflictInput is the periodic look at a managed conflict.
type ReviewConflictInput struct {
	Note      string `json:"note"`
	ReviewDue string `json:"review_due"`
}

// ReviewConflict is a second pair of eyes on the entry, and what moves the
// review clock forward.
//
// Whoever identified the conflict cannot review it. That is the point of the
// review: a conflict is by definition a matter in which somebody's judgement
// is compromised, and the register is worth nothing if the person whose
// interest is at stake is also the person confirming it is under control.
func ReviewConflict(actor *models.User, conflictID string, input ReviewConflictInput) (*ConflictView, error) {
	conflict, err := loadConflict(conflictID)
	if err != nil {
		return nil, err
	}
	if conflict.IdentifiedByUserID == actor.ID {
		return nil, Forbidden("Whoever identified a conflict cannot also review it")
	}
	if conflict.StaffUserID != nil && *conflict.StaffUserID == actor.ID {
		return nil, Forbidden("A conflict cannot be reviewed by the person it concerns")
	}
	note := strings.TrimSpace(input.Note)
	if len(note) < 10 {
		return nil, BadRequest("Write at least 10 characters on what the review found")
	}

	now := time.Now()
	updates := map[string]any{
		"reviewed_by_user_id": actor.ID,
		"reviewed_by_name":    actor.Name,
		"reviewed_at":         now,
		"review_note":         note,
		"updated_at":          now,
	}
	var reviewDue *string
	if err := setDate(&reviewDue, input.ReviewDue, "Next review date"); err != nil {
		return nil, err
	}
	if reviewDue == nil {
		next := now.AddDate(0, 0, conflictReviewIntervalDays()).Format(dateLayout)
		reviewDue = &next
	}
	updates["review_due"] = *reviewDue

	if err := DB.Model(&models.ConflictOfInterest{}).Where("id = ?", conflict.ID).
		Updates(updates).Error; err != nil {
		return nil, err
	}

	RecordAudit(actor, AuditModuleGovernance, "Reviewed conflict of interest", conflict.Reference, note)
	return GetConflict(conflict.ID)
}

// CloseConflictInput retires an entry.
type CloseConflictInput struct {
	ClosureNote string `json:"closure_note"`
	ClosedOn    string `json:"closed_on"`
}

// CloseConflict retires an entry because the conflict no longer exists — the
// member of staff left, the directorship ended, the mandate closed. The
// reason is required and the entry stays on the register: reg 12 asks what
// conflicts the firm has identified, and a deleted entry answers nothing.
func CloseConflict(actor *models.User, conflictID string, input CloseConflictInput) (*ConflictView, error) {
	conflict, err := loadConflict(conflictID)
	if err != nil {
		return nil, err
	}
	if conflict.Status == models.ConflictClosed {
		return nil, Conflict("This conflict is already closed")
	}
	note := strings.TrimSpace(input.ClosureNote)
	if len(note) < 10 {
		return nil, BadRequest("Say why the conflict no longer exists, in at least 10 characters")
	}

	var closedOn *string
	if err := setDate(&closedOn, input.ClosedOn, "Closure date"); err != nil {
		return nil, err
	}
	if closedOn == nil {
		today := time.Now().Format(dateLayout)
		closedOn = &today
	}

	if err := DB.Model(&models.ConflictOfInterest{}).Where("id = ?", conflict.ID).
		Updates(map[string]any{
			"status":            models.ConflictClosed,
			"closed_on":         *closedOn,
			"closure_note":      note,
			"closed_by_user_id": actor.ID,
			"review_due":        nil,
			"updated_at":        time.Now(),
		}).Error; err != nil {
		return nil, err
	}

	RecordAudit(actor, AuditModuleGovernance, "Closed conflict of interest", conflict.Reference, note)
	return GetConflict(conflict.ID)
}

// GetConflictsOverview counts the register and says how much of reg 12 is
// outstanding: entries with no measure, measures never disclosed, and entries
// past their review date.
func GetConflictsOverview() (*ConflictsOverview, error) {
	overview := ConflictsOverview{ReviewIntervalDays: conflictReviewIntervalDays()}

	type row struct {
		Status string
		Count  int64
	}
	var rows []row
	if err := DB.Model(&models.ConflictOfInterest{}).
		Select("status, count(*) AS count").Group("status").Scan(&rows).Error; err != nil {
		return nil, err
	}
	for _, r := range rows {
		overview.Total += r.Count
		switch r.Status {
		case models.ConflictIdentified:
			overview.Identified += r.Count
		case models.ConflictMitigated:
			overview.Mitigated += r.Count
		case models.ConflictDisclosed:
			overview.Disclosed += r.Count
		case models.ConflictClosed:
			overview.Closed += r.Count
		}
	}

	var live []models.ConflictOfInterest
	if err := DB.Where("status <> ?", models.ConflictClosed).Find(&live).Error; err != nil {
		return nil, err
	}
	now := time.Now()
	for _, conflict := range live {
		view := describeConflict(conflict, now)
		if !view.Mitigated {
			overview.AwaitingMitigation++
		}
		if view.Mitigated && !view.Disclosed {
			overview.AwaitingDisclosure++
		}
		if view.ReviewOverdue {
			overview.ReviewsOverdue++
		}
	}
	return &overview, nil
}

// RunConflictReviewSweep tells legal which entries are past their review
// date. A managed conflict does not stay managed on its own, and an entry
// nobody looks at again is indistinguishable from one that was never real.
func RunConflictReviewSweep(now time.Time) (int, error) {
	var live []models.ConflictOfInterest
	if err := DB.Where("status <> ?", models.ConflictClosed).Find(&live).Error; err != nil {
		return 0, err
	}

	overdue := make([]string, 0)
	for _, conflict := range live {
		if describeConflict(conflict, now).ReviewOverdue {
			overdue = append(overdue, conflict.Reference)
		}
	}
	if len(overdue) == 0 {
		return 0, nil
	}

	NotifyRole(NotifyInput{
		Role:  RoleLegal,
		Kind:  "CONFLICT_REVIEW_DUE",
		Title: fmt.Sprintf("%d conflict register entries are due review", len(overdue)),
		Message: "Past their review date: " + strings.Join(overdue, ", ") +
			fmt.Sprintf(". The register is reviewed every %d days.", conflictReviewIntervalDays()),
		Link: "/conflicts",
	})
	return len(overdue), nil
}

// StartGovernanceMonitor reads both registers' clocks on a timer: reg 16's
// three-monthly updates and 24-hour escalations, and the firm's own conflict
// review interval. Same shape as StartKycMonitor — one pass on boot so a
// deployment that has been down does not wait a full interval to notice what
// fell due while it was off, then once per interval.
func StartGovernanceMonitor(interval time.Duration) {
	run := func() {
		if _, err := RunComplaintSweep(time.Now()); err != nil {
			slog.Error("Complaint sweep failed", "error", err)
		}
		if _, err := RunConflictReviewSweep(time.Now()); err != nil {
			slog.Error("Conflict review sweep failed", "error", err)
		}
	}
	go func() {
		run()
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for range ticker.C {
			run()
		}
	}()
	slog.Info("Governance register monitor scheduled", "interval", interval)
}

/* ---- internals -------------------------------------------------------- */

func describeConflict(conflict models.ConflictOfInterest, now time.Time) ConflictView {
	view := ConflictView{ConflictOfInterest: conflict}
	today := now.Truncate(24 * time.Hour)

	view.Mitigated = strings.TrimSpace(conflict.MitigationMeasure) != "" && conflict.MitigatedOn != nil
	view.Disclosed = conflict.DisclosedOn != nil
	view.Open = conflict.Status != models.ConflictClosed

	if identified, err := time.Parse(dateLayout, normaliseDate(conflict.IdentifiedOn)); err == nil {
		end := today
		if conflict.ClosedOn != nil {
			if closed, err := time.Parse(dateLayout, normaliseDate(*conflict.ClosedOn)); err == nil {
				end = closed
			}
		}
		view.DaysOnFile = int(end.Sub(identified).Hours() / 24)
	}
	if conflict.ReviewDue != nil && view.Open {
		if due, err := time.Parse(dateLayout, normaliseDate(*conflict.ReviewDue)); err == nil {
			view.DaysToReview = int(due.Sub(today).Hours() / 24)
			view.ReviewOverdue = view.DaysToReview < 0
		}
	}
	return view
}

func loadConflict(conflictID string) (*models.ConflictOfInterest, error) {
	var conflict models.ConflictOfInterest
	if err := DB.Where("id = ?", conflictID).First(&conflict).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, NotFound("Conflict of interest not found")
		}
		return nil, err
	}
	return &conflict, nil
}
