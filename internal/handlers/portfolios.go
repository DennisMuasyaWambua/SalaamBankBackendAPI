package handlers

import (
	"net/http"

	"fundmanagementbackend/internal/models"
	"fundmanagementbackend/internal/services"

	"github.com/go-chi/chi/v5"
)

// ListPortfoliosHandler GET /api/portfolios?client_id=
func ListPortfoliosHandler(w http.ResponseWriter, r *http.Request) {
	portfolios, err := services.ListPortfolios(r.URL.Query().Get("client_id"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, portfolios)
}

// GetPortfolioHandler GET /api/portfolios/{portfolioID}
func GetPortfolioHandler(w http.ResponseWriter, r *http.Request) {
	portfolio, err := services.GetPortfolioSummary(chi.URLParam(r, "portfolioID"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, portfolio)
}

// UpdatePortfolioHandler PATCH /api/portfolios/{portfolioID} — the descriptive
// and administrative fields of a portfolio already opened. The currency and
// placement amount move only while nothing has been placed against them yet;
// the compliance and risk state frozen at activation is never touched here.
func UpdatePortfolioHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}
	var input services.PortfolioUpdateInput
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}
	portfolio, err := services.UpdatePortfolio(actor, chi.URLParam(r, "portfolioID"), input)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, portfolio)
}

// SetPortfolioAutoProfitHandler PATCH /api/portfolios/{portfolioID}/auto-profit
// — opts this one portfolio in or out of the automatic daily profit monitor,
// independent of the firm-wide switch on the Administration screen. The
// usual reason to turn it off is right after a cutover, so its placements
// can be stepped through by hand instead of the monitor racing ahead.
func SetPortfolioAutoProfitHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}
	var input struct {
		Enabled bool `json:"enabled"`
	}
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}
	portfolio, err := services.SetPortfolioAutoProfit(actor, chi.URLParam(r, "portfolioID"), input.Enabled)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, portfolio)
}

// DeletePortfolioHandler DELETE /api/portfolios/{portfolioID} — only one that
// carries no order, no posting and no balance; anything with a record is
// closed instead.
func DeletePortfolioHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}
	if err := services.DeletePortfolio(actor, chi.URLParam(r, "portfolioID")); err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusNoContent, nil)
}

// CreatePortfolioHandler POST /api/portfolios
func CreatePortfolioHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}

	var input services.CreatePortfolioInput
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}

	portfolio, err := services.CreatePortfolio(actor, input)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, portfolio)
}

// ListIPSMandatesHandler GET /api/ips/mandates — the numeric mandates that
// predate the IPS document register. Kept read-only for the screens that
// still show them.
func ListIPSMandatesHandler(w http.ResponseWriter, r *http.Request) {
	mandates, err := services.ListIPSMandates()
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, mandates)
}

// UpsertIPSHandler PUT /api/portfolios/{portfolioID}/ips
func UpsertIPSHandler(w http.ResponseWriter, r *http.Request) {
	var input services.IPSInput
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}

	mandate, err := services.UpsertIPS(chi.URLParam(r, "portfolioID"), input)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, mandate)
}

// BackfillPortfolioOpeningCashHandler POST /api/portfolios/backfill-opening-cash
//
// Reaches back for every portfolio raised before a new one's own placement
// posted its opening cash receipt automatically — see
// services.BackfillPortfolioOpeningCashReceipts. Reports rather than posts
// unless the body says commit, and committing needs a named second
// signature, the same as every other backfill.
func BackfillPortfolioOpeningCashHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}

	var input struct {
		CheckerUserID int64 `json:"checker_user_id"`
		Commit        bool  `json:"commit"`
	}
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}

	var checker *models.User
	if input.Commit {
		if checker, err = services.LedgerChecker(input.CheckerUserID, actor); err != nil {
			writeError(w, err)
			return
		}
	}

	result, err := services.BackfillPortfolioOpeningCashReceipts(actor, checker, input.Commit)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}
