package services

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"fundmanagementbackend/internal/models"

	"github.com/google/uuid"
)

// Modules that write audit entries.
const (
	AuditModuleAccounting   = "Accounting"
	AuditModuleAssetClasses = "Asset classes"
	AuditModuleClients      = "Clients"
	AuditModuleGovernance   = "Governance"
	AuditModuleMarketData   = "Market data"
	AuditModuleOnboarding   = "Client onboarding"
	AuditModuleOrders       = "Orders"
	AuditModulePortfolios   = "Portfolios"
	AuditModuleProperty     = "Property"
	AuditModuleReports      = "Reports"
)

// RecordAudit appends one line to the audit trail. A failure here is logged
// rather than returned: an audit write must never be the reason a business
// action is rolled back, and the log records the gap.
func RecordAudit(actor *models.User, module, action, reference, detail string) {
	recordAudit(actor, module, action, reference, detail, "")
}

// RecordOrderAudit ties an order action to its immutable order id as well as
// the human-readable reference, so placement history never relies on labels
// that may be shared by multiple orders.
func RecordOrderAudit(actor *models.User, action, orderID, reference, detail string) {
	recordAudit(actor, AuditModuleOrders, action, reference, detail, orderID)
}

func recordAudit(actor *models.User, module, action, reference, detail, entityID string) {
	entry := models.AuditLog{
		ID:        uuid.NewString(),
		EntityID:  entityID,
		Module:    module,
		Action:    action,
		Reference: reference,
		Detail:    detail,
		Source:    "API",
		CreatedAt: time.Now(),
	}
	if actor != nil {
		entry.UserID = &actor.ID
		entry.UserName = actor.Name
	} else {
		entry.UserName = "System"
		entry.Source = "Batch"
	}

	if err := DB.Create(&entry).Error; err != nil {
		slog.Error("Failed to write audit entry",
			"module", module, "action", action, "reference", reference, "error", err)
	}
}

// RecordAuditChange appends an entry that says what a field was and what it
// became, which is what CoB reg 33 asks of an audit trail and what the free-
// text Detail alone could never answer.
//
// A separate function rather than more parameters on RecordAudit: that one
// has forty-odd callers, and widening its signature to serve this would have
// meant touching every one of them for no gain at the call sites that have no
// before-and-after to record.
//
// Values are marshalled to JSON, so a number, a date or a whole nested record
// all round-trip without each caller inventing a format. A value that cannot
// be marshalled is recorded as the Go rendering of itself rather than
// dropping the entry: a slightly ugly audit line beats a missing one.
func RecordAuditChange(actor *models.User, module, action, reference, field string, before, after any) {
	entry := models.AuditLog{
		ID:        uuid.NewString(),
		Module:    module,
		Action:    action,
		Reference: reference,
		FieldName: field,
		OldValue:  auditValue(before),
		NewValue:  auditValue(after),
		Source:    "API",
		CreatedAt: time.Now(),
	}
	entry.Detail = auditChangeDetail(field, entry.OldValue, entry.NewValue)
	if actor != nil {
		entry.UserID = &actor.ID
		entry.UserName = actor.Name
	} else {
		entry.UserName = "System"
		entry.Source = "Batch"
	}

	if err := DB.Create(&entry).Error; err != nil {
		slog.Error("Failed to write audit entry",
			"module", module, "action", action, "reference", reference, "error", err)
	}
}

// auditValue renders one side of a change. A nil value is stored as SQL NULL
// rather than the JSON literal null, so "no value" and "the value null" stay
// distinguishable in the column.
func auditValue(value any) *string {
	if value == nil {
		return nil
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		rendered, _ := json.Marshal(fmt.Sprintf("%v", value))
		text := string(rendered)
		return &text
	}
	text := string(encoded)
	return &text
}

// auditChangeDetail keeps Detail readable for the screens and the exports
// that already render it, so a structured entry is not a blank line on the
// audit trail.
func auditChangeDetail(field string, before, after *string) string {
	label := field
	if label == "" {
		label = "value"
	}
	return label + ": " + auditValueLabel(before) + " → " + auditValueLabel(after)
}

func auditValueLabel(value *string) string {
	if value == nil {
		return "unset"
	}
	return strings.Trim(*value, `"`)
}

type AuditFilters struct {
	Module    string
	Reference string
	EntityID  string
	Limit     int
}

// defaultAuditLimit keeps the trail screen responsive on a long history.
const defaultAuditLimit = 200

// ListAuditLog returns the trail newest first. Rows are only ever appended, so
// this is the whole history of the filtered slice.
func ListAuditLog(filters AuditFilters) ([]models.AuditLog, error) {
	query := DB.Order("created_at DESC")

	if module := strings.TrimSpace(filters.Module); module != "" {
		query = query.Where("module = ?", module)
	}
	if reference := strings.TrimSpace(filters.Reference); reference != "" {
		query = query.Where("reference = ?", reference)
	}
	if entityID := strings.TrimSpace(filters.EntityID); entityID != "" {
		query = query.Where("entity_id = ?", entityID)
	}

	limit := filters.Limit
	if limit <= 0 || limit > 1000 {
		limit = defaultAuditLimit
	}

	var entries []models.AuditLog
	if err := query.Limit(limit).Find(&entries).Error; err != nil {
		return nil, err
	}
	if entries == nil {
		entries = []models.AuditLog{}
	}
	return entries, nil
}
