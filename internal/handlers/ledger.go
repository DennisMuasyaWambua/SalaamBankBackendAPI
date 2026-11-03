package handlers

// The client-portfolio ledger: drafts in, posted entries out, and the
// positions derived from them.
//
// Handlers bind and serialise only. Every rule — that an entry balances, that
// a checker is not the maker, that a posted entry is never edited — lives in
// services/ledger.go and in the database behind it.

import (
	"net/http"
	"strconv"
	"strings"
	"time"

	"fundmanagementbackend/internal/services"

	"github.com/go-chi/chi/v5"
)

/* ---- Drafts ------------------------------------------------------------ */

// ListLedgerDraftsHandler GET /api/ledger/drafts?state=&portfolio_id=
func ListLedgerDraftsHandler(w http.ResponseWriter, r *http.Request) {
	drafts, err := services.ListLedgerDrafts(
		r.URL.Query().Get("state"), r.URL.Query().Get("portfolio_id"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, drafts)
}

// GetLedgerDraftHandler GET /api/ledger/drafts/{draftID}
func GetLedgerDraftHandler(w http.ResponseWriter, r *http.Request) {
	draft, err := services.GetLedgerDraft(chi.URLParam(r, "draftID"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, draft)
}

// CaptureLedgerDraftHandler POST /api/ledger/drafts
func CaptureLedgerDraftHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}

	var input services.CaptureLedgerDraftInput
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}

	draft, err := services.CaptureLedgerDraft(actor, input)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, draft)
}

// AmendLedgerDraftHandler PATCH /api/ledger/drafts/{draftID}
func AmendLedgerDraftHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}

	var input services.CaptureLedgerDraftInput
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}

	draft, err := services.AmendLedgerDraft(actor, chi.URLParam(r, "draftID"), input)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, draft)
}

// SubmitLedgerDraftHandler POST /api/ledger/drafts/{draftID}/submit
func SubmitLedgerDraftHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}

	draft, err := services.SubmitLedgerDraft(actor, chi.URLParam(r, "draftID"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, draft)
}

// ApproveLedgerDraftHandler POST /api/ledger/drafts/{draftID}/approve
//
// The only path into the ledger. Returns the posted entry, lines and all, so
// the caller sees exactly what was written.
func ApproveLedgerDraftHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}

	var input struct {
		Comment string `json:"comment"`
	}
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}

	posted, err := services.ApproveLedgerDraft(actor, chi.URLParam(r, "draftID"), input.Comment)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, posted)
}

// RejectLedgerDraftHandler POST /api/ledger/drafts/{draftID}/reject
func RejectLedgerDraftHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}

	var input struct {
		Comment string `json:"comment"`
	}
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}

	draft, err := services.RejectLedgerDraft(actor, chi.URLParam(r, "draftID"), input.Comment)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, draft)
}

// WithdrawLedgerDraftHandler POST /api/ledger/drafts/{draftID}/withdraw
func WithdrawLedgerDraftHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}

	draft, err := services.WithdrawLedgerDraft(actor, chi.URLParam(r, "draftID"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, draft)
}

/* ---- Posted entries ---------------------------------------------------- */

// ListLedgerTransactionsHandler GET /api/ledger/transactions
func ListLedgerTransactionsHandler(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	limit, _ := strconv.Atoi(query.Get("limit"))

	transactions, err := services.ListLedgerTransactions(services.LedgerFilters{
		PortfolioID: query.Get("portfolio_id"),
		SecurityID:  query.Get("security_id"),
		Type:        query.Get("type"),
		From:        query.Get("from"),
		To:          query.Get("to"),
		Limit:       limit,
	})
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, transactions)
}

// GetLedgerTransactionHandler GET /api/ledger/transactions/{transactionID}
func GetLedgerTransactionHandler(w http.ResponseWriter, r *http.Request) {
	transaction, err := services.GetLedgerTransaction(chi.URLParam(r, "transactionID"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, transaction)
}

// ReverseLedgerTransactionHandler POST /api/ledger/transactions/{transactionID}/reverse
//
// A reversal is itself a posting, so it carries its own maker and checker:
// the caller is the maker, and the checker is named in the request.
func ReverseLedgerTransactionHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}

	var input struct {
		Reason        string `json:"reason"`
		CheckerUserID int64  `json:"checker_user_id"`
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

	reversal, err := services.ReverseLedgerTransaction(actor, checker,
		chi.URLParam(r, "transactionID"), input.Reason)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, reversal)
}

/* ---- Derived ----------------------------------------------------------- */

// LedgerPositionsHandler GET /api/ledger/portfolios/{portfolioID}/positions?as_of=
func LedgerPositionsHandler(w http.ResponseWriter, r *http.Request) {
	asOf := asOfOrToday(r)
	positions, err := services.PortfolioHoldings(chi.URLParam(r, "portfolioID"), asOf)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, positions)
}

// LedgerCashHandler GET /api/ledger/portfolios/{portfolioID}/cash?as_of=
func LedgerCashHandler(w http.ResponseWriter, r *http.Request) {
	asOf := asOfOrToday(r)
	cash, err := services.PortfolioCash(chi.URLParam(r, "portfolioID"), asOf)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, cash)
}

// ClientChartHandler GET /api/ledger/accounts
func ClientChartHandler(w http.ResponseWriter, r *http.Request) {
	chart, err := services.ListClientChart()
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, chart)
}

func asOfOrToday(r *http.Request) string {
	if stated := strings.TrimSpace(r.URL.Query().Get("as_of")); stated != "" {
		return stated
	}
	return time.Now().Format("2006-01-02")
}
