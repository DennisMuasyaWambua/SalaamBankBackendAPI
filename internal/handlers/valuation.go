package handlers

// Valuation and fees — Sprint 6 of docs/PHASE_3_4_SPEC.md.
//
// Both engines report rather than post unless the body says so, and posting
// needs a named second signature: a revaluation journal and a fee accrual are
// both entries in the client's book.

import (
	"net/http"
	"strings"
	"time"

	"fundmanagementbackend/internal/models"
	"fundmanagementbackend/internal/services"

	"github.com/go-chi/chi/v5"
)

/* ---- Valuation --------------------------------------------------------- */

// RunPortfolioValuationHandler POST /api/valuations/run
//
// Dry by default. A run that writes the revaluation journal is a run that
// moves the book, so `dry_run: false` carries a checker — and the service
// refuses the two being the same person on top of the permission the route
// checked.
func RunPortfolioValuationHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}

	var input services.ValuationRunInput
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}

	// A dry run writes nothing, so it needs no second signature — which is
	// what makes it safe to look at a NAV before anybody posts against it.
	var checker *models.User
	if input.DryRun {
		checker = &models.User{ID: -1, Name: "dry run"}
	} else {
		if input.CheckerUserID == nil {
			writeError(w, services.Forbidden(
				"A valuation that posts its revaluation journal needs a checker"))
			return
		}
		if checker, err = services.LedgerChecker(*input.CheckerUserID, actor); err != nil {
			writeError(w, err)
			return
		}
	}

	report, err := services.RunPortfolioValuation(actor, checker, input)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, report)
}

// ListPortfolioValuationsHandler GET /api/valuations?portfolio_id=&as_of=&include_superseded=
func ListPortfolioValuationsHandler(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	valuations, err := services.ListPortfolioValuations(
		query.Get("portfolio_id"), query.Get("as_of"),
		strings.EqualFold(query.Get("include_superseded"), "true"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, valuations)
}

// GetPortfolioValuationHandler GET /api/valuations/{valuationID}
//
// The header and every line it was worked out from, including the price row
// each holding was struck on. This is what makes a NAV defensible a year
// later.
func GetPortfolioValuationHandler(w http.ResponseWriter, r *http.Request) {
	valuation, err := services.PortfolioValuationFor(chi.URLParam(r, "valuationID"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, valuation)
}

// LatestPortfolioValuationHandler GET /api/portfolios/{portfolioID}/valuation?as_of=
//
// What a statement or a return should read: the live valuation on or before
// the date.
func LatestPortfolioValuationHandler(w http.ResponseWriter, r *http.Request) {
	asOf := r.URL.Query().Get("as_of")
	if strings.TrimSpace(asOf) == "" {
		asOf = time.Now().Format("2006-01-02")
	}
	valuation, err := services.LatestPortfolioValuation(chi.URLParam(r, "portfolioID"), asOf)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, valuation)
}

// FinalisePortfolioValuationHandler POST /api/valuations/{valuationID}/finalise
//
// A separate act from running it, and the service refuses it to whoever ran
// it — the same separation as every other judgement here.
func FinalisePortfolioValuationHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}

	valuation, err := services.FinalisePortfolioValuation(actor, chi.URLParam(r, "valuationID"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, valuation)
}

/* ---- Fees -------------------------------------------------------------- */

// ListFeeTermsHandler GET /api/fees/terms?scope=&portfolio_id=&fund_id=
func ListFeeTermsHandler(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	terms, err := services.ListFeeTerms(
		query.Get("scope"), query.Get("portfolio_id"), query.Get("fund_id"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, terms)
}

// SetFeeTermsHandler POST /api/fees/terms
//
// Opens a new schedule and closes the one it replaces. Never an edit: a fee
// charged last month was charged under the terms in force then.
func SetFeeTermsHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}

	var input services.FeeTermsInput
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}

	terms, err := services.SetFeeTerms(actor, input)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, terms)
}

// FeeTermsInForceHandler GET /api/portfolios/{portfolioID}/fee-terms?on=&fee_type=
//
// Which schedule applied on a date, after the portfolio-then-fund-then-firm
// resolution. Worth its own endpoint because "what are we charging this
// client" is a question with three possible answers and only one right one.
func FeeTermsInForceHandler(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	on := query.Get("on")
	if strings.TrimSpace(on) == "" {
		on = time.Now().Format("2006-01-02")
	}
	terms, err := services.FeeTermsInForce(
		chi.URLParam(r, "portfolioID"), query.Get("fee_type"), on)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, terms)
}

// RunFeeAccrualHandler POST /api/fees/accruals/run
func RunFeeAccrualHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}

	var input struct {
		services.FeeAccrualRunInput
		CheckerUserID int64 `json:"checker_user_id"`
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
	} else {
		checker = &models.User{ID: -1, Name: "dry run"}
	}

	report, err := services.RunFeeAccrual(actor, checker, input.FeeAccrualRunInput)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, report)
}

// ListFeeAccrualStateHandler GET /api/fees/accruals?portfolio_id=
//
// What is sitting on the fee payable and why: the running total per period,
// so a balance on that account can always be accounted for.
func ListFeeAccrualStateHandler(w http.ResponseWriter, r *http.Request) {
	states, err := services.ListFeeAccrualState(r.URL.Query().Get("portfolio_id"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, states)
}
