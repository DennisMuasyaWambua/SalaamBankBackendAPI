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

// UpdateCMAReportHandler PUT /api/reports/cma/{id}
func UpdateCMAReportHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}
	var input services.UpdateCMAReportInput
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}
	report, err := services.UpdateCMAReport(actor, chi.URLParam(r, "id"), input)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, report)
}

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
	w.Header().Set("Content-Disposition", `attachment; filename="CMA Financials `+view.PeriodEnd+`.xlsx"`)
	if err := book.Write(w); err != nil {
		writeError(w, err)
	}
}
