package handlers

import (
	"net/http"

	"fundmanagementbackend/internal/services"
)

// EmailPortfolioReportHandler POST /api/reports/portfolios/email
func EmailPortfolioReportHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}
	var input services.EmailPortfolioReportInput
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}
	// The signing panel carries the report's client scope in the query, the
	// same way the on-screen report does, so the attachment covers exactly
	// what the signer had in front of them.
	if input.ClientID == "" {
		input.ClientID = r.URL.Query().Get("client")
	}
	if err := services.EmailPortfolioReport(actor, input); err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "sent"})
}
