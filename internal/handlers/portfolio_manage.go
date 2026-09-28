package handlers

import (
	"net/http"
	"strconv"

	"fundmanagementbackend/internal/services"

	"github.com/go-chi/chi/v5"
)

// NewPortfolioHandler POST /api/portfolios — the creation wizard in one call.
func NewPortfolioHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}
	var input services.NewPortfolioInput
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}
	result, err := services.NewPortfolio(actor, input)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, result)
}

// ActivatePortfolioHandler POST /api/portfolios/{portfolioID}/activate
func ActivatePortfolioHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}
	result, err := services.ActivatePortfolio(actor, chi.URLParam(r, "portfolioID"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

// SetPortfolioStatusHandler PATCH /api/portfolios/{portfolioID}/status
func SetPortfolioStatusHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}
	var input struct {
		Status string `json:"status"`
		Note   string `json:"note"`
	}
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}
	portfolio, err := services.SetPortfolioStatus(actor, chi.URLParam(r, "portfolioID"), input.Status, input.Note)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, portfolio)
}

// AssignPortfolioHandler POST /api/portfolios/{portfolioID}/assignments
func AssignPortfolioHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}
	var input services.AssignmentInput
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}
	assignment, err := services.AssignToPortfolio(actor, chi.URLParam(r, "portfolioID"), input)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, assignment)
}

// UnassignPortfolioHandler DELETE /api/portfolios/{portfolioID}/assignments/{userID}
func UnassignPortfolioHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}
	userID, err := strconv.ParseInt(chi.URLParam(r, "userID"), 10, 64)
	if err != nil {
		writeError(w, services.BadRequest("Invalid user id"))
		return
	}
	if err := services.RemoveFromPortfolio(actor, chi.URLParam(r, "portfolioID"), userID); err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusNoContent, nil)
}

/* ---- Allocation ---- */

// PortfolioAllocationBreakdownHandler GET /api/portfolios/{portfolioID}/allocation-breakdown
// — the asset-class mix a single portfolio's card and detail views chart.
func PortfolioAllocationBreakdownHandler(w http.ResponseWriter, r *http.Request) {
	slices, err := services.PortfolioAllocationBreakdown(chi.URLParam(r, "portfolioID"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, slices)
}

// AllPortfoliosAllocationBreakdownHandler GET /api/portfolios/allocation-breakdown
// — every portfolio's asset-class mix at once, keyed by portfolio id, for the
// card view to draw its donuts from without one request per card.
func AllPortfoliosAllocationBreakdownHandler(w http.ResponseWriter, r *http.Request) {
	breakdowns, err := services.AllPortfolioAllocationBreakdowns()
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, breakdowns)
}

// ListAllocationsHandler GET /api/portfolios/{portfolioID}/allocations
func ListAllocationsHandler(w http.ResponseWriter, r *http.Request) {
	rows, err := services.ListAllocations(chi.URLParam(r, "portfolioID"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, rows)
}

// SaveAllocationHandler POST /api/portfolios/{portfolioID}/allocations
func SaveAllocationHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}
	var input services.AllocationInput
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}
	version, err := services.SaveAllocation(actor, chi.URLParam(r, "portfolioID"), input)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, version)
}

// SuggestAllocationHandler POST /api/portfolios/{portfolioID}/allocations/suggest
func SuggestAllocationHandler(w http.ResponseWriter, r *http.Request) {
	lines, err := services.SuggestAllocation(chi.URLParam(r, "portfolioID"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"lines": lines})
}

// ApproveAllocationHandler POST /api/portfolios/{portfolioID}/allocations/{versionID}/approve
func ApproveAllocationHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}
	version, err := services.ApproveAllocation(actor, chi.URLParam(r, "versionID"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, version)
}
