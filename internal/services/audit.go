package services

import (
	"log/slog"
	"strings"
	"time"

	"fundmanagementbackend/internal/models"

	"github.com/google/uuid"
)

// Modules that write audit entries.
const (
	AuditModuleAccounting = "Accounting"
	AuditModuleClients    = "Clients"
	AuditModuleOrders     = "Orders"
	AuditModulePortfolios = "Portfolios"
	AuditModuleProperty   = "Property"
	AuditModuleReports    = "Reports"
)

// RecordAudit appends one line to the audit trail. A failure here is logged
// rather than returned: an audit write must never be the reason a business
// action is rolled back, and the log records the gap.
func RecordAudit(actor *models.User, module, action, reference, detail string) {
	entry := models.AuditLog{
		ID:        uuid.NewString(),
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

type AuditFilters struct {
	Module    string
	Reference string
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
