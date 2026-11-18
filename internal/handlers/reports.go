package handlers

import (
	"encoding/csv"
	"log/slog"
	"net/http"

	"fundmanagementbackend/internal/services"

	"github.com/go-chi/chi/v5"
)

// ListReportsHandler names the exports the reporting centre can produce.
// GET /api/reports
func ListReportsHandler(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"reports": services.AvailableReports})
}

// GenerateReportHandler streams one export as CSV.
// GET /api/reports/{kind}
func GenerateReportHandler(w http.ResponseWriter, r *http.Request) {
	report, err := services.BuildReport(chi.URLParam(r, "kind"))
	if err != nil {
		writeError(w, err)
		return
	}

	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="`+report.Filename+`"`)
	w.WriteHeader(http.StatusOK)

	writer := csv.NewWriter(w)
	defer writer.Flush()

	if err := writer.Write(report.Header); err != nil {
		slog.Error("Failed to write report header", "error", err)
		return
	}
	if err := writer.WriteAll(report.Rows); err != nil {
		slog.Error("Failed to write report rows", "error", err)
	}
}

// PortfolioProfitReportHandler is the profit a client's holdings — or the
// whole book — generated, period by period, with the tax and expense taken
// off it and the placements that earned it.
// GET /api/reports/portfolios/profit?client_id=&as_of=&period=monthly
func PortfolioProfitReportHandler(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	report, err := services.BuildPortfolioProfitReport(
		query.Get("client_id"), query.Get("as_of"), query.Get("period"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, report)
}

// RunReconciliationHandler compares the ledger against approved positions.
// POST /api/reconciliation/run
func RunReconciliationHandler(w http.ResponseWriter, r *http.Request) {
	result, err := services.RunReconciliation()
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

// RunValuationHandler totals the book and reports the NAV controls.
// POST /api/valuation/run
func RunValuationHandler(w http.ResponseWriter, r *http.Request) {
	result, err := services.RunValuation()
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}
