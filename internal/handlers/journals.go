package handlers

import (
	"net/http"

	"fundmanagementbackend/internal/services"

	"github.com/go-chi/chi/v5"
)

// CreateJournalHandler POST /api/accounting/journals — a multi-line journal,
// saved as a draft or submitted for approval.
func CreateJournalHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}
	var input services.JournalRequest
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}
	journal, err := services.CaptureManualJournal(actor, input)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, journal)
}

// GetJournalHandler GET /api/accounting/journals/{journalID}
func GetJournalHandler(w http.ResponseWriter, r *http.Request) {
	journal, err := services.GetJournal(chi.URLParam(r, "journalID"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, journal)
}

// UpdateJournalHandler PUT /api/accounting/journals/{journalID}
func UpdateJournalHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}
	var input services.JournalRequest
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}
	journal, err := services.UpdateJournal(actor, chi.URLParam(r, "journalID"), input)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, journal)
}

// SubmitTransactionHandler POST /api/accounting/transactions/{transactionID}/submit
func SubmitTransactionHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}
	journal, err := services.SubmitJournal(actor, chi.URLParam(r, "transactionID"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, journal)
}

// RejectTransactionHandler POST /api/accounting/transactions/{transactionID}/reject
func RejectTransactionHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}
	var input struct {
		Reason string `json:"reason"`
	}
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}
	journal, err := services.RejectJournal(actor, chi.URLParam(r, "transactionID"), input.Reason)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, journal)
}

// SystemSettingsHandler GET /api/admin/settings — readable by anyone signed
// in, since every screen that captures money needs to know whether it will
// post at once or wait for a checker.
func SystemSettingsHandler(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, services.GetSystemSettings())
}

// UpdateSystemSettingsHandler PUT /api/admin/settings
func UpdateSystemSettingsHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}
	var input services.UpdateSystemSettingsInput
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}
	settings, err := services.UpdateSystemSettings(actor, input)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, settings)
}
