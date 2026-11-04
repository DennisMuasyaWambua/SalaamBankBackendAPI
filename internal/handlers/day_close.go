package handlers

// The day close, the trust reconciliation and the mandate rules — Sprint 7 of
// docs/PHASE_3_4_SPEC.md.
//
// Binding and serialising only. Which gates stop a day, who may sign off a
// reconciliation, and what a breach needs before it counts as reviewed are
// all in the services.

import (
	"net/http"
	"strings"
	"time"

	"fundmanagementbackend/internal/services"

	"github.com/go-chi/chi/v5"
)

/* ---- The day close ----------------------------------------------------- */

// DayClosePreflightHandler POST /api/day-close/{date}/preflight
//
// Every gate with its pass or fail, its count and its reason. Writes the
// attempt but never the lock: the point is to be runnable as often as anybody
// likes.
func DayClosePreflightHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}

	preflight, err := services.PreflightDay(actor, chi.URLParam(r, "date"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, preflight)
}

// LockDayHandler POST /api/day-close/{date}/lock
//
// 409 with the list of what is outstanding when a hard gate fails. The
// refusal is the useful part of this endpoint: a lock that succeeded would
// have said nothing a reader needed to know.
func LockDayHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}

	lock, err := services.LockDay(actor, chi.URLParam(r, "date"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, lock)
}

// DayCloseCalendarHandler GET /api/day-close?from=&to=
func DayCloseCalendarHandler(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	locks, err := services.DayCloseCalendar(query.Get("from"), query.Get("to"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, locks)
}

// DayCloseAttemptsHandler GET /api/day-close/{date}/attempts
//
// Every gate result for the date, newest attempt first — the record of what
// was wrong on the third try and right on the fourth.
func DayCloseAttemptsHandler(w http.ResponseWriter, r *http.Request) {
	results, err := services.DayCloseAttempts(chi.URLParam(r, "date"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, results)
}

// DayLockHandler GET /api/day-close/{date}
func DayLockHandler(w http.ResponseWriter, r *http.Request) {
	lock, err := services.DayLockFor(chi.URLParam(r, "date"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, lock)
}

// RequestDayReopenHandler POST /api/day-close/{date}/reopen-requests
//
// 201 and the day is still locked: the request records somebody asking, and
// a different person has to agree before anything reopens.
func RequestDayReopenHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}

	var input struct {
		Reason string `json:"reason"`
	}
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}

	request, err := services.RequestDayReopen(actor, chi.URLParam(r, "date"), input.Reason)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, request)
}

// ListDayReopenRequestsHandler GET /api/day-close/reopen-requests?state=
func ListDayReopenRequestsHandler(w http.ResponseWriter, r *http.Request) {
	requests, err := services.ListDayReopenRequests(r.URL.Query().Get("state"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, requests)
}

// DecideDayReopenHandler POST /api/day-close/reopen-requests/{requestID}/decide
func DecideDayReopenHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}

	var input struct {
		Approve bool   `json:"approve"`
		Note    string `json:"note"`
	}
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}

	request, err := services.DecideDayReopen(actor,
		chi.URLParam(r, "requestID"), input.Approve, input.Note)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, request)
}

// ReopenDayHandler POST /api/day-close/{date}/reopen
//
// Consumes the approved request, so a second reopening of the same day costs
// a fresh approval.
func ReopenDayHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}

	var input struct {
		RequestID string `json:"request_id"`
	}
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}

	lock, err := services.ReopenDay(actor, chi.URLParam(r, "date"), input.RequestID)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, lock)
}

/* ---- Reconciliation ---------------------------------------------------- */

// LoadBankStatementHandler POST /api/reconciliation/statements
func LoadBankStatementHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}

	var input services.StatementInput
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}

	statement, err := services.LoadBankStatement(actor, input)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, statement)
}

// ListBankStatementsHandler GET /api/reconciliation/statements?cash_account_id=
func ListBankStatementsHandler(w http.ResponseWriter, r *http.Request) {
	statements, err := services.ListBankStatements(r.URL.Query().Get("cash_account_id"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, statements)
}

// GetBankStatementHandler GET /api/reconciliation/statements/{statementID}
func GetBankStatementHandler(w http.ResponseWriter, r *http.Request) {
	statement, err := services.BankStatementFor(chi.URLParam(r, "statementID"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, statement)
}

// RunCashReconciliationHandler POST /api/reconciliation/cash/run
func RunCashReconciliationHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}

	var input struct {
		CashAccountID string `json:"cash_account_id"`
		AsOf          string `json:"as_of"`
	}
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}

	recon, err := services.RunCashReconciliation(actor, input.CashAccountID, input.AsOf)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, recon)
}

// ListReconciliationsHandler GET /api/reconciliation?type=&scope_ref=&as_of=
func ListReconciliationsHandler(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	reconciliations, err := services.ListReconciliations(
		query.Get("type"), query.Get("scope_ref"), query.Get("as_of"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, reconciliations)
}

// GetReconciliationHandler GET /api/reconciliation/{reconciliationID}
func GetReconciliationHandler(w http.ResponseWriter, r *http.Request) {
	recon, err := services.ReconciliationFor(chi.URLParam(r, "reconciliationID"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, recon)
}

// SignOffReconciliationHandler POST /api/reconciliation/{reconciliationID}/sign-off
//
// Refused to the preparer, and refused while a break is still open.
func SignOffReconciliationHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}

	recon, err := services.SignOffReconciliation(actor, chi.URLParam(r, "reconciliationID"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, recon)
}

// ListBreaksHandler GET /api/reconciliation/breaks?status=&reconciliation_id=
//
// `status=OPEN_ANY` is the worklist: everything open or being investigated,
// oldest first.
func ListBreaksHandler(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	breaks, err := services.ListBreaks(query.Get("status"), query.Get("reconciliation_id"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, breaks)
}

// AssignBreakHandler POST /api/reconciliation/breaks/{breakID}/assign
func AssignBreakHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}

	var input struct {
		OwnerUserID int64  `json:"owner_user_id"`
		Status      string `json:"status"`
	}
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}

	item, err := services.AssignBreak(actor, chi.URLParam(r, "breakID"),
		input.OwnerUserID, input.Status)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, item)
}

// ResolveBreakHandler POST /api/reconciliation/breaks/{breakID}/resolve
func ResolveBreakHandler(w http.ResponseWriter, r *http.Request) {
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

	item, err := services.ResolveBreak(actor, chi.URLParam(r, "breakID"),
		input.Status, input.Note)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, item)
}

/* ---- Mandate rules ----------------------------------------------------- */

// ListMandateRulesHandler GET /api/mandate-rules?scope=&portfolio_id=&include_expired=
func ListMandateRulesHandler(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	rules, err := services.ListMandateRules(query.Get("scope"), query.Get("portfolio_id"),
		strings.EqualFold(query.Get("include_expired"), "true"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, rules)
}

// SetMandateRuleHandler POST /api/mandate-rules
//
// Opens a rule and closes the one it replaces. Never an edit: a trade allowed
// last month was allowed under the rules in force then.
func SetMandateRuleHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}

	var input services.MandateRuleInput
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}

	rule, err := services.SetMandateRule(actor, input)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, rule)
}

// EvaluateMandateHandler GET /api/portfolios/{portfolioID}/mandate?as_of=
//
// Every rule in force measured against what the portfolio actually holds.
// Read-only and raises nothing: the sweep is what writes breaches.
func EvaluateMandateHandler(w http.ResponseWriter, r *http.Request) {
	asOf := r.URL.Query().Get("as_of")
	if strings.TrimSpace(asOf) == "" {
		asOf = time.Now().Format("2006-01-02")
	}
	evaluation, err := services.EvaluateMandate(chi.URLParam(r, "portfolioID"), asOf)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, evaluation)
}

// RunMandateSweepHandler POST /api/mandate-rules/sweep
//
// Run after the day's trading and after the valuation, because a percentage
// of NAV needs the NAV. One breach per rule, portfolio and date.
func RunMandateSweepHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}

	var input struct {
		AsOf         string   `json:"as_of"`
		PortfolioIDs []string `json:"portfolio_ids"`
	}
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}

	report, err := services.RunMandateSweep(actor, input.AsOf, input.PortfolioIDs)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, report)
}

// ListMandateBreachesHandler GET /api/mandate-rules/breaches?status=&portfolio_id=
func ListMandateBreachesHandler(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	breaches, err := services.ListMandateBreaches(
		query.Get("status"), query.Get("portfolio_id"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, breaches)
}

// ReviewMandateBreachHandler POST /api/mandate-rules/breaches/{breachID}/review
//
// The judgement the day close waits for: corrected, or accepted with a
// reason.
func ReviewMandateBreachHandler(w http.ResponseWriter, r *http.Request) {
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

	breach, err := services.ReviewMandateBreach(actor, chi.URLParam(r, "breachID"),
		input.Status, input.Note)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, breach)
}
