package handlers

import (
	"net/http"
	"strconv"

	"fundmanagementbackend/internal/services"
)

// ListAuditHandler GET /api/audit?module=&reference=&limit=
func ListAuditHandler(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()

	limit, _ := strconv.Atoi(query.Get("limit"))

	entries, err := services.ListAuditLog(services.AuditFilters{
		Module:    query.Get("module"),
		Reference: query.Get("reference"),
		EntityID:  query.Get("entity_id"),
		Limit:     limit,
	})
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, entries)
}
