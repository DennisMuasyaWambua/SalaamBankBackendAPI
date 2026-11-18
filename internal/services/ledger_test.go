package services

// The posting rules, checked against the worked examples in
// docs/PHASE_3_4_SPEC.md §6. The line builders are pure, so every figure
// here is verified without a database — the database-level invariants are
// exercised separately in ledger_db_test.go.

import (
	"testing"

	"fundmanagementbackend/internal/models"
	"fundmanagementbackend/internal/money"
)

func dec(t *testing.T, value string) money.Numeric {
	t.Helper()
	parsed, err := money.NumericFromString(value)
	if err != nil {
		t.Fatalf("NumericFromString(%q): %v", value, err)
	}
	return parsed
}

// lineAt finds the single line on an account, failing if there is not
// exactly one — a builder that emitted two legs to the same account would
// otherwise pass unnoticed.
func lineAt(t *testing.T, lines []ledgerLine, account string) ledgerLine {
	t.Helper()
	var found []ledgerLine
	for _, line := range lines {
		if line.AccountCode == account {
			found = append(found, line)
		}
	}
	if len(found) != 1 {
		t.Fatalf("expected exactly one line on %s, found %d", account, len(found))
	}
	return found[0]
}

func assertAmount(t *testing.T, line ledgerLine, side, amount string) {
	t.Helper()
	if line.Side != side {
		t.Errorf("%s: side = %s, want %s", line.AccountCode, line.Side, side)
	}
	if got := line.Amount.StringFixed(money.PresentScale); got != amount {
		t.Errorf("%s: amount = %s, want %s", line.AccountCode, got, amount)
	}
}

/* ---- WE-1: an equity purchase ----------------------------------------- */

// 100,000 at 42.75 with 1.5% commission, FVTPL so the commission is
// expensed. Trade date only: no cash moves until the settlement bridge.
func TestBuildTradeLinesBuy(t *testing.T) {
	lines, err := buildTradeLines(tradeSpec{
		Side: models.LedgerTradeBuy, SecurityID: "sec-1",
		Quantity: dec(t, "100000"), UnitPrice: dec(t, "42.75"),
		Costs: dec(t, "64125.00"), Currency: "KES", FXRate: dec(t, "1"),
		TradeDate: "2026-11-02", CapitaliseCost: false,
	})
	if err != nil {
		t.Fatalf("buildTradeLines: %v", err)
	}

	assertAmount(t, lineAt(t, lines, AccClientInvestments), models.SideDebit, "4275000.00")
	assertAmount(t, lineAt(t, lines, AccClientTransactionCosts), models.SideDebit, "64125.00")
	assertAmount(t, lineAt(t, lines, AccClientUnsettledPurchases), models.SideCredit, "4339125.00")

	if err := assertBalanced(lines, models.LedgerTradeBuy); err != nil {
		t.Errorf("a buy should balance: %v", err)
	}

	// The holding carries the quantity; nothing else does.
	holding := lineAt(t, lines, AccClientInvestments)
	if got := holding.Quantity.StringFixed(4); got != "100000.0000" {
		t.Errorf("holding quantity = %s, want 100000.0000", got)
	}
	if !lineAt(t, lines, AccClientUnsettledPurchases).Quantity.IsZero() {
		t.Error("the payable leg should carry no quantity")
	}

	// Every leg is dated to the trade. Cash is untouched until settlement,
	// which is the whole two-date rule.
	for _, line := range lines {
		if line.ValueDate != "2026-11-02" {
			t.Errorf("%s dated %s, want the trade date", line.AccountCode, line.ValueDate)
		}
		if line.AccountRole == models.RoleCash {
			t.Errorf("%s: a trade must not move cash", line.AccountCode)
		}
	}
}

// Anything but FVTPL capitalises the cost into the holding rather than
// expensing it — IFRS 9, and CoB reg 35's requirement to follow it.
func TestBuyCapitalisesCostWhenNotFVTPL(t *testing.T) {
	lines, err := buildTradeLines(tradeSpec{
		Side: models.LedgerTradeBuy, SecurityID: "sec-1",
		Quantity: dec(t, "100000"), UnitPrice: dec(t, "42.75"),
		Costs: dec(t, "64125.00"), Currency: "KES", FXRate: dec(t, "1"),
		TradeDate: "2026-11-02", CapitaliseCost: true,
	})
	if err != nil {
		t.Fatalf("buildTradeLines: %v", err)
	}

	assertAmount(t, lineAt(t, lines, AccClientInvestments), models.SideDebit, "4339125.00")
	for _, line := range lines {
		if line.AccountCode == AccClientTransactionCosts {
			t.Error("a capitalised cost should not also be expensed")
		}
	}
	if err := assertBalanced(lines, models.LedgerTradeBuy); err != nil {
		t.Errorf("a capitalised buy should balance: %v", err)
	}
}

/* ---- WE-2: a sale, with proportional cost relief ---------------------- */

// Holding 150,000 at a cost of 6,535,000. Sell 60,000 at 47.10, commission
// 42,390. Cost relieved is 2,614,000 exactly, so the gain is 212,000.
func TestBuildTradeLinesSellBooksTheGain(t *testing.T) {
	relieved, err := relieveCost(dec(t, "150000"), dec(t, "6535000"), dec(t, "60000"))
	if err != nil {
		t.Fatalf("relieveCost: %v", err)
	}
	if got := relieved.StringFixed(money.PresentScale); got != "2614000.00" {
		t.Fatalf("cost relieved = %s, want 2614000.00", got)
	}

	lines, err := buildTradeLines(tradeSpec{
		Side: models.LedgerTradeSell, SecurityID: "sec-1",
		Quantity: dec(t, "60000"), UnitPrice: dec(t, "47.10"),
		Costs: dec(t, "42390.00"), Currency: "KES", FXRate: dec(t, "1"),
		TradeDate: "2026-11-10", CostRelieved: relieved,
	})
	if err != nil {
		t.Fatalf("buildTradeLines: %v", err)
	}

	assertAmount(t, lineAt(t, lines, AccClientUnsettledSales), models.SideDebit, "2783610.00")
	assertAmount(t, lineAt(t, lines, AccClientTransactionCosts), models.SideDebit, "42390.00")
	assertAmount(t, lineAt(t, lines, AccClientInvestments), models.SideCredit, "2614000.00")
	assertAmount(t, lineAt(t, lines, AccClientRealisedGain), models.SideCredit, "212000.00")

	if err := assertBalanced(lines, models.LedgerTradeSell); err != nil {
		t.Errorf("a sale should balance: %v", err)
	}
	if got := lineAt(t, lines, AccClientInvestments).Quantity.StringFixed(4); got != "-60000.0000" {
		t.Errorf("disposal quantity = %s, want -60000.0000", got)
	}
}

// A sale below cost books a loss on the debit side instead.
func TestSellBelowCostBooksALoss(t *testing.T) {
	lines, err := buildTradeLines(tradeSpec{
		Side: models.LedgerTradeSell, SecurityID: "sec-1",
		Quantity: dec(t, "60000"), UnitPrice: dec(t, "40.00"),
		Costs: dec(t, "36000.00"), Currency: "KES", FXRate: dec(t, "1"),
		TradeDate: "2026-11-10", CostRelieved: dec(t, "2614000.00"),
	})
	if err != nil {
		t.Fatalf("buildTradeLines: %v", err)
	}

	// Consideration 2,400,000 against cost 2,614,000: a loss of 214,000.
	assertAmount(t, lineAt(t, lines, AccClientRealisedLoss), models.SideDebit, "214000.00")
	for _, line := range lines {
		if line.AccountCode == AccClientRealisedGain {
			t.Error("a loss-making sale should not book a gain")
		}
	}
	if err := assertBalanced(lines, models.LedgerTradeSell); err != nil {
		t.Errorf("a loss-making sale should balance: %v", err)
	}
}

// Relief is proportional to the cost carried, never average cost times
// quantity — the rule, and the arithmetic that shows why.
func TestCostReliefIsProportional(t *testing.T) {
	// A third of a holding whose cost does not divide evenly.
	relieved, err := relieveCost(dec(t, "3"), dec(t, "100"), dec(t, "1"))
	if err != nil {
		t.Fatalf("relieveCost: %v", err)
	}
	if got := relieved.StringFixed(money.PresentScale); got != "33.33" {
		t.Errorf("relieved = %s, want 33.33", got)
	}

	// Selling the whole holding relieves the whole cost, exactly.
	whole, err := relieveCost(dec(t, "3"), dec(t, "100"), dec(t, "3"))
	if err != nil {
		t.Fatalf("relieveCost: %v", err)
	}
	if got := whole.StringFixed(money.PresentScale); got != "100.00" {
		t.Errorf("relieving the whole holding = %s, want 100.00", got)
	}
}

func TestCannotSellMoreThanIsHeld(t *testing.T) {
	if _, err := relieveCost(dec(t, "100"), dec(t, "1000"), dec(t, "101")); err == nil {
		t.Error("overselling should be refused")
	}
	if _, err := relieveCost(dec(t, "0"), dec(t, "0"), dec(t, "1")); err == nil {
		t.Error("selling from an empty holding should be refused")
	}
}

/* ---- The settlement bridge -------------------------------------------- */

// The leg that makes settled cash mean something: it clears the payable the
// trade raised, on the settlement date, and nothing else.
func TestBuildSettlementLines(t *testing.T) {
	buy, err := buildSettlementLines(settlementSpec{
		Side: models.LedgerTradeBuy, Amount: dec(t, "4339125.00"),
		Currency: "KES", FXRate: dec(t, "1"), SettlementDate: "2026-11-05",
	})
	if err != nil {
		t.Fatalf("buildSettlementLines: %v", err)
	}
	assertAmount(t, lineAt(t, buy, AccClientUnsettledPurchases), models.SideDebit, "4339125.00")
	assertAmount(t, lineAt(t, buy, AccClientCash), models.SideCredit, "4339125.00")
	for _, line := range buy {
		if line.ValueDate != "2026-11-05" {
			t.Errorf("%s dated %s, want the settlement date", line.AccountCode, line.ValueDate)
		}
	}
	if err := assertBalanced(buy, models.LedgerTradeSettlement); err != nil {
		t.Errorf("a purchase settlement should balance: %v", err)
	}

	sell, err := buildSettlementLines(settlementSpec{
		Side: models.LedgerTradeSell, Amount: dec(t, "2783610.00"),
		Currency: "KES", FXRate: dec(t, "1"), SettlementDate: "2026-11-13",
	})
	if err != nil {
		t.Fatalf("buildSettlementLines: %v", err)
	}
	assertAmount(t, lineAt(t, sell, AccClientCash), models.SideDebit, "2783610.00")
	assertAmount(t, lineAt(t, sell, AccClientUnsettledSales), models.SideCredit, "2783610.00")
}

/* ---- Cash flows -------------------------------------------------------- */

func TestBuildCashFlowLines(t *testing.T) {
	deposit, err := buildCashFlowLines(cashFlowSpec{
		Direction: models.LedgerCashDeposit, Amount: dec(t, "5000000.00"),
		Currency: "KES", FXRate: dec(t, "1"), ValueDate: "2026-11-02",
	})
	if err != nil {
		t.Fatalf("buildCashFlowLines: %v", err)
	}
	assertAmount(t, lineAt(t, deposit, AccClientCash), models.SideDebit, "5000000.00")
	assertAmount(t, lineAt(t, deposit, AccClientContributions), models.SideCredit, "5000000.00")
	if err := assertBalanced(deposit, models.LedgerCashDeposit); err != nil {
		t.Errorf("a deposit should balance: %v", err)
	}

	withdrawal, err := buildCashFlowLines(cashFlowSpec{
		Direction: models.LedgerCashWithdrawal, Amount: dec(t, "250000.00"),
		Currency: "KES", FXRate: dec(t, "1"), ValueDate: "2026-11-02",
	})
	if err != nil {
		t.Fatalf("buildCashFlowLines: %v", err)
	}
	assertAmount(t, lineAt(t, withdrawal, AccClientCash), models.SideCredit, "250000.00")
	assertAmount(t, lineAt(t, withdrawal, AccClientWithdrawals), models.SideDebit, "250000.00")

	if _, err := buildCashFlowLines(cashFlowSpec{
		Direction: models.LedgerCashDeposit, Amount: dec(t, "0"),
		Currency: "KES", FXRate: dec(t, "1"), ValueDate: "2026-11-02",
	}); err == nil {
		t.Error("a cash flow of nothing should be refused")
	}
}

/* ---- The balance invariant -------------------------------------------- */

func TestAssertBalancedRefusesWhatDoesNotBalance(t *testing.T) {
	lopsided := []ledgerLine{
		{AccountCode: AccClientCash, Side: models.SideDebit, Amount: dec(t, "100"), FXRate: dec(t, "1"), Currency: "KES"},
		{AccountCode: AccClientContributions, Side: models.SideCredit, Amount: dec(t, "99"), FXRate: dec(t, "1"), Currency: "KES"},
	}
	if err := assertBalanced(lopsided, models.LedgerCashDeposit); err == nil {
		t.Error("debits of 100 against credits of 99 should be refused")
	}

	single := []ledgerLine{
		{AccountCode: AccClientCash, Side: models.SideDebit, Amount: dec(t, "100"), FXRate: dec(t, "1"), Currency: "KES"},
	}
	if err := assertBalanced(single, models.LedgerCashDeposit); err == nil {
		t.Error("a one-legged entry should be refused")
	}
}

// An FX conversion balances in base currency and deliberately does not
// balance per currency — WE-6. Every other type must do both.
func TestFXConversionIsTheOnlyPerCurrencyException(t *testing.T) {
	// USD 100,000 out at a cost rate of 128.90, KES 12,945,500 in at
	// 129.4550, with the 55,500 difference booked as a realised gain.
	conversion := []ledgerLine{
		{AccountCode: AccClientCash, Side: models.SideDebit, Currency: "KES",
			Amount: dec(t, "12945500.00"), FXRate: dec(t, "1")},
		{AccountCode: AccClientCash, Side: models.SideCredit, Currency: "USD",
			Amount: dec(t, "100000.00"), FXRate: dec(t, "128.90")},
		{AccountCode: AccClientFXGain, Side: models.SideCredit, Currency: "KES",
			Amount: dec(t, "55500.00"), FXRate: dec(t, "1")},
	}
	if err := assertBalanced(conversion, models.LedgerFXConversion); err != nil {
		t.Errorf("an FX conversion should balance in base currency: %v", err)
	}
	// The same legs, called anything else, are refused.
	if err := assertBalanced(conversion, models.LedgerCashDeposit); err == nil {
		t.Error("a non-FX entry that does not balance per currency should be refused")
	}
}

// The base amount is what balances, so a two-currency entry that balances in
// base is correct even though the face amounts differ.
func TestBalanceIsCheckedInBaseCurrency(t *testing.T) {
	lines := []ledgerLine{
		{AccountCode: AccClientCash, Side: models.SideDebit, Currency: "USD",
			Amount: dec(t, "1000.00"), FXRate: dec(t, "129.4550")},
		{AccountCode: AccClientContributions, Side: models.SideCredit, Currency: "USD",
			Amount: dec(t, "1000.00"), FXRate: dec(t, "129.4550")},
	}
	if err := assertBalanced(lines, models.LedgerCashDeposit); err != nil {
		t.Errorf("should balance: %v", err)
	}
	if got := lines[0].baseAmount().StringFixed(money.PresentScale); got != "129455.00" {
		t.Errorf("base amount = %s, want 129455.00", got)
	}
}

/* ---- WE-3: reversal ---------------------------------------------------- */

// A reversal is the exact contra: every side flips, every quantity negates,
// and every value date is kept. Keeping the dates is what makes it actually
// undo the entry rather than leave the position wrong in between.
func TestMirrorLinesIsAnExactContra(t *testing.T) {
	security := "sec-1"
	price := dec(t, "42.75")
	original := []models.TransactionLine{
		{AccountCode: AccClientInvestments, AccountRole: models.RoleHolding,
			Side: models.SideDebit, ValueDate: "2026-11-02", Currency: "KES",
			Amount: dec(t, "4275000.00"), FXRate: dec(t, "1"),
			Quantity: dec(t, "100000"), SecurityID: &security, UnitPrice: &price},
		{AccountCode: AccClientTransactionCosts, AccountRole: models.RoleExpense,
			Side: models.SideDebit, ValueDate: "2026-11-02", Currency: "KES",
			Amount: dec(t, "64125.00"), FXRate: dec(t, "1")},
		{AccountCode: AccClientUnsettledPurchases, AccountRole: models.RolePayableSettlement,
			Side: models.SideCredit, ValueDate: "2026-11-02", Currency: "KES",
			Amount: dec(t, "4339125.00"), FXRate: dec(t, "1")},
	}

	mirrored := mirrorLines(original)
	if len(mirrored) != len(original) {
		t.Fatalf("mirrored %d lines, want %d", len(mirrored), len(original))
	}

	assertAmount(t, lineAt(t, mirrored, AccClientInvestments), models.SideCredit, "4275000.00")
	assertAmount(t, lineAt(t, mirrored, AccClientTransactionCosts), models.SideCredit, "64125.00")
	assertAmount(t, lineAt(t, mirrored, AccClientUnsettledPurchases), models.SideDebit, "4339125.00")

	if got := lineAt(t, mirrored, AccClientInvestments).Quantity.StringFixed(4); got != "-100000.0000" {
		t.Errorf("mirrored quantity = %s, want -100000.0000", got)
	}
	for i, line := range mirrored {
		if line.ValueDate != normaliseDate(original[i].ValueDate) {
			t.Errorf("line %d: a reversal keeps the original value date, got %s", i, line.ValueDate)
		}
	}
	if err := assertBalanced(mirrored, models.LedgerReversal); err != nil {
		t.Errorf("a reversal should balance: %v", err)
	}

	// Original plus contra nets to nothing on every account and quantity.
	net := map[string]money.Numeric{}
	quantity := money.Numeric{}
	for _, line := range original {
		net[line.AccountCode] = net[line.AccountCode].Add(signed(line.Side, line.Amount))
		quantity = quantity.Add(line.Quantity)
	}
	for _, line := range mirrored {
		net[line.AccountCode] = net[line.AccountCode].Add(signed(line.Side, line.Amount))
		quantity = quantity.Add(line.Quantity)
	}
	for account, balance := range net {
		if !balance.IsZero() {
			t.Errorf("%s nets to %s after reversal, want zero",
				account, balance.StringFixed(money.PresentScale))
		}
	}
	if !quantity.IsZero() {
		t.Errorf("quantity nets to %s after reversal, want zero", quantity.StringFixed(4))
	}
}

// A date read back from the database as a timestamp is still the same date.
func TestMirrorLinesNormalisesTimestampDates(t *testing.T) {
	mirrored := mirrorLines([]models.TransactionLine{
		{AccountCode: AccClientCash, Side: models.SideDebit, ValueDate: "2026-11-02T00:00:00Z",
			Currency: "KES", Amount: dec(t, "1"), FXRate: dec(t, "1")},
	})
	if mirrored[0].ValueDate != "2026-11-02" {
		t.Errorf("value date = %s, want 2026-11-02", mirrored[0].ValueDate)
	}
}

func signed(side string, amount money.Numeric) money.Numeric {
	if side == models.SideCredit {
		return amount.Neg()
	}
	return amount
}
