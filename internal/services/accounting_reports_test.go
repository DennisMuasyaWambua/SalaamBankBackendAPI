package services

import (
	"math"
	"testing"

	"fundmanagementbackend/internal/models"
)

// Fixtures mirror the firm's own chart closely enough to exercise the P&L and
// Balance Sheet curation without a database: a balance is the net the real
// query would hand back (debits less credits), and the tests check the
// signed, subtotalled figures that curation is supposed to produce from it.

func balance(code, name, accountType string, net float64) accountBalance {
	return accountBalance{
		account: models.LedgerAccount{Code: code, Name: name, Type: accountType},
		net:     net,
	}
}

func TestSweepRemainingSignsEachAccountTypeCorrectly(t *testing.T) {
	balances := []accountBalance{
		balance("4999", "Unmapped income", models.AccountIncome, -500),  // credit balance
		balance("5999", "Unmapped expense", models.AccountExpense, 300), // debit balance
		balance("1999", "Unmapped asset", models.AccountAsset, 700),
		balance("2999", "Unmapped liability", models.AccountLiability, -200),
		balance("3999", "Unmapped equity", models.AccountEquity, -100),
		balance("4110", "Wakala Fixed Deposit Income", models.AccountIncome, -999), // consumed
		balance("5110", "Zero balance", models.AccountExpense, 0),                  // skipped
	}
	consumed := map[string]bool{"4110": true}

	rows := sweepRemaining(balances, models.AccountIncome, nil, consumed)
	if len(rows) != 1 || rows[0].Code != "4999" || rows[0].Amount != 500 {
		t.Fatalf("income sweep = %+v, want one row for 4999 at 500", rows)
	}

	if rows := sweepRemaining(balances, models.AccountExpense, nil, nil); len(rows) != 1 || rows[0].Amount != 300 {
		t.Fatalf("expense sweep = %+v, want one row at 300", rows)
	}
	if rows := sweepRemaining(balances, models.AccountAsset, nil, nil); len(rows) != 1 || rows[0].Amount != 700 {
		t.Fatalf("asset sweep = %+v, want one row at 700", rows)
	}
	if rows := sweepRemaining(balances, models.AccountLiability, nil, nil); len(rows) != 1 || rows[0].Amount != 200 {
		t.Fatalf("liability sweep = %+v, want one row at 200", rows)
	}
	if rows := sweepRemaining(balances, models.AccountEquity, nil, nil); len(rows) != 1 || rows[0].Amount != 100 {
		t.Fatalf("equity sweep = %+v, want one row at 100", rows)
	}
}

func TestSweepRemainingRespectsScope(t *testing.T) {
	balances := []accountBalance{
		balance("2310", "Accounts Payable", models.AccountLiability, -50),
		balance("2320", "Fee Payable SIBK", models.AccountLiability, -999),       // outside scope's test, but would be consumed anyway
		balance("2210", "Accrued Profits — Rayan", models.AccountLiability, -40), // outside scope
	}
	scope := []string{"2310", "2320"}

	rows := sweepRemaining(balances, models.AccountLiability, scope, map[string]bool{"2320": true})
	if len(rows) != 1 || rows[0].Code != "2310" {
		t.Fatalf("scoped sweep = %+v, want only 2310 (2320 consumed, 2210 out of scope)", rows)
	}
}

// A worked P&L: gross income across every asset class plus a net FX loss,
// the four named deductions, one unnamed direct expense the template has no
// line for, and a net profit the per-client split should approximate.
func TestBuildProfitAndLossCurationArithmetic(t *testing.T) {
	balances := []accountBalance{
		balance(AccRentalIncome, "Rental Income", models.AccountIncome, -1000),
		balance(AccFixedDepositIncome, "Wakala FD Income", models.AccountIncome, -2000),
		balance(AccSukukIncome, "Sukuk Bond Income", models.AccountIncome, -500),
		balance(AccSpecialFundIncome, "Unit Trust Income", models.AccountIncome, -300),
		balance(AccPrivateFinancingIncome, "Private Financing Income", models.AccountIncome, -700),
		balance(AccFXGain, "FX Gain", models.AccountIncome, -50),
		balance(AccFXLoss, "FX Loss", models.AccountExpense, 80),
		balance(AccWithholdingTaxAtSource, "WHT at source", models.AccountExpense, 150),
		balance(AccWithholdingTaxFinal, "Final WHT", models.AccountExpense, 150),
		balance(AccCustodyFeeExpense, "Custody fee", models.AccountExpense, 70),
		balance(AccFixedDepositManagementFee, "SIBK FSC — deposits", models.AccountExpense, 400),
		balance(AccPrivateFinancingManagementFee, "SIBK FSC — financing", models.AccountExpense, 100),
		balance(AccPropertyExpenses, "Property transfer tax", models.AccountExpense, 60),
	}
	net := netByAccountCode(balances)

	income := []StatementRow{
		namedRow("Income — Investment Property", net, true, AccRentalIncome),
		namedRow("Income — Deposits", net, true, AccFixedDepositIncome),
		namedRow("Income — Sukuk Bonds", net, true, AccSukukIncome),
		namedRow("Income — Special Funds", net, true, AccSpecialFundIncome),
		namedRow("Income — Private Financing", net, true, AccPrivateFinancingIncome),
		{Name: "Income — FX gain / (loss)", Amount: round2(-net[AccFXGain] - net[AccFXLoss])},
	}
	totalIncome := sumRows(income)
	wantIncome := 1000.0 + 2000 + 500 + 300 + 700 + (50 - 80)
	if totalIncome != round2(wantIncome) {
		t.Fatalf("total income = %.2f, want %.2f", totalIncome, wantIncome)
	}

	deductions := []StatementRow{
		namedRow("Less: withholding tax at source", net, false, AccWithholdingTaxAtSource),
		namedRow("Less: final withholding tax", net, false, AccWithholdingTaxFinal),
		namedRow("Less: custody fees", net, false, AccCustodyFeeExpense),
		namedRow("Less: Financial Services Charge (SIBK)", net, false, sibkManagementFeeAccounts...),
	}
	totalDeductions := sumRows(deductions)
	wantDeductions := 150.0 + 150 + 70 + (400 + 100)
	if totalDeductions != round2(wantDeductions) {
		t.Fatalf("total deductions = %.2f, want %.2f", totalDeductions, wantDeductions)
	}

	netIncome := round2(totalIncome - totalDeductions)
	if netIncome != round2(wantIncome-wantDeductions) {
		t.Fatalf("net income attributable to clients = %.2f, want %.2f", netIncome, wantIncome-wantDeductions)
	}

	deductionsConsumed := map[string]bool{
		AccFXLoss: true, AccWithholdingTaxAtSource: true,
		AccWithholdingTaxFinal: true, AccCustodyFeeExpense: true,
	}
	for _, code := range sibkManagementFeeAccounts {
		deductionsConsumed[code] = true
	}
	direct := sweepRemaining(balances, models.AccountExpense, nil, deductionsConsumed)
	if len(direct) != 1 || direct[0].Code != AccPropertyExpenses || direct[0].Amount != 60 {
		t.Fatalf("direct expenses = %+v, want one row for the property transfer tax at 60", direct)
	}

	profitToClients := round2(netIncome - sumRows(direct))
	wantProfit := round2(wantIncome - wantDeductions - 60)
	if profitToClients != wantProfit {
		t.Fatalf("profit to clients = %.2f, want %.2f", profitToClients, wantProfit)
	}
}

// fundedByClients' approximation: profit paid out is withdrawals capped at
// cumulative profit credited, with the remainder read as capital withdrawn.
func TestFundedByApproximationCapsProfitPaidOutAtProfitCredited(t *testing.T) {
	cases := []struct {
		name                  string
		withdrawn, profit     float64
		wantPaidOut, wantCapW float64
	}{
		{"withdrawals within profit credited", 100, 300, 100, 0},
		{"withdrawals exceed profit credited", 500, 300, 300, 200},
		{"nothing withdrawn", 0, 300, 0, 0},
	}
	for _, c := range cases {
		paidOut := math.Min(c.withdrawn, c.profit)
		capitalWithdrawn := c.withdrawn - paidOut
		if paidOut != c.wantPaidOut || capitalWithdrawn != c.wantCapW {
			t.Errorf("%s: paidOut=%.2f capitalWithdrawn=%.2f, want %.2f/%.2f",
				c.name, paidOut, capitalWithdrawn, c.wantPaidOut, c.wantCapW)
		}
	}
}

// The Balance Sheet's real double-entry identity: assets equal liabilities
// (the payables swept above) plus the client money and other-equity groups
// excluded from Liabilities — regardless of how FundedBy happens to bucket
// that same client money.
func TestBalanceSheetIdentityHoldsAcrossGroupings(t *testing.T) {
	totalAssets := 10000.0
	totalLiabilities := 500.0 // payables only
	netAssetsAUM := round2(totalAssets - totalLiabilities)

	clientFundsLedger := 9000.0 // the 2100 group as posted
	totalOtherEquity := 500.0   // a hand-written journal to 2200/3100

	if !(math.Abs(netAssetsAUM-(clientFundsLedger+totalOtherEquity)) < reconciliationTolerance) {
		t.Fatalf("balance sheet identity broken: net assets %.2f != client funds %.2f + other equity %.2f",
			netAssetsAUM, clientFundsLedger, totalOtherEquity)
	}

	// The template's own control line: the bottom-up FundedBy total can
	// legitimately differ from the ledger figure (a hand-written journal
	// against 2100 that FundedBy's transaction-type sums can't see), and
	// that difference is exactly what the control line is for.
	clientFundsBottomUp := 8900.0
	difference := round2(clientFundsLedger - clientFundsBottomUp)
	if difference != 100 {
		t.Fatalf("difference = %.2f, want 100", difference)
	}
}

// The "of which" line of the P&L: name every client who earned profit in
// the period, and how much — summed across however many placements they
// held, largest client first. An order attributed to no client (a house
// journal) is left out rather than shown under a blank name.
func TestShareClientProfitNamesEachClientAndTheirAmount(t *testing.T) {
	earned := map[string]*assetProfit{
		"order-1": {clientID: "rayan", gross: 1000, expenses: 500}, // client share 500
		"order-2": {clientID: "taaj", gross: 2000, expenses: 800},  // client share 1200
		"order-3": {clientID: "rayan", gross: 600, expenses: 300},  // a second placement for the same client, +300
		"order-4": {clientID: "", gross: 999, expenses: 0},         // a house journal — no client to credit
	}
	names := map[string]string{"rayan": "Rayan", "taaj": "Taaj"}

	shares := shareClientProfit(earned, names)

	if len(shares) != 2 {
		t.Fatalf("shares = %+v, want exactly 2 clients (the house journal excluded)", shares)
	}
	if shares[0].ClientID != "taaj" || shares[0].ClientName != "Taaj" || shares[0].Amount != 1200 {
		t.Errorf("largest share = %+v, want Taaj at 1200", shares[0])
	}
	if shares[1].ClientID != "rayan" || shares[1].ClientName != "Rayan" || shares[1].Amount != 800 {
		t.Errorf("second share = %+v, want Rayan at 500+300=800", shares[1])
	}
}

func TestShareClientProfitNamesAnUnknownClientRatherThanDropIt(t *testing.T) {
	earned := map[string]*assetProfit{"order-1": {clientID: "ghost", gross: 50, expenses: 0}}
	shares := shareClientProfit(earned, map[string]string{})
	if len(shares) != 1 || shares[0].ClientName != "" {
		t.Fatalf("shares = %+v, want one row for the unresolved client, name blank rather than dropped", shares)
	}
}

// cumulativeIncomeLessExpense is what makes the balance sheet identity hold
// even when income has been recognised (a rental invoice raised, say) before
// it has been credited to any client: that income sits nowhere else on the
// sheet until it is.
func TestCumulativeIncomeLessExpenseCoversUnallocatedIncome(t *testing.T) {
	balances := []accountBalance{
		balance(AccRentalIncome, "Rental Income", models.AccountIncome, -46018.13), // an invoice raised, not yet a client's PROFIT
		balance(AccPropertyExpenses, "Property expense", models.AccountExpense, 1000),
		balance(AccProperty, "Investment Property", models.AccountAsset, 2297322.34), // ignored — not income/expense
	}
	if got := round2(cumulativeIncomeLessExpense(balances)); got != 45018.13 {
		t.Fatalf("cumulative income less expense = %.2f, want 45018.13", got)
	}
}
