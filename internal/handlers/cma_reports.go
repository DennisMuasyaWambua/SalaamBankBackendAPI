package handlers

import (
	"net/http"

	"fundmanagementbackend/internal/services"

	"github.com/go-chi/chi/v5"
)

// ListCMAReportsHandler GET /api/reports/cma
func ListCMAReportsHandler(w http.ResponseWriter, r *http.Request) {
	reports, err := services.ListCMAReports()
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, reports)
}

// CreateCMAReportHandler opens a new period's draft.
// POST /api/reports/cma
func CreateCMAReportHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}
	var input services.CreateCMAReportInput
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}
	report, err := services.CreateCMAReport(actor, input)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, report)
}

// GetCMAReportHandler GET /api/reports/cma/{id}
func GetCMAReportHandler(w http.ResponseWriter, r *http.Request) {
	view, err := services.ViewCMAReport(chi.URLParam(r, "id"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, view)
}

// There is deliberately no update handler. Every figure on a CMA return is
// stated by the system and re-read from the ledger each time the report is
// opened (services.GetCMAReport), so there is nothing for a preparer to
// submit — and no endpoint through which a figure could be submitted.

// ApproveCMAReportHandler POST /api/reports/cma/{id}/approve
func ApproveCMAReportHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}
	var input services.ApproveCMAReportInput
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}
	report, err := services.ApproveCMAReport(actor, chi.URLParam(r, "id"), input)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, report)
}

// ReopenCMAReportHandler POST /api/reports/cma/{id}/reopen
func ReopenCMAReportHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}
	report, err := services.ReopenCMAReport(actor, chi.URLParam(r, "id"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, report)
}

// ExportCMAReportHandler streams one period's return as the firm's own CMA
// workbook layout.
// GET /api/reports/cma/{id}/export
func ExportCMAReportHandler(w http.ResponseWriter, r *http.Request) {
	view, err := services.ViewCMAReport(chi.URLParam(r, "id"))
	if err != nil {
		writeError(w, err)
		return
	}
	book, err := BuildCMAReportWorkbook(view)
	if err != nil {
		writeError(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet")
	w.Header().Set("Content-Disposition", `attachment; filename="CMA Financials `+CMAReportDate(view.PeriodEnd, cmaFileDateLayout)+`.xlsx"`)
	if err := book.Write(w); err != nil {
		writeError(w, err)
	}
}

/* ---- The returns calendar, reg 40 ---------------------------------------- */

// ListCMAReturnTypesHandler GET /api/reports/cma/return-types
func ListCMAReturnTypesHandler(w http.ResponseWriter, r *http.Request) {
	types, err := services.ListCMAReturnTypes()
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, types)
}

// CMAReturnsCalendarHandler GET /api/reports/cma/calendar
//
// Every return obligation reg 40 lists, narrowed by ?from= &to=
// &return_type_code=, and showing only what is still owed unless
// ?include_submitted=true.
func CMAReturnsCalendarHandler(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	calendar, err := services.BuildCMAReturnsCalendar(services.CMAReturnsCalendarQuery{
		From:             query.Get("from"),
		To:               query.Get("to"),
		ReturnTypeCode:   query.Get("return_type_code"),
		IncludeSubmitted: query.Get("include_submitted") == "true",
	})
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, calendar)
}

// RebuildCMAReturnsCalendarHandler POST /api/reports/cma/calendar/rebuild
//
// Generates every obligation due to exist and links Capital Adequacy's to
// whatever CMAReport covers its period. Writes a schedule and nothing
// else — no filing happens here — so it takes the write right rather than
// the approve one.
func RebuildCMAReturnsCalendarHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}
	result, err := services.RebuildCMAReturnsCalendar(actor)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

// SetCMAReturnOwnerHandler POST /api/reports/cma/calendar/{id}/owner
func SetCMAReturnOwnerHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}
	var input struct {
		OwnerUserID int64 `json:"owner_user_id"`
	}
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}
	obligation, err := services.SetCMAReturnOwner(actor, chi.URLParam(r, "id"), input.OwnerUserID)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, obligation)
}

// StartCMAReturnHandler POST /api/reports/cma/calendar/{id}/start
//
// Moves a non-Capital-Adequacy obligation off NOT_STARTED. Capital
// Adequacy's own status tracks its report instead.
func StartCMAReturnHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}
	obligation, err := services.MarkCMAReturnInProgress(actor, chi.URLParam(r, "id"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, obligation)
}

// SubmitCMAReturnHandler POST /api/reports/cma/calendar/{id}/submit
//
// Records that a return has gone out — the advice, not something this
// system observed, so it takes the approve right the same way approving a
// capital adequacy report does: this is the step that closes an obligation.
func SubmitCMAReturnHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}
	var input services.SubmitCMAReturnInput
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}
	obligation, err := services.SubmitCMAReturn(actor, chi.URLParam(r, "id"), input)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, obligation)
}

// SignOffCMAReturnHandler POST /api/reports/cma/calendar/{id}/sign-off
func SignOffCMAReturnHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}
	obligation, err := services.SignOffCMAReturn(actor, chi.URLParam(r, "id"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, obligation)
}
