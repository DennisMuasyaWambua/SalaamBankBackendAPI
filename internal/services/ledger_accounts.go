package services

// The client-portfolio chart of accounts.
//
// Separate from the firm's own chart in accounting.go, and deliberately so:
// client money is held in trust and must never be reported as the firm's own
// asset (CoB regs 28 to 31). Two charts in two scopes, with no code in
// common, makes that structural rather than a convention somebody has to
// remember when writing a report.
//
// Every account carries a role, and derivation keys off the role rather than
// the code — so the chart can be renumbered, or a second cash account added,
// without touching a single query.

import (
	"log/slog"
	"strings"
	"sync"

	"fundmanagementbackend/internal/models"
)

// The codes. Prefixed C for client so a glance at a line says which ledger
// it belongs to, and the Go constants carry the same prefix so a call site
// cannot post the firm's FX gain to a client portfolio by autocompleting the
// wrong name — three of these would otherwise have collided outright with
// the firm's chart in accounting.go.
const (
	AccClientCash                = "C1010"
	AccClientUnsettledSales      = "C1020"
	AccClientInvestments         = "C1030"
	AccClientRevaluationCarrying = "C1035"
	AccClientAccruedProfit       = "C1040"
	AccClientWithholding         = "C1045"
	AccClientDividendReceivable  = "C1050"
	AccClientUnsettledPurchases  = "C2010"
	AccClientFeePayable          = "C2020"
	AccClientWithdrawalsPayable  = "C2040"
	AccClientContributions       = "C3010"
	AccClientWithdrawals         = "C3020"
	AccClientAccumulatedIncome   = "C3030"
	AccClientRevaluationReserve  = "C3040"
	AccClientLegacyCarryOver     = "C3090"
	AccClientProfitIncome        = "C4010"
	AccClientDividendIncome      = "C4020"
	AccClientRealisedGain        = "C4030"
	AccClientFXGain              = "C4040"
	AccClientFeeExpense          = "C5010"
	AccClientTransactionCosts    = "C5020"
	AccClientRealisedLoss        = "C5030"
	AccClientFXLoss              = "C5040"
	AccClientBankCharges         = "C5050"
)

// clientChart is the chart as seeded. Editing happens in the database, never
// here — the same rule the firm's chart follows.
var clientChart = []models.LedgerAccountDef{
	{Code: AccClientCash, Name: "Client Trust Cash — Settled", AccountType: models.AccountAsset, NormalBalance: "DR", AccountRole: models.RoleCash, SortOrder: 10},
	{Code: AccClientUnsettledSales, Name: "Unsettled Sales Receivable", AccountType: models.AccountAsset, NormalBalance: "DR", AccountRole: models.RoleReceivableSettlement, SortOrder: 20},
	{Code: AccClientInvestments, Name: "Investments at Cost", AccountType: models.AccountAsset, NormalBalance: "DR", AccountRole: models.RoleHolding, RequiresSecurity: true, SortOrder: 30},
	{Code: AccClientRevaluationCarrying, Name: "Investment Revaluation Carrying Adjustment", AccountType: models.AccountAsset, NormalBalance: "DR", AccountRole: models.RoleRevaluation, RequiresSecurity: true, SortOrder: 35},
	{Code: AccClientAccruedProfit, Name: "Accrued Profit Receivable", AccountType: models.AccountAsset, NormalBalance: "DR", AccountRole: models.RoleAccruedIncome, RequiresSecurity: true, SortOrder: 40},
	{Code: AccClientWithholding, Name: "Withholding Tax Recoverable", AccountType: models.AccountAsset, NormalBalance: "DR", AccountRole: models.RoleWithholdingTax, SortOrder: 45},
	{Code: AccClientDividendReceivable, Name: "Dividend Income Receivable", AccountType: models.AccountAsset, NormalBalance: "DR", AccountRole: models.RoleAccruedIncome, RequiresSecurity: true, SortOrder: 50},

	{Code: AccClientUnsettledPurchases, Name: "Unsettled Purchases Payable", AccountType: models.AccountLiability, NormalBalance: "CR", AccountRole: models.RolePayableSettlement, SortOrder: 110},
	// ACCRUED_EXPENSE rather than PAYABLE_SETTLEMENT: a fee earned and not
	// yet invoiced is not money owed on an unsettled trade, and the cash
	// derivation reads the settlement role.
	{Code: AccClientFeePayable, Name: "Management Fee Payable", AccountType: models.AccountLiability, NormalBalance: "CR", AccountRole: models.RoleAccruedExpense, SortOrder: 120},
	{Code: AccClientWithdrawalsPayable, Name: "Client Withdrawals Payable", AccountType: models.AccountLiability, NormalBalance: "CR", AccountRole: models.RolePayableSettlement, SortOrder: 140},

	{Code: AccClientContributions, Name: "Client Capital — Contributions", AccountType: models.AccountEquity, NormalBalance: "CR", AccountRole: models.RoleClientCapital, SortOrder: 210},
	{Code: AccClientWithdrawals, Name: "Client Capital — Withdrawals", AccountType: models.AccountEquity, NormalBalance: "DR", AccountRole: models.RoleClientCapital, SortOrder: 220},
	{Code: AccClientAccumulatedIncome, Name: "Accumulated Income", AccountType: models.AccountEquity, NormalBalance: "CR", AccountRole: models.RoleAccumulatedIncome, SortOrder: 230},
	{Code: AccClientRevaluationReserve, Name: "Unrealised Revaluation Reserve", AccountType: models.AccountEquity, NormalBalance: "CR", AccountRole: models.RoleRevaluation, SortOrder: 240},
	// Where the backfill puts the other side of a legacy position.
	//
	// A migrated holding has to balance against something, and the legacy
	// records carry no transaction that paid for it — so the credit lands
	// here rather than being smeared into client capital, where it would
	// silently overstate what clients had contributed. The balance on this
	// account is exactly how much of the migrated book the source records
	// cannot account for, which is a number worth being able to read.
	{Code: AccClientLegacyCarryOver, Name: "Legacy Carry-Over (migration suspense)", AccountType: models.AccountEquity, NormalBalance: "CR", AccountRole: models.RoleClientCapital, SortOrder: 290},

	{Code: AccClientProfitIncome, Name: "Profit Income — Sukuk and Deposits", AccountType: models.AccountIncome, NormalBalance: "CR", AccountRole: models.RoleIncome, RequiresSecurity: true, SortOrder: 310},
	{Code: AccClientDividendIncome, Name: "Dividend Income", AccountType: models.AccountIncome, NormalBalance: "CR", AccountRole: models.RoleIncome, RequiresSecurity: true, SortOrder: 320},
	{Code: AccClientRealisedGain, Name: "Realised Gain on Disposal", AccountType: models.AccountIncome, NormalBalance: "CR", AccountRole: models.RoleRealisedProfitLoss, RequiresSecurity: true, SortOrder: 330},
	{Code: AccClientFXGain, Name: "Foreign Exchange Gain", AccountType: models.AccountIncome, NormalBalance: "CR", AccountRole: models.RoleFXProfitLoss, SortOrder: 340},

	{Code: AccClientFeeExpense, Name: "Management Fee Expense", AccountType: models.AccountExpense, NormalBalance: "DR", AccountRole: models.RoleExpense, SortOrder: 410},
	{Code: AccClientTransactionCosts, Name: "Transaction Costs", AccountType: models.AccountExpense, NormalBalance: "DR", AccountRole: models.RoleExpense, RequiresSecurity: true, SortOrder: 420},
	{Code: AccClientRealisedLoss, Name: "Realised Loss on Disposal", AccountType: models.AccountExpense, NormalBalance: "DR", AccountRole: models.RoleRealisedProfitLoss, RequiresSecurity: true, SortOrder: 430},
	{Code: AccClientFXLoss, Name: "Foreign Exchange Loss", AccountType: models.AccountExpense, NormalBalance: "DR", AccountRole: models.RoleFXProfitLoss, SortOrder: 440},
	{Code: AccClientBankCharges, Name: "Custody and Bank Charges", AccountType: models.AccountExpense, NormalBalance: "DR", AccountRole: models.RoleExpense, SortOrder: 450},
}

// chartCache keeps the chart in memory. It is read once per posted line to
// check the role and the security requirement, and it changes about never.
var chartCache = struct {
	sync.RWMutex
	byCode map[string]models.LedgerAccountDef
}{}

// EnsureClientChartSeeded puts the client chart on file. Accounts already
// there are left exactly as they are, so a name or a flag an administrator
// corrected survives every restart.
func EnsureClientChartSeeded() {
	for _, account := range clientChart {
		row := account
		row.LedgerScope = models.LedgerScopeClientPortfolio
		row.Active = true
		if err := DB.Where("code = ?", row.Code).FirstOrCreate(&row).Error; err != nil {
			slog.Error("Could not seed a client ledger account",
				"code", account.Code, "error", err)
		}
	}
	invalidateChartCache()
}

func invalidateChartCache() {
	chartCache.Lock()
	chartCache.byCode = nil
	chartCache.Unlock()
}

// ledgerAccount resolves one account definition. An unknown code is an error
// rather than a permissive pass: a line posted to an account nobody defined
// is a line no report will ever find.
func ledgerAccount(code string) (models.LedgerAccountDef, error) {
	chartCache.RLock()
	cached := chartCache.byCode
	chartCache.RUnlock()

	if cached == nil {
		var rows []models.LedgerAccountDef
		if err := DB.Where("ledger_scope = ?", models.LedgerScopeClientPortfolio).
			Find(&rows).Error; err != nil {
			return models.LedgerAccountDef{}, err
		}
		cached = make(map[string]models.LedgerAccountDef, len(rows))
		for _, row := range rows {
			cached[row.Code] = row
		}
		chartCache.Lock()
		chartCache.byCode = cached
		chartCache.Unlock()
	}

	account, ok := cached[strings.ToUpper(strings.TrimSpace(code))]
	if !ok {
		return models.LedgerAccountDef{}, BadRequest("No client ledger account is defined for " + code)
	}
	if !account.Active {
		return models.LedgerAccountDef{}, BadRequest(account.Name + " is deactivated and cannot be posted to")
	}
	return account, nil
}

// ListClientChart returns the chart for the screens, in presentation order.
func ListClientChart() ([]models.LedgerAccountDef, error) {
	var rows []models.LedgerAccountDef
	err := DB.Where("ledger_scope = ?", models.LedgerScopeClientPortfolio).
		Order("sort_order, code").Find(&rows).Error
	return rows, err
}
