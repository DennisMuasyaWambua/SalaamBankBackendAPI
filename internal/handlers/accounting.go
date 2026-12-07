package handlers

import (
	"net/http"
	"strings"

	"fundmanagementbackend/internal/services"

	"github.com/go-chi/chi/v5"
)

// AccountingSummaryHandler GET /api/accounting/summary
func AccountingSummaryHandler(w http.ResponseWriter, r *http.Request) {
	summary, err := services.BuildAccountingSummary()
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, summary)
}

// ListLedgerAccountsHandler GET /api/accounting/accounts
func ListLedgerAccountsHandler(w http.ResponseWriter, r *http.Request) {
	accounts, err := services.ListLedgerAccounts()
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, accounts)
}

// CreateLedgerAccountHandler POST /api/accounting/accounts
func CreateLedgerAccountHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}

	var input services.CreateAccountInput
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}

	account, err := services.CreateLedgerAccount(actor, input)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, account)
}

// UpdateLedgerAccountHandler PATCH /api/accounting/accounts/{code}
func UpdateLedgerAccountHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}

	var input services.UpdateAccountInput
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}

	account, err := services.UpdateLedgerAccount(actor, chi.URLParam(r, "code"), input)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, account)
}

// DeleteLedgerAccountHandler DELETE /api/accounting/accounts/{code}
func DeleteLedgerAccountHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}

	if err := services.DeleteLedgerAccount(actor, chi.URLParam(r, "code")); err != nil {
		writeError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// ListTransactionsHandler GET /api/accounting/transactions?type=&status=&client_id=&portfolio_id=&from=&to=
func ListTransactionsHandler(w http.ResponseWriter, r *http.Request) {
	transactions, err := services.ListTransactions(transactionFilters(r))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, transactions)
}

// CreateTransactionHandler captures a movement for a checker to post.
// POST /api/accounting/transactions
func CreateTransactionHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}

	var input services.CreateTransactionInput
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}

	transaction, err := services.CreateTransaction(actor, input)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, transaction)
}

// UpdateTransactionHandler PATCH /api/accounting/transactions/{transactionID}
// Corrects a capture that has not reached the ledger yet.
func UpdateTransactionHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}

	var input services.CreateTransactionInput
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}

	transaction, err := services.UpdateTransaction(actor, chi.URLParam(r, "transactionID"), input)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, transaction)
}

// DeleteTransactionHandler DELETE /api/accounting/transactions/{transactionID}
// Discards a capture raised in error, before it reaches the ledger.
func DeleteTransactionHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}

	if err := services.DeleteTransaction(actor, chi.URLParam(r, "transactionID")); err != nil {
		writeError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// PostTransactionHandler POST /api/accounting/transactions/{transactionID}/post
func PostTransactionHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}

	transaction, err := services.PostTransaction(actor, chi.URLParam(r, "transactionID"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, transaction)
}

// ReverseTransactionHandler POST /api/accounting/transactions/{transactionID}/reverse
func ReverseTransactionHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}

	var input struct {
		Reason string `json:"reason"`
		// The reversal's posting date; today, or the original's date if
		// later, when not given.
		Date string `json:"date"`
	}
	// A reason is optional, so an empty body is not an error.
	if r.ContentLength > 0 {
		if err := decode(r, &input); err != nil {
			writeError(w, err)
			return
		}
	}

	reversal, err := services.ReverseTransaction(actor, chi.URLParam(r, "transactionID"), input.Reason, input.Date)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, reversal)
}

// CorrectTransactionHandler POST /api/accounting/transactions/{transactionID}/correct
// Reverses the posted transaction and captures its replacement at the
// corrected amount, date, or narration, left pending for a checker other
// than this maker to post — the one-call version of what fixing a posted
// figure took by hand: reverse, then create.
func CorrectTransactionHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}

	var input services.TransactionCorrectionInput
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}

	result, err := services.CorrectTransaction(actor, chi.URLParam(r, "transactionID"), input)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, result)
}

// CorrectProfitReceivedDateHandler POST /api/accounting/transactions/{transactionID}/correct-date
//
// Deliberately open to any signed-in user — not gated by accounting:post
// the way CorrectTransactionHandler is. Redating when a profit receipt
// landed carries no RBAC check by design; see CorrectProfitReceivedDate.
// Anything beyond the date — amount, accounts, a breakdown — still goes
// through the Finance-gated /correct endpoint above.
func CorrectProfitReceivedDateHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}

	var input struct {
		TxnDate string `json:"txn_date"`
		Reason  string `json:"reason"`
	}
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}

	result, err := services.CorrectProfitReceivedDate(actor, chi.URLParam(r, "transactionID"), input.TxnDate, input.Reason)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, result)
}

// FundsLedgerHandler GET /api/accounting/client-funds
func FundsLedgerHandler(w http.ResponseWriter, r *http.Request) {
	ledger, err := services.BuildFundsLedger(transactionFilters(r))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, ledger)
}

// ClientStatementHandler GET /api/accounting/statement?client_id=&portfolio_id=&from=&to=
func ClientStatementHandler(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()

	statement, err := services.BuildClientStatement(
		query.Get("client_id"),
		query.Get("portfolio_id"),
		query.Get("from"),
		query.Get("to"),
	)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, statement)
}

// InvestmentAccountingHandler GET /api/accounting/investments?asset_class=
func InvestmentAccountingHandler(w http.ResponseWriter, r *http.Request) {
	rows, err := services.BuildInvestmentAccounting(r.URL.Query().Get("asset_class"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, rows)
}

// GeneralLedgerHandler GET /api/accounting/journal?account=&from=&to=
func GeneralLedgerHandler(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()

	rows, err := services.BuildGeneralLedger(query.Get("account"), query.Get("from"), query.Get("to"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, rows)
}

// CashStatementsHandler GET /api/accounting/cash-statements?account=&from=&to=
// One custody cash account's statement, or — with no account named — every
// one of them: the investment universe's Cash section, and the raw material
// behind it for a reader who wants to narrow the date range. portfolio_id
// and client_id narrow further, to only the postings that belong to one
// portfolio or one client.
func CashStatementsHandler(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	account := query.Get("account")
	from, to := query.Get("from"), query.Get("to")
	portfolioID, clientID := query.Get("portfolio_id"), query.Get("client_id")

	if account == "" {
		statements, err := services.CashUniverseStatements(from, to, portfolioID, clientID)
		if err != nil {
			writeError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, statements)
		return
	}

	statement, err := services.BuildCashAccountStatement(account, from, to, portfolioID, clientID)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, statement)
}

// TrialBalanceHandler GET /api/accounting/trial-balance?from=&to=
func TrialBalanceHandler(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()

	trialBalance, err := services.BuildTrialBalance(query.Get("from"), query.Get("to"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, trialBalance)
}

// ProfitAndLossHandler GET /api/accounting/profit-and-loss?from=&to=
func ProfitAndLossHandler(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()

	report, err := services.BuildProfitAndLoss(query.Get("from"), query.Get("to"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, report)
}

// BalanceSheetHandler GET /api/accounting/balance-sheet?as_at=
func BalanceSheetHandler(w http.ResponseWriter, r *http.Request) {
	sheet, err := services.BuildBalanceSheet(r.URL.Query().Get("as_at"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, sheet)
}

// RunFXRevaluationHandler re-marks every foreign-currency custody cash
// account to its as-of rate and posts the delta. POST /api/accounting/fx-revaluation
func RunFXRevaluationHandler(w http.ResponseWriter, r *http.Request) {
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
	result, err := services.RunFXRevaluation(actor, input.AsOf)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

// ClientPeriodStatementHandler GET /api/accounting/statement/periods?client_id=&portfolio_id=&from=&to=&period=
// The same statement as /statement, read as a run of periods with a running
// balance rather than as one flat list of movements.
func ClientPeriodStatementHandler(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()

	statement, err := services.BuildClientPeriodStatement(
		query.Get("client_id"),
		query.Get("portfolio_id"),
		query.Get("from"),
		query.Get("to"),
		query.Get("period"),
	)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, statement)
}

// BalanceBreakdownHandler GET /api/accounting/balance-breakdown?client_id=&portfolio_id=&as_of=
// How a client-funds balance as of one date was arrived at — the same
// control formula the period statement's Opening and Closing settle on,
// with the profit line opened out to the placements that earned it.
func BalanceBreakdownHandler(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()

	breakdown, err := services.BuildClientBalanceBreakdown(
		query.Get("client_id"), query.Get("portfolio_id"), query.Get("as_of"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, breakdown)
}

// FirmStatementHandler GET /api/accounting/firm-statement?from=&to=&period=
func FirmStatementHandler(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()

	statement, err := services.BuildFirmStatement(
		query.Get("from"), query.Get("to"), query.Get("period"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, statement)
}

// CashControlAccountHandler GET /api/accounting/cash-control?as_at=&to=
//
// The Cash segment's control account: every custody cash account
// consolidated into one running statement from the position as at as_at,
// each movement labelled with the asset class behind it. See
// services.BuildCashControlAccount for why it reads in base currency where
// the per-account statements read in their own.
func CashControlAccountHandler(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()

	control, err := services.BuildCashControlAccount(query.Get("as_at"), query.Get("to"),
		query.Get("portfolio_id"), query.Get("client_id"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, control)
}

// PeriodComparisonHandler GET /api/accounting/comparison?from=&to=&period=
func PeriodComparisonHandler(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()

	comparison, err := services.BuildPeriodComparison(
		query.Get("from"), query.Get("to"), query.Get("period"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, comparison)
}

// DrilldownHandler GET /api/accounting/drilldown?account=&accounts=&side=&transaction_id=&client_id=&portfolio_id=&order_id=&type=&from=&to=
// The postings behind one figure on a statement. accounts is a
// comma-separated list, for a figure summed across more than one account at
// once — "Cash by custodian"'s own total for one bank, say — and is ignored
// when account is also given.
func DrilldownHandler(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()

	var accounts []string
	if raw := strings.TrimSpace(query.Get("accounts")); raw != "" {
		for _, code := range strings.Split(raw, ",") {
			if code = strings.TrimSpace(code); code != "" {
				accounts = append(accounts, code)
			}
		}
	}

	drilldown, err := services.BuildDrilldown(services.DrilldownFilters{
		Account:       query.Get("account"),
		Accounts:      accounts,
		Side:          query.Get("side"),
		TransactionID: query.Get("transaction_id"),
		ClientID:      query.Get("client_id"),
		PortfolioID:   query.Get("portfolio_id"),
		OrderID:       query.Get("order_id"),
		TxnType:       query.Get("type"),
		From:          query.Get("from"),
		To:            query.Get("to"),
	})
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, drilldown)
}

// AccountingReconciliationHandler GET /api/accounting/reconciliation
func AccountingReconciliationHandler(w http.ResponseWriter, r *http.Request) {
	result, err := services.BuildAccountingReconciliation()
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func transactionFilters(r *http.Request) services.TransactionFilters {
	query := r.URL.Query()
	return services.TransactionFilters{
		Type:        query.Get("type"),
		Status:      query.Get("status"),
		ClientID:    query.Get("client_id"),
		PortfolioID: query.Get("portfolio_id"),
		From:        query.Get("from"),
		To:          query.Get("to"),
	}
}

// LineageIntegrityHandler GET /api/accounting/lineage-integrity
//
// Whether every figure on the books can still be traced back to the
// transaction that made it: postings whose transaction is gone, transactions
// that never reached the ledger, legs that do not balance, postings to an
// account the chart does not define, and references pointing at records that
// no longer exist.
//
// Reports; never repairs. See services.BuildLineageIntegrityReport.
func LineageIntegrityHandler(w http.ResponseWriter, r *http.Request) {
	report, err := services.BuildLineageIntegrityReport()
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, report)
}
