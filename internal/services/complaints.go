package services

// The complaints register — Conduct of Business Regs 2011, reg 16.
//
// The regulation asks for four things, and each is a rule in this file rather
// than a convention somebody is expected to follow:
//
//   - a register, with an owner per complaint (nothing is logged ownerless);
//   - the complainant updated at least every three months (NextUpdateDue,
//     moved forward only by an update that actually went to them);
//   - a complaint unresolved after three months reported to the CMA within
//     24 hours (the sweep sets the deadline and tells compliance);
//   - the outcome put to the complainant before the file is closed
//     (CloseComplaint refuses otherwise).
//
// All four intervals are limits in the risk-appetite register, not constants
// here: the CMA has moved them before and will again.

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"fundmanagementbackend/internal/models"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// How long the firm has, and how often it must report. Defaults are reg 16 as
// it stands; the published limits register overrides them.
func complaintUpdateIntervalDays() int { return int(LimitOr(LimitComplaintUpdateDays, 90)) }
func complaintEscalationDays() int     { return int(LimitOr(LimitComplaintEscalationDays, 90)) }
func complaintNotifyHours() int        { return int(LimitOr(LimitComplaintNotifyHours, 24)) }

var complaintChannels = map[string]bool{
	models.ComplaintChannelEmail: true, models.ComplaintChannelPhone: true,
	models.ComplaintChannelLetter: true, models.ComplaintChannelInPerson: true,
	models.ComplaintChannelRegulator: true, models.ComplaintChannelOther: true,
}

var complaintCategories = map[string]bool{
	models.ComplaintCategoryService: true, models.ComplaintCategoryFees: true,
	models.ComplaintCategoryPerformance: true, models.ComplaintCategoryStatement: true,
	models.ComplaintCategoryUnauthorised: true, models.ComplaintCategoryDataPrivacy: true,
	models.ComplaintCategoryMisselling: true, models.ComplaintCategoryStaffConduct: true,
	models.ComplaintCategoryOther: true,
}

var complaintSeverities = map[string]bool{
	models.ComplaintSeverityLow: true, models.ComplaintSeverityMedium: true,
	models.ComplaintSeverityHigh: true, models.ComplaintSeverityMaterial: true,
}

// ComplaintView is one complaint with what the register works out about it:
// how long it has been open, whether the complainant is owed an update, and
// whether it has become reportable.
type ComplaintView struct {
	models.Complaint
	DaysOpen         int  `json:"days_open"`
	UpdateOverdue    bool `json:"update_overdue"`
	DaysToNextUpdate int  `json:"days_to_next_update"`
	// Past the escalation threshold and not yet reported — the state reg 16
	// gives the firm 24 hours to clear.
	EscalationDue   bool `json:"escalation_due"`
	HoursToEscalate int  `json:"hours_to_escalate"`
	Open            bool `json:"open"`
}

// ComplaintsOverview is the register at a glance, for the screen header and
// the dashboard.
type ComplaintsOverview struct {
	Total              int64 `json:"total"`
	Open               int64 `json:"open"`
	Resolved           int64 `json:"resolved"`
	Closed             int64 `json:"closed"`
	UpdatesOverdue     int   `json:"updates_overdue"`
	AwaitingCMAReport  int   `json:"awaiting_cma_report"`
	ReportedToCMA      int64 `json:"reported_to_cma"`
	UpdateIntervalDays int   `json:"update_interval_days"`
	EscalationDays     int   `json:"escalation_days"`
	NotifyHours        int   `json:"notify_hours"`
}

// ListComplaints returns the register, the files still needing work first and
// the newest within that, which is the order a desk wants to read it in.
func ListComplaints(status, ownerScope string, actor *models.User) ([]ComplaintView, error) {
	query := DB.Model(&models.Complaint{})
	switch strings.ToUpper(strings.TrimSpace(status)) {
	case "", "ALL":
	case "OPEN":
		query = query.Where("status IN ?", openComplaintStatuses())
	default:
		query = query.Where("status = ?", strings.ToUpper(strings.TrimSpace(status)))
	}
	if strings.EqualFold(strings.TrimSpace(ownerScope), "MINE") && actor != nil {
		query = query.Where("owner_user_id = ?", actor.ID)
	}

	var complaints []models.Complaint
	err := query.Order(`CASE WHEN status IN ('OPEN','INVESTIGATING','AWAITING_COMPLAINANT') THEN 0 ELSE 1 END,
		received_on DESC`).Find(&complaints).Error
	if err != nil {
		return nil, err
	}

	now := time.Now()
	views := make([]ComplaintView, 0, len(complaints))
	for _, complaint := range complaints {
		views = append(views, describeComplaint(complaint, now))
	}
	return views, nil
}

// GetComplaint returns one file with its whole history, oldest entry first.
func GetComplaint(complaintID string) (*ComplaintView, error) {
	var complaint models.Complaint
	err := DB.Preload("Updates", func(db *gorm.DB) *gorm.DB {
		return db.Order("created_at ASC")
	}).Where("id = ?", complaintID).First(&complaint).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, NotFound("Complaint not found")
		}
		return nil, err
	}
	view := describeComplaint(complaint, time.Now())
	return &view, nil
}

// LogComplaintInput is a complaint as it is first taken down.
type LogComplaintInput struct {
	ComplainantName  string  `json:"complainant_name"`
	ComplainantEmail string  `json:"complainant_email"`
	ComplainantPhone string  `json:"complainant_phone"`
	ClientID         *string `json:"client_id"`
	PortfolioID      *string `json:"portfolio_id"`
	TransactionID    *string `json:"transaction_id"`
	OrderID          *string `json:"order_id"`
	Channel          string  `json:"channel"`
	Category         string  `json:"category"`
	Severity         string  `json:"severity"`
	Summary          string  `json:"summary"`
	ReceivedOn       string  `json:"received_on"`
	AcknowledgedOn   string  `json:"acknowledged_on"`
	OwnerUserID      int64   `json:"owner_user_id"`
	NotifiableBreach bool    `json:"notifiable_breach"`
}

// LogComplaint puts a complaint on the register. The three-monthly clock
// starts from the date it was received, not the date somebody got round to
// typing it in, which is why ReceivedOn is the preparer's to state and is
// refused if it is in the future.
func LogComplaint(actor *models.User, input LogComplaintInput) (*ComplaintView, error) {
	name := strings.TrimSpace(input.ComplainantName)
	if name == "" {
		return nil, BadRequest("Name the person or entity complaining")
	}
	summary := strings.TrimSpace(input.Summary)
	if len(summary) < 20 {
		return nil, BadRequest("Describe the complaint in at least 20 characters")
	}
	channel := strings.ToUpper(strings.TrimSpace(input.Channel))
	if !complaintChannels[channel] {
		return nil, BadRequest("Say how the complaint reached the firm")
	}
	category := strings.ToUpper(strings.TrimSpace(input.Category))
	if !complaintCategories[category] {
		return nil, BadRequest("Pick what the complaint is about")
	}
	severity := strings.ToUpper(strings.TrimSpace(input.Severity))
	if severity == "" {
		severity = models.ComplaintSeverityMedium
	}
	if !complaintSeverities[severity] {
		return nil, BadRequest("Severity must be LOW, MEDIUM, HIGH or MATERIAL")
	}

	received, err := time.Parse(dateLayout, normaliseDate(strings.TrimSpace(input.ReceivedOn)))
	if err != nil {
		return nil, BadRequest("received_on must be a date formatted YYYY-MM-DD")
	}
	today := time.Now().Truncate(24 * time.Hour)
	if received.After(today.Add(24 * time.Hour)) {
		return nil, BadRequest("A complaint cannot be recorded as received in the future")
	}

	owner, err := complaintOwner(input.OwnerUserID, actor)
	if err != nil {
		return nil, err
	}

	clientName := ""
	if input.ClientID != nil && strings.TrimSpace(*input.ClientID) != "" {
		profile, err := getClientProfile(strings.TrimSpace(*input.ClientID))
		if err != nil {
			return nil, err
		}
		clientName = clientDisplayName(*profile)
	}

	complaint := models.Complaint{
		ID:               uuid.NewString(),
		ClientID:         trimmedPointer(input.ClientID),
		ClientName:       clientName,
		ComplainantName:  name,
		ComplainantEmail: NormalizeEmail(input.ComplainantEmail),
		ComplainantPhone: strings.TrimSpace(input.ComplainantPhone),
		Channel:          channel,
		Category:         category,
		Severity:         severity,
		Summary:          summary,
		PortfolioID:      trimmedPointer(input.PortfolioID),
		TransactionID:    trimmedPointer(input.TransactionID),
		OrderID:          trimmedPointer(input.OrderID),
		ReceivedOn:       received.Format(dateLayout),
		OwnerUserID:      owner.ID,
		OwnerName:        owner.Name,
		Status:           models.ComplaintOpen,
		NotifiableBreach: input.NotifiableBreach,
		CreatedByUserID:  actor.ID,
	}
	if err := setDate(&complaint.AcknowledgedOn, input.AcknowledgedOn, "Acknowledgement date"); err != nil {
		return nil, err
	}
	due := received.AddDate(0, 0, complaintUpdateIntervalDays()).Format(dateLayout)
	complaint.NextUpdateDue = &due

	err = DB.Transaction(func(tx *gorm.DB) error {
		reference, err := nextGovernanceReference(tx, "complaint_reference_seq", "CMP")
		if err != nil {
			return err
		}
		complaint.Reference = reference
		if err := tx.Omit("Updates").Create(&complaint).Error; err != nil {
			return err
		}
		return appendComplaintUpdate(tx, complaint.ID, actor, models.ComplaintUpdate{
			UpdateType: models.ComplaintUpdateStatus,
			Note:       "Complaint logged and assigned to " + owner.Name,
		})
	})
	if err != nil {
		return nil, err
	}

	RecordAudit(actor, AuditModuleGovernance, "Logged complaint", complaint.Reference,
		fmt.Sprintf("%s, %s, received %s, owner %s", category, severity,
			complaint.ReceivedOn, owner.Name))
	NotifyRole(NotifyInput{
		Role:    RoleLegal,
		Kind:    "COMPLAINT_LOGGED",
		Title:   "Complaint " + complaint.Reference + " logged",
		Message: name + " has complained about " + strings.ToLower(category) + ". Owner: " + owner.Name + ".",
		Link:    "/complaints/" + complaint.ID,
		Actor:   actor,
	})
	if complaint.NotifiableBreach {
		notifyMaterialComplaint(actor, complaint)
	}

	return GetComplaint(complaint.ID)
}

// AddComplaintUpdateInput is one entry on the file.
type AddComplaintUpdateInput struct {
	UpdateType        string `json:"update_type"`
	Note              string `json:"note"`
	SentToComplainant bool   `json:"sent_to_complainant"`
	SentOn            string `json:"sent_on"`
	Channel           string `json:"channel"`
}

// AddComplaintUpdate appends to the history. Only an update that actually
// went to the complainant moves the three-monthly clock: an internal note is
// worth keeping but does not discharge reg 16, and treating it as though it
// did is exactly how a firm ends up reporting a complaint it thought it had
// been updating.
func AddComplaintUpdate(actor *models.User, complaintID string, input AddComplaintUpdateInput) (*ComplaintView, error) {
	complaint, err := loadComplaint(complaintID)
	if err != nil {
		return nil, err
	}
	if complaint.Status == models.ComplaintClosed {
		return nil, Conflict("This complaint is closed. Reopen it before adding to the file")
	}

	note := strings.TrimSpace(input.Note)
	if len(note) < 10 {
		return nil, BadRequest("Write at least 10 characters on the file")
	}
	updateType := strings.ToUpper(strings.TrimSpace(input.UpdateType))
	if updateType == "" {
		updateType = models.ComplaintUpdateProgress
	}

	entry := models.ComplaintUpdate{
		UpdateType:        updateType,
		Note:              note,
		SentToComplainant: input.SentToComplainant,
		Channel:           strings.ToUpper(strings.TrimSpace(input.Channel)),
	}
	if input.SentToComplainant {
		sentOn := strings.TrimSpace(input.SentOn)
		if sentOn == "" {
			sentOn = time.Now().Format(dateLayout)
		}
		if err := setDate(&entry.SentOn, sentOn, "Date the update was sent"); err != nil {
			return nil, err
		}
	}

	err = DB.Transaction(func(tx *gorm.DB) error {
		if err := appendComplaintUpdate(tx, complaint.ID, actor, entry); err != nil {
			return err
		}
		if !input.SentToComplainant {
			return nil
		}
		sent, err := time.Parse(dateLayout, *entry.SentOn)
		if err != nil {
			return err
		}
		due := sent.AddDate(0, 0, complaintUpdateIntervalDays()).Format(dateLayout)
		return tx.Model(&models.Complaint{}).Where("id = ?", complaint.ID).
			Updates(map[string]any{"next_update_due": due, "updated_at": time.Now()}).Error
	})
	if err != nil {
		return nil, err
	}

	RecordAudit(actor, AuditModuleGovernance, "Updated complaint", complaint.Reference, updateType)
	return GetComplaint(complaint.ID)
}

// SetComplaintStatusInput moves a file between the working states.
type SetComplaintStatusInput struct {
	Status string `json:"status"`
	Note   string `json:"note"`
}

// SetComplaintStatus moves a complaint between OPEN, INVESTIGATING,
// AWAITING_COMPLAINANT and WITHDRAWN. Resolving and closing are their own
// endpoints: each has a condition attached that a free status change would
// let a caller walk straight past.
func SetComplaintStatus(actor *models.User, complaintID string, input SetComplaintStatusInput) (*ComplaintView, error) {
	complaint, err := loadComplaint(complaintID)
	if err != nil {
		return nil, err
	}

	status := strings.ToUpper(strings.TrimSpace(input.Status))
	allowed := map[string]bool{
		models.ComplaintOpen: true, models.ComplaintInvestigating: true,
		models.ComplaintAwaiting: true, models.ComplaintWithdrawn: true,
	}
	if !allowed[status] {
		return nil, BadRequest("Status must be OPEN, INVESTIGATING, AWAITING_COMPLAINANT or WITHDRAWN")
	}
	if complaint.Status == models.ComplaintClosed {
		return nil, Conflict("This complaint is closed")
	}
	note := strings.TrimSpace(input.Note)
	if status == models.ComplaintWithdrawn && len(note) < 10 {
		return nil, BadRequest("Record who withdrew the complaint and when, in at least 10 characters")
	}

	err = DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(&models.Complaint{}).Where("id = ?", complaint.ID).
			Updates(map[string]any{"status": status, "updated_at": time.Now()}).Error; err != nil {
			return err
		}
		detail := "Status moved from " + complaint.Status + " to " + status
		if note != "" {
			detail += " — " + note
		}
		return appendComplaintUpdate(tx, complaint.ID, actor, models.ComplaintUpdate{
			UpdateType: models.ComplaintUpdateStatus, Note: detail,
		})
	})
	if err != nil {
		return nil, err
	}

	RecordAudit(actor, AuditModuleGovernance, "Changed complaint status", complaint.Reference,
		complaint.Status+" → "+status)
	return GetComplaint(complaint.ID)
}

// ResolveComplaintInput carries the outcome and whether it has gone out.
type ResolveComplaintInput struct {
	Outcome       string `json:"outcome"`
	OutcomeSentOn string `json:"outcome_sent_on"`
	Channel       string `json:"channel"`
	ResolvedOn    string `json:"resolved_on"`
}

// ResolveComplaint records what was decided. The outcome may be stated before
// it has been communicated — that is the ordinary sequence — but the file
// cannot then be closed until OutcomeSentOn says it reached the complainant.
func ResolveComplaint(actor *models.User, complaintID string, input ResolveComplaintInput) (*ComplaintView, error) {
	complaint, err := loadComplaint(complaintID)
	if err != nil {
		return nil, err
	}
	if complaint.Status == models.ComplaintClosed {
		return nil, Conflict("This complaint is already closed")
	}

	outcome := strings.TrimSpace(input.Outcome)
	if len(outcome) < 20 {
		return nil, BadRequest("State the outcome in at least 20 characters")
	}

	updates := map[string]any{
		"status":     models.ComplaintResolved,
		"outcome":    outcome,
		"updated_at": time.Now(),
	}
	var resolvedOn *string
	if err := setDate(&resolvedOn, input.ResolvedOn, "Resolution date"); err != nil {
		return nil, err
	}
	if resolvedOn == nil {
		today := time.Now().Format(dateLayout)
		resolvedOn = &today
	}
	updates["resolved_on"] = *resolvedOn

	var sentOn *string
	if err := setDate(&sentOn, input.OutcomeSentOn, "Date the outcome was sent"); err != nil {
		return nil, err
	}
	if sentOn != nil {
		updates["outcome_sent_on"] = *sentOn
	}

	err = DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(&models.Complaint{}).Where("id = ?", complaint.ID).
			Updates(updates).Error; err != nil {
			return err
		}
		entry := models.ComplaintUpdate{
			UpdateType: models.ComplaintUpdateOutcome,
			Note:       outcome,
			Channel:    strings.ToUpper(strings.TrimSpace(input.Channel)),
		}
		if sentOn != nil {
			entry.SentToComplainant = true
			entry.SentOn = sentOn
		}
		return appendComplaintUpdate(tx, complaint.ID, actor, entry)
	})
	if err != nil {
		return nil, err
	}

	RecordAudit(actor, AuditModuleGovernance, "Resolved complaint", complaint.Reference, outcome)
	return GetComplaint(complaint.ID)
}

// CloseComplaintInput is the sign-off.
type CloseComplaintInput struct {
	OutcomeSentOn string `json:"outcome_sent_on"`
	Note          string `json:"note"`
}

// CloseComplaint is the sign-off that a file is finished.
//
// Two conditions, both deliberate. The outcome must have reached the
// complainant — reg 16 is not satisfied by a file resolved only internally.
// And the owner who investigated it cannot be the one who closes it: a
// complaint is a judgement about the firm's own conduct, and the same
// separation this system applies to orders, allocations and the CMA return
// applies here for the same reason.
func CloseComplaint(actor *models.User, complaintID string, input CloseComplaintInput) (*ComplaintView, error) {
	complaint, err := loadComplaint(complaintID)
	if err != nil {
		return nil, err
	}
	if complaint.Status == models.ComplaintClosed {
		return nil, Conflict("This complaint is already closed")
	}
	if complaint.OwnerUserID == actor.ID {
		return nil, Forbidden("Whoever owns a complaint cannot also close it — ask compliance or legal to sign it off")
	}
	if strings.TrimSpace(complaint.Outcome) == "" {
		return nil, Conflict("Record the outcome before closing the complaint")
	}

	sentOn := complaint.OutcomeSentOn
	if err := setDate(&sentOn, input.OutcomeSentOn, "Date the outcome was sent"); err != nil {
		return nil, err
	}
	if sentOn == nil {
		return nil, Conflict("The outcome has not been sent to the complainant yet, so the complaint cannot be closed")
	}

	now := time.Now()
	err = DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(&models.Complaint{}).Where("id = ?", complaint.ID).
			Updates(map[string]any{
				"status":            models.ComplaintClosed,
				"outcome_sent_on":   *sentOn,
				"closed_by_user_id": actor.ID,
				"closed_at":         now,
				"next_update_due":   nil,
				"updated_at":        now,
			}).Error; err != nil {
			return err
		}
		note := strings.TrimSpace(input.Note)
		if note == "" {
			note = "Closed; outcome sent to the complainant on " + *sentOn
		}
		return appendComplaintUpdate(tx, complaint.ID, actor, models.ComplaintUpdate{
			UpdateType: models.ComplaintUpdateStatus, Note: note,
		})
	})
	if err != nil {
		return nil, err
	}

	RecordAudit(actor, AuditModuleGovernance, "Closed complaint", complaint.Reference,
		"Outcome sent "+*sentOn)
	return GetComplaint(complaint.ID)
}

// EscalateComplaintInput records the report that went to the regulator.
type EscalateComplaintInput struct {
	Note       string `json:"note"`
	ReportedOn string `json:"reported_on"`
}

// EscalateComplaint records that the CMA has been told, which is the act reg
// 16 requires within 24 hours of a complaint passing three months unresolved.
// Recording it is what stops the sweep chasing it, so the note is required:
// an escalation with nothing written down cannot be evidenced to the
// regulator that asked for it.
func EscalateComplaint(actor *models.User, complaintID string, input EscalateComplaintInput) (*ComplaintView, error) {
	complaint, err := loadComplaint(complaintID)
	if err != nil {
		return nil, err
	}
	if complaint.EscalatedAt != nil {
		return nil, Conflict("This complaint has already been reported to the CMA")
	}
	note := strings.TrimSpace(input.Note)
	if len(note) < 20 {
		return nil, BadRequest("Record what was reported to the CMA, in at least 20 characters")
	}

	reported := time.Now()
	if stated := strings.TrimSpace(input.ReportedOn); stated != "" {
		parsed, err := time.Parse(dateLayout, normaliseDate(stated))
		if err != nil {
			return nil, BadRequest("reported_on must be a date formatted YYYY-MM-DD")
		}
		reported = parsed
	}

	err = DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(&models.Complaint{}).Where("id = ?", complaint.ID).
			Updates(map[string]any{
				"escalated_at":         reported,
				"escalated_by_user_id": actor.ID,
				"escalation_note":      note,
				"updated_at":           time.Now(),
			}).Error; err != nil {
			return err
		}
		return appendComplaintUpdate(tx, complaint.ID, actor, models.ComplaintUpdate{
			UpdateType: models.ComplaintUpdateEscalation,
			Note:       "Reported to the CMA: " + note,
		})
	})
	if err != nil {
		return nil, err
	}

	RecordAudit(actor, AuditModuleGovernance, "Reported complaint to the CMA", complaint.Reference, note)
	return GetComplaint(complaint.ID)
}

// ReopenComplaint returns a closed file to the register — a complainant who
// comes back on the same matter is the same complaint, not a new one, and the
// register should say so.
func ReopenComplaint(actor *models.User, complaintID, reason string) (*ComplaintView, error) {
	complaint, err := loadComplaint(complaintID)
	if err != nil {
		return nil, err
	}
	if complaint.Status != models.ComplaintClosed {
		return nil, Conflict("This complaint is not closed")
	}
	reason = strings.TrimSpace(reason)
	if len(reason) < 10 {
		return nil, BadRequest("Say why the complaint is being reopened, in at least 10 characters")
	}

	due := time.Now().AddDate(0, 0, complaintUpdateIntervalDays()).Format(dateLayout)
	err = DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(&models.Complaint{}).Where("id = ?", complaint.ID).
			Updates(map[string]any{
				"status":            models.ComplaintInvestigating,
				"closed_by_user_id": nil,
				"closed_at":         nil,
				"next_update_due":   due,
				"updated_at":        time.Now(),
			}).Error; err != nil {
			return err
		}
		return appendComplaintUpdate(tx, complaint.ID, actor, models.ComplaintUpdate{
			UpdateType: models.ComplaintUpdateStatus, Note: "Reopened — " + reason,
		})
	})
	if err != nil {
		return nil, err
	}

	RecordAudit(actor, AuditModuleGovernance, "Reopened complaint", complaint.Reference, reason)
	return GetComplaint(complaint.ID)
}

// ReassignComplaint moves ownership. The handover is written on the file,
// because "who was answerable when" is the first thing asked of a complaint
// that went quiet.
func ReassignComplaint(actor *models.User, complaintID string, ownerUserID int64) (*ComplaintView, error) {
	complaint, err := loadComplaint(complaintID)
	if err != nil {
		return nil, err
	}
	owner, err := complaintOwner(ownerUserID, nil)
	if err != nil {
		return nil, err
	}
	if owner.ID == complaint.OwnerUserID {
		return GetComplaint(complaint.ID)
	}

	err = DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(&models.Complaint{}).Where("id = ?", complaint.ID).
			Updates(map[string]any{
				"owner_user_id": owner.ID, "owner_name": owner.Name, "updated_at": time.Now(),
			}).Error; err != nil {
			return err
		}
		return appendComplaintUpdate(tx, complaint.ID, actor, models.ComplaintUpdate{
			UpdateType: models.ComplaintUpdateStatus,
			Note:       "Owner changed from " + complaint.OwnerName + " to " + owner.Name,
		})
	})
	if err != nil {
		return nil, err
	}

	RecordAudit(actor, AuditModuleGovernance, "Reassigned complaint", complaint.Reference,
		complaint.OwnerName+" → "+owner.Name)
	NotifyUser(owner.ID, NotifyInput{
		Kind:    "COMPLAINT_ASSIGNED",
		Title:   "Complaint " + complaint.Reference + " assigned to you",
		Message: complaint.ComplainantName + " — " + complaint.Summary,
		Link:    "/complaints/" + complaint.ID,
		Actor:   actor,
	})
	return GetComplaint(complaint.ID)
}

// GetComplaintsOverview counts the register and says how many files are
// behind on their obligations.
func GetComplaintsOverview() (*ComplaintsOverview, error) {
	overview := ComplaintsOverview{
		UpdateIntervalDays: complaintUpdateIntervalDays(),
		EscalationDays:     complaintEscalationDays(),
		NotifyHours:        complaintNotifyHours(),
	}

	type row struct {
		Status string
		Count  int64
	}
	var rows []row
	if err := DB.Model(&models.Complaint{}).
		Select("status, count(*) AS count").Group("status").Scan(&rows).Error; err != nil {
		return nil, err
	}
	for _, r := range rows {
		overview.Total += r.Count
		switch r.Status {
		case models.ComplaintResolved:
			overview.Resolved += r.Count
		case models.ComplaintClosed, models.ComplaintWithdrawn:
			overview.Closed += r.Count
		default:
			overview.Open += r.Count
		}
	}
	if err := DB.Model(&models.Complaint{}).
		Where("escalated_at IS NOT NULL").Count(&overview.ReportedToCMA).Error; err != nil {
		return nil, err
	}

	var open []models.Complaint
	if err := DB.Where("status IN ?", openComplaintStatuses()).Find(&open).Error; err != nil {
		return nil, err
	}
	now := time.Now()
	for _, complaint := range open {
		view := describeComplaint(complaint, now)
		if view.UpdateOverdue {
			overview.UpdatesOverdue++
		}
		if view.EscalationDue {
			overview.AwaitingCMAReport++
		}
	}
	return &overview, nil
}

// ComplaintSweepSummary is what one run of the sweep did.
type ComplaintSweepSummary struct {
	RanAt             time.Time `json:"ran_at"`
	ComplaintsChecked int       `json:"complaints_checked"`
	UpdatesOverdue    int       `json:"updates_overdue"`
	EscalationsRaised int       `json:"escalations_raised"`
}

// RunComplaintSweep is the clock reg 16 runs on, read once a day.
//
// Two things are chased. A complainant owed an update gets the owner told,
// every run, until an update actually goes out — a single reminder that can
// be missed is not a control. And a complaint that has passed the escalation
// threshold unresolved has its 24-hour reporting deadline stamped on it once,
// with compliance and legal told immediately; the deadline is left alone on
// later runs so the countdown shown on screen is the real one.
//
// Failures are logged, never returned to a caller: a sweep that could not
// finish must not stop the register being read.
func RunComplaintSweep(now time.Time) (ComplaintSweepSummary, error) {
	summary := ComplaintSweepSummary{RanAt: now}

	var complaints []models.Complaint
	if err := DB.Where("status IN ?", openComplaintStatuses()).Find(&complaints).Error; err != nil {
		return summary, err
	}
	summary.ComplaintsChecked = len(complaints)

	notifyWindow := time.Duration(complaintNotifyHours()) * time.Hour
	for _, complaint := range complaints {
		view := describeComplaint(complaint, now)

		if view.UpdateOverdue {
			summary.UpdatesOverdue++
			NotifyUser(complaint.OwnerUserID, NotifyInput{
				Kind:  "COMPLAINT_UPDATE_DUE",
				Title: "Complaint " + complaint.Reference + " is overdue an update",
				Message: fmt.Sprintf(
					"%s has not been updated since %s. Reg 16 requires an update at least every %d days.",
					complaint.ComplainantName, lastUpdateLabel(complaint), complaintUpdateIntervalDays()),
				Link: "/complaints/" + complaint.ID,
			})
		}

		// Past three months unresolved and not yet reported: stamp the
		// deadline the first time it is seen, and tell the desks that have to
		// act on it.
		if view.DaysOpen >= complaintEscalationDays() && complaint.EscalatedAt == nil && complaint.EscalationDueAt == nil {
			due := now.Add(notifyWindow)
			if err := DB.Model(&models.Complaint{}).Where("id = ?", complaint.ID).
				Updates(map[string]any{"escalation_due_at": due, "updated_at": now}).Error; err != nil {
				continue
			}
			summary.EscalationsRaised++
			message := fmt.Sprintf(
				"%s has been open %d days without resolution. Reg 16 requires a report to the CMA by %s.",
				complaint.Reference, view.DaysOpen, due.Format("02/01/06 15:04"))
			for _, role := range []string{RoleLegal, RoleCEO} {
				NotifyRole(NotifyInput{
					Role:    role,
					Kind:    "COMPLAINT_CMA_ESCALATION",
					Title:   "Complaint " + complaint.Reference + " is reportable to the CMA",
					Message: message,
					Link:    "/complaints/" + complaint.ID,
				})
			}
			RecordAudit(nil, AuditModuleGovernance, "Complaint became reportable to the CMA",
				complaint.Reference, message)
		}
	}
	return summary, nil
}

/* ---- internals -------------------------------------------------------- */

func openComplaintStatuses() []string {
	return []string{models.ComplaintOpen, models.ComplaintInvestigating,
		models.ComplaintAwaiting, models.ComplaintResolved}
}

// describeComplaint works out what the register shows about a file: nothing
// here is stored, so a limit changed in the register takes effect on the next
// read rather than on the next sweep.
func describeComplaint(complaint models.Complaint, now time.Time) ComplaintView {
	view := ComplaintView{Complaint: complaint}
	today := now.Truncate(24 * time.Hour)

	if received, err := time.Parse(dateLayout, normaliseDate(complaint.ReceivedOn)); err == nil {
		end := today
		if complaint.ResolvedOn != nil {
			if resolved, err := time.Parse(dateLayout, normaliseDate(*complaint.ResolvedOn)); err == nil {
				end = resolved
			}
		}
		view.DaysOpen = int(end.Sub(received).Hours() / 24)
	}

	view.Open = complaint.Status == models.ComplaintOpen ||
		complaint.Status == models.ComplaintInvestigating ||
		complaint.Status == models.ComplaintAwaiting

	if complaint.NextUpdateDue != nil && view.Open {
		if due, err := time.Parse(dateLayout, normaliseDate(*complaint.NextUpdateDue)); err == nil {
			view.DaysToNextUpdate = int(due.Sub(today).Hours() / 24)
			view.UpdateOverdue = view.DaysToNextUpdate < 0
		}
	}

	unresolved := complaint.Status != models.ComplaintClosed &&
		complaint.Status != models.ComplaintWithdrawn &&
		complaint.ResolvedOn == nil
	view.EscalationDue = unresolved && complaint.EscalatedAt == nil &&
		view.DaysOpen >= complaintEscalationDays()
	if view.EscalationDue && complaint.EscalationDueAt != nil {
		view.HoursToEscalate = int(complaint.EscalationDueAt.Sub(now).Hours())
	}
	return view
}

func loadComplaint(complaintID string) (*models.Complaint, error) {
	var complaint models.Complaint
	if err := DB.Where("id = ?", complaintID).First(&complaint).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, NotFound("Complaint not found")
		}
		return nil, err
	}
	return &complaint, nil
}

// appendComplaintUpdate is the only way an entry reaches the history, so
// every one of them carries who wrote it and when.
func appendComplaintUpdate(tx *gorm.DB, complaintID string, actor *models.User, entry models.ComplaintUpdate) error {
	entry.ID = uuid.NewString()
	entry.ComplaintID = complaintID
	entry.CreatedAt = time.Now()
	if actor != nil {
		entry.RecordedByUserID = actor.ID
		entry.RecordedByName = actor.Name
	}
	return tx.Create(&entry).Error
}

// complaintOwner resolves the stated owner, falling back to the caller where
// one is allowed. A suspended user cannot hold a complaint: the point of an
// owner is that somebody is actually answerable.
func complaintOwner(ownerUserID int64, fallback *models.User) (*models.User, error) {
	if ownerUserID == 0 {
		if fallback == nil {
			return nil, BadRequest("Name who owns the complaint")
		}
		return fallback, nil
	}
	var owner models.User
	if err := DB.Where("id = ?", ownerUserID).First(&owner).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, BadRequest("The owner named does not exist")
		}
		return nil, err
	}
	if owner.IsSuspended() {
		return nil, BadRequest(owner.Name + " is suspended and cannot own a complaint")
	}
	return &owner, nil
}

func lastUpdateLabel(complaint models.Complaint) string {
	var entry models.ComplaintUpdate
	err := DB.Where("complaint_id = ? AND sent_to_complainant = ?", complaint.ID, true).
		Order("created_at DESC").First(&entry).Error
	if err != nil || entry.SentOn == nil {
		return "it was received on " + normaliseDate(complaint.ReceivedOn)
	}
	return normaliseDate(*entry.SentOn)
}

func notifyMaterialComplaint(actor *models.User, complaint models.Complaint) {
	message := complaint.Reference + " has been flagged material. Conduct of Business reg 27 " +
		"requires notification to the CMA within 24 hours."
	for _, role := range []string{RoleLegal, RoleCEO} {
		NotifyRole(NotifyInput{
			Role:    role,
			Kind:    "COMPLAINT_MATERIAL",
			Title:   "Material complaint " + complaint.Reference,
			Message: message,
			Link:    "/complaints/" + complaint.ID,
			Actor:   actor,
		})
	}
}

// trimmedPointer turns an optional id from a request into something safe to
// store: a blank string is no link at all, not a link to "".
func trimmedPointer(value *string) *string {
	if value == nil {
		return nil
	}
	trimmed := strings.TrimSpace(*value)
	if trimmed == "" {
		return nil
	}
	return &trimmed
}
