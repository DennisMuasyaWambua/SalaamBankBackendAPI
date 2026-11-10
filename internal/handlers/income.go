package handlers

// Accrued profit and the distributions that settle it — Sprint 4 of
// docs/PHASE_3_4_SPEC.md.
//
// Both of these report rather than post unless the body says commit, and
// committing needs a named second signature: recognising income is a posting
// whoever asked for it.

import (
	"net/http"

	"fundmanagementbackend/internal/models"
	"fundmanagementbackend/internal/services"

	"github.com/go-chi/chi/v5"
)

// RunProfitAccrualHandler POST /api/ledger/accruals/run
func RunProfitAccrualHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}

	var input struct {
		services.AccrualRunInput
		CheckerUserID int64 `json:"checker_user_id"`
	}
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}

	// A dry run writes nothing, so it needs no second signature — which is
	// what makes it safe to look before committing.
	var checker *models.User
	if input.Commit {
		if checker, err = services.LedgerChecker(input.CheckerUserID, actor); err != nil {
			writeError(w, err)
			return
		}
	} else {
		checker = &models.User{ID: -1, Name: "dry run"}
	}

	report, err := services.RunProfitAccrual(actor, checker, input.AccrualRunInput)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, report)
}

// ListAccrualStateHandler GET /api/ledger/accruals?portfolio_id=
//
// What is sitting on the accrued receivable and why: the running total per
// period, so a balance on that account can always be accounted for.
func ListAccrualStateHandler(w http.ResponseWriter, r *http.Request) {
	states, err := services.ListAccrualState(r.URL.Query().Get("portfolio_id"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, states)
}

// DistributeProfitHandler POST /api/ledger/distributions
//
// The payment arriving. The amounts come from the advice rather than being
// recomputed from the terms, and where the payment differs from what was
// accrued the difference is posted to income rather than hidden.
func DistributeProfitHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}

	var input struct {
		services.DistributeProfitInput
		CheckerUserID int64 `json:"checker_user_id"`
	}
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}

	checker, err := services.LedgerChecker(input.CheckerUserID, actor)
	if err != nil {
		writeError(w, err)
		return
	}

	posted, err := services.DistributeProfit(actor, checker, input.DistributeProfitInput)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, posted)
}

// BackfillFixedDepositAccrualHandler POST /api/accounting/fixed-deposits/{orderID}/backfill-accrual
//
// One placement's reach-back: the accrual behind profit it has already had
// collected into cash without one — see
// services.BackfillMissingFixedDepositAccrual. Reports rather than posts
// unless the body says commit, and committing needs a named second
// signature, the same as every other posting in this file.
func BackfillFixedDepositAccrualHandler(w http.ResponseWriter, r *http.Request) {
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

	result, err := services.BackfillMissingFixedDepositAccrual(
		actor, checker, chi.URLParam(r, "orderID"), input.Commit)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

// ExpectedIncomeCalendarHandler GET /api/ledger/expected-income
//
// When the book's profit is next due, by asset class and by month. Narrowed
// by ?from= &to= &event_type= &asset_class= &portfolio_id=, and showing only
// what is still expected unless ?include_settled=true.
func ExpectedIncomeCalendarHandler(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	calendar, err := services.BuildExpectedIncomeCalendar(services.ExpectedIncomeQuery{
		From:           query.Get("from"),
		To:             query.Get("to"),
		EventType:      query.Get("event_type"),
		AssetClass:     query.Get("asset_class"),
		PortfolioID:    query.Get("portfolio_id"),
		IncludeSettled: query.Get("include_settled") == "true",
	})
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, calendar)
}

// RebuildExpectedIncomeHandler POST /api/ledger/expected-income/rebuild
//
// Re-derives the forecast from each placement's own schedule. It writes a
// forecast and nothing else — no money moves and nothing posts — so it needs
// no second signature, the same reasoning the positions rebuild runs on. A
// row anyone has since confirmed or matched is left alone.
func RebuildExpectedIncomeHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}

	var input struct {
		AsOf string `json:"as_of"`
	}
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}

	result, err := services.RebuildExpectedIncome(actor, input.AsOf)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}
