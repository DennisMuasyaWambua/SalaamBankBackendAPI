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

	"fundmanagementbackend/internal/models"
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

// LedgerPositionsHandler GET /api/ledger/portfolios/{portfolioID}/positions?as_of=&basis=
//
// basis is TRADE_DATE (what is held) or SETTLEMENT_DATE (what has moved).
// Trade date is the default for positions, because that is what a holding is.
func LedgerPositionsHandler(w http.ResponseWriter, r *http.Request) {
	basis := strings.TrimSpace(r.URL.Query().Get("basis"))
	if basis == "" {
		basis = services.BasisTradeDate
	}
	positions, err := services.DerivePositions(
		chi.URLParam(r, "portfolioID"), asOfOrToday(r), basis)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, positions)
}

// LedgerCashHandler GET /api/ledger/portfolios/{portfolioID}/cash?as_of=&basis=
//
// Settlement date is the default for cash: that is the date money actually
// moves, and it is the figure a withdrawal is checked against.
func LedgerCashHandler(w http.ResponseWriter, r *http.Request) {
	cash, err := services.DeriveCash(chi.URLParam(r, "portfolioID"),
		asOfOrToday(r), r.URL.Query().Get("basis"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, cash)
}

// LedgerTrialBalanceHandler GET /api/ledger/trial-balance?portfolio_id=&as_of=
//
// The proof the ledger holds together: the one figure that has to be zero
// whatever has been posted. Offered per portfolio and across the whole book,
// because a client statement has to balance on its own as well.
func LedgerTrialBalanceHandler(w http.ResponseWriter, r *http.Request) {
	balance, err := services.DeriveTrialBalance(
		r.URL.Query().Get("portfolio_id"), asOfOrToday(r))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, balance)
}

// RebuildPositionsHandler POST /api/ledger/positions/rebuild
func RebuildPositionsHandler(w http.ResponseWriter, r *http.Request) {
	var input struct {
		AsOf  string `json:"as_of"`
		Basis string `json:"basis"`
	}
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}
	if strings.TrimSpace(input.AsOf) == "" {
		input.AsOf = time.Now().Format("2006-01-02")
	}

	result, err := services.RebuildPositions(input.AsOf, input.Basis)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

// VerifyPositionsHandler POST /api/ledger/positions/verify
//
// The control the day close gates on: re-derives every cached row from the
// ledger and records each disagreement.
func VerifyPositionsHandler(w http.ResponseWriter, r *http.Request) {
	var input struct {
		AsOf  string `json:"as_of"`
		Basis string `json:"basis"`
	}
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}
	if strings.TrimSpace(input.AsOf) == "" {
		input.AsOf = time.Now().Format("2006-01-02")
	}

	result, err := services.VerifyMaterialisation(input.AsOf, input.Basis)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

// PositionDivergencesHandler GET /api/ledger/positions/divergences?as_of=
func PositionDivergencesHandler(w http.ResponseWriter, r *http.Request) {
	divergences, err := services.OpenPositionDivergences(r.URL.Query().Get("as_of"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, divergences)
}

// BackfillLedgerHandler POST /api/ledger/backfill
//
// Reports what it would do unless the body says commit. Needs a named
// checker: a migration that puts client positions on the books is not
// something one person authorises.
func BackfillLedgerHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}

	var input struct {
		Commit        bool     `json:"commit"`
		CheckerUserID int64    `json:"checker_user_id"`
		PortfolioIDs  []string `json:"portfolio_ids"`
	}
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}

	// A dry run changes nothing, so it does not need a second signature —
	// which is what makes it safe to look before committing.
	var checker *models.User
	if input.Commit {
		if checker, err = services.LedgerChecker(input.CheckerUserID, actor); err != nil {
			writeError(w, err)
			return
		}
	} else {
		checker = &models.User{ID: -1, Name: "dry run"}
	}

	report, err := services.BackfillLedgerFromOrders(actor, checker,
		services.BackfillOptions{Commit: input.Commit, PortfolioIDs: input.PortfolioIDs})
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, report)
}

// AcceptLegacyBalancesHandler POST /api/ledger/accept-legacy-balances
//
// Deliberately separate from the backfill, and deliberately narrow: it
// asserts the stored cash figures are right, which makes the parity report
// clean by construction and therefore ends its usefulness as evidence for
// those portfolios. Named portfolios only.
func AcceptLegacyBalancesHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}

	var input struct {
		Commit        bool     `json:"commit"`
		CheckerUserID int64    `json:"checker_user_id"`
		AsOf          string   `json:"as_of"`
		PortfolioIDs  []string `json:"portfolio_ids"`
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

	report, err := services.AcceptLegacyOpeningBalances(actor, checker,
		input.AsOf, input.PortfolioIDs, input.Commit)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, report)
}

// LedgerParityHandler GET /api/ledger/parity?as_of=
//
// The cutover gate: every portfolio read across the stored balance, what its
// orders imply, and what the ledger derives. Read-only.
func LedgerParityHandler(w http.ResponseWriter, r *http.Request) {
	report, err := services.CompareDerivedToLegacy(r.URL.Query().Get("as_of"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, report)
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

/* ---- Client cash flows ------------------------------------------------- */

// ListClientCashFlowsHandler GET /api/client-cash-flows
func ListClientCashFlowsHandler(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	flows, err := services.ListClientCashFlows(services.CashFlowFilters{
		PortfolioID: query.Get("portfolio_id"),
		ClientID:    query.Get("client_id"),
		Direction:   query.Get("direction"),
		AMLOutcome:  query.Get("aml_outcome"),
		From:        query.Get("from"),
		To:          query.Get("to"),
	})
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, flows)
}

// GetClientCashFlowHandler GET /api/client-cash-flows/{cashFlowID}
func GetClientCashFlowHandler(w http.ResponseWriter, r *http.Request) {
	flow, err := services.GetClientCashFlow(chi.URLParam(r, "cashFlowID"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, flow)
}

// RecordClientCashFlowHandler POST /api/client-cash-flows
//
// Writes the compliance record Conduct of Business reg 26 requires and
// raises the ledger entry for the money, which then goes to a checker like
// any other posting.
func RecordClientCashFlowHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}

	var input services.RecordCashFlowInput
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}

	flow, err := services.RecordClientCashFlow(actor, input)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, flow)
}

/* ---- Portfolio cash accounts ------------------------------------------- */

// ListPortfolioCashAccountsHandler GET /api/portfolios/{portfolioID}/cash-accounts
func ListPortfolioCashAccountsHandler(w http.ResponseWriter, r *http.Request) {
	accounts, err := services.ListPortfolioCashAccounts(chi.URLParam(r, "portfolioID"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, accounts)
}

// CreatePortfolioCashAccountHandler POST /api/portfolios/{portfolioID}/cash-accounts
func CreatePortfolioCashAccountHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}

	var input services.CashAccountInput
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}
	input.PortfolioID = chi.URLParam(r, "portfolioID")

	account, err := services.CreatePortfolioCashAccount(actor, input)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, account)
}

// UpdatePortfolioCashAccountHandler PATCH /api/cash-accounts/{accountID}
func UpdatePortfolioCashAccountHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}

	var input services.UpdateCashAccountInput
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}

	account, err := services.UpdatePortfolioCashAccount(actor, chi.URLParam(r, "accountID"), input)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, account)
}

// RevealCashAccountNumberHandler GET /api/cash-accounts/{accountID}/number
//
// The only way to the full account number. Its own permission, and every read
// is written to the audit trail against the person who made it.
func RevealCashAccountNumberHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}

	number, err := services.RevealCashAccountNumber(actor, chi.URLParam(r, "accountID"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"account_number": number})
}
