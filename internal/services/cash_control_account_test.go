package services

import (
	"testing"

	"fundmanagementbackend/internal/models"
)

// controlLeg is one leg in the fixtures below — only the fields
// foldCashControlLines actually reads. Unlike the per-account statement's
// own fixture, these span two accounts, since consolidating them is the
// whole point of a control account.
func controlLeg(date, entryNo, account, txnID, side string, amount float64) models.JournalEntry {
	return models.JournalEntry{
		EntryDate:     date,
		EntryNo:       entryNo,
		AccountCode:   account,
		TransactionID: txnID,
		Side:          side,
		Amount:        amount,
	}
}

// A control account opens on what the accounts held at the stated date and
// runs forward from there: the placement that funded them is the opening
// position, not a movement within the period, and every movement after it
// carries the class that caused it.
func TestCashControlAccountOpensOnThePositionAndRunsForward(t *testing.T) {
	legs := []models.JournalEntry{
		controlLeg("2025-06-01", "OPEN", AccCashBOAUSD, "open-1", models.SideDebit, 1_000_000),
		controlLeg("2025-11-30", "PRIOR", AccCashBOAUSD, "prior-1", models.SideDebit, 5_000),
		controlLeg("2026-02-10", "FD1", AccCashBOAUSD, "fd-1", models.SideCredit, 400_000),
		controlLeg("2026-03-10", "SUK1", AccCashAbsaUSD, "suk-1", models.SideCredit, 250_000),
		controlLeg("2026-04-10", "FD2", AccCashBOAUSD, "fd-2", models.SideDebit, 12_000),
	}
	accounts := map[string]models.LedgerAccount{
		AccCashBOAUSD:  {Code: AccCashBOAUSD, Name: "BOA Custody Account — USD"},
		AccCashAbsaUSD: {Code: AccCashAbsaUSD, Name: "Absa Custody Account — USD"},
	}
	categories := map[string]string{
		"open-1":  "Client Funds",
		"prior-1": "Profit Received",
		"fd-1":    "Investment",
		"suk-1":   "Investment",
		"fd-2":    "Profit Received",
	}
	sources := map[string]cashMovementSource{
		"prior-1": {TxnType: models.TxnTypeProfitReceived, AssetClass: "Fixed Deposit"},
		"fd-1":    {TxnType: models.TxnTypeInvestment, AssetClass: "Fixed Deposit"},
		"suk-1":   {TxnType: models.TxnTypeInvestment, AssetClass: "Sukuk"},
		"fd-2":    {TxnType: models.TxnTypeProfitReceived, AssetClass: "Fixed Deposit"},
	}
	forceOpening := map[string]bool{"open-1": true}

	opening, lines, totalDebit, totalCredit, closing := foldCashControlLines(
		legs, accounts, categories, sources, forceOpening, "2026-01-01", "")

	// The placement and the profit received before the period both sit in
	// the opening position.
	if opening != 1_005_000 {
		t.Errorf("opening = %.2f, want 1005000.00 — the placement and everything before the period", opening)
	}
	if len(lines) != 3 {
		t.Fatalf("got %d lines, want 3 — only the movements inside the period", len(lines))
	}
	if totalDebit != 12_000 || totalCredit != 650_000 {
		t.Errorf("totals in/out = %.2f/%.2f, want 12000.00/650000.00", totalDebit, totalCredit)
	}
	if closing != 367_000 {
		t.Errorf("closing = %.2f, want 367000.00 (1005000 − 400000 − 250000 + 12000)", closing)
	}
	// The running balance carries the opening position, rather than
	// restarting the period at nothing.
	if lines[0].Balance != 605_000 {
		t.Errorf("first line's balance = %.2f, want 605000.00", lines[0].Balance)
	}
	if got := lines[len(lines)-1].Balance; got != closing {
		t.Errorf("last line's balance = %.2f, want it to equal the closing balance %.2f", got, closing)
	}
	// Consolidating is the point: a movement on either account lands on the
	// one running balance, named by the account it actually hit.
	if lines[1].AccountCode != AccCashAbsaUSD {
		t.Errorf("second line hit %s, want the Absa account", lines[1].AccountCode)
	}
}

// The control account has to tie whatever order the opening receipts
// happen to fall in: a placement captured late carries a date of its own,
// and the drawdowns it funded can sit months earlier on the statement. The
// opening position stands on the whole receipt regardless, and every line
// runs on from it.
func TestCashControlAccountTiesWhenTheOpeningReceiptIsDatedLate(t *testing.T) {
	legs := []models.JournalEntry{
		controlLeg("2026-03-02", "FD", AccCashBOAKES, "fd-1", models.SideCredit, 300_000),
		controlLeg("2026-03-02", "SUK", AccCashBOAKES, "suk-1", models.SideCredit, 200_000),
		controlLeg("2026-09-09", "OPEN", AccCashBOAKES, "open-1", models.SideDebit, 1_000_000),
	}
	categories := map[string]string{"fd-1": "Investment", "suk-1": "Investment", "open-1": "Client Funds"}
	sources := map[string]cashMovementSource{
		"fd-1":  {TxnType: models.TxnTypeInvestment, AssetClass: "Fixed Deposit"},
		"suk-1": {TxnType: models.TxnTypeInvestment, AssetClass: "Sukuk"},
	}
	forceOpening := map[string]bool{"open-1": true}

	opening, lines, totalDebit, totalCredit, closing := foldCashControlLines(legs,
		map[string]models.LedgerAccount{}, categories, sources, forceOpening, "2026-01-01", "")

	if opening != 1_000_000 {
		t.Errorf("opening = %.2f, want 1000000.00 — the receipt in full, not net of the drawdowns listed", opening)
	}
	if len(lines) != 2 {
		t.Fatalf("got %d lines, want 2", len(lines))
	}
	if lines[0].Balance != 700_000 {
		t.Errorf("first drawdown leaves %.2f, want 700000.00 — it draws on the opening position", lines[0].Balance)
	}
	if closing != 500_000 {
		t.Errorf("closing = %.2f, want 500000.00", closing)
	}
	if tie := round2(opening + totalDebit - totalCredit); tie != closing {
		t.Errorf("opening + in − out = %.2f, want it to equal the closing balance %.2f — a control account that does not tie controls nothing",
			tie, closing)
	}
}

// A movement raised against no order has no class to name, so it reads as
// whatever the movement itself is rather than as a blank.
func TestCashControlAccountLabelsAnUnclassedMovementByWhatItIs(t *testing.T) {
	legs := []models.JournalEntry{
		controlLeg("2026-02-01", "FEE", AccCashBOAUSD, "fee-1", models.SideCredit, 300),
	}
	_, lines, _, _, _ := foldCashControlLines(legs,
		map[string]models.LedgerAccount{}, map[string]string{"fee-1": "Fees"},
		map[string]cashMovementSource{}, map[string]bool{}, "", "")

	if len(lines) != 1 {
		t.Fatalf("got %d lines, want 1", len(lines))
	}
	if lines[0].AssetClass != "Fees" {
		t.Errorf("asset class = %q, want \"Fees\" — a custody fee belongs to no asset class", lines[0].AssetClass)
	}
}

// A placement and the liquidation that reverses it are both an INVESTMENT
// in the ledger — only which side of cash they land on tells them apart, so
// that is what the verb is read from. Without this a statement would call
// the money leaving and the money coming back by the same name.
func TestCashMovementVerbTellsAPlacementFromItsLiquidation(t *testing.T) {
	placement := cashMovementSource{TxnType: models.TxnTypeInvestment, AssetClass: "Fixed Deposit"}
	if got := cashMovementVerb(placement, false); got != "Buy Fixed Deposit" {
		t.Errorf("money out on an investment = %q, want \"Buy Fixed Deposit\"", got)
	}
	if got := cashMovementVerb(placement, true); got != "Sell Fixed Deposit" {
		t.Errorf("money in on an investment = %q, want \"Sell Fixed Deposit\"", got)
	}

	// A custody fee is posted as a journal on purpose — see
	// settleCustodyFeeFromCash — so the account it clears is what names it.
	fee := cashMovementSource{TxnType: models.TxnTypeJournal, DebitAccount: AccCustodyFeePayable}
	if got := cashMovementVerb(fee, false); got != "Custody Fee" {
		t.Errorf("custody fee settlement = %q, want \"Custody Fee\"", got)
	}

	for _, check := range []struct {
		source cashMovementSource
		want   string
	}{
		{cashMovementSource{TxnType: models.TxnTypeProfitReceived}, "Profit"},
		{cashMovementSource{TxnType: models.TxnTypeReceipt}, "Contribution"},
		{cashMovementSource{TxnType: models.TxnTypeWithdrawal}, "Withdrawal"},
		{cashMovementSource{TxnType: models.TxnTypeJournal}, "Journal"},
	} {
		if got := cashMovementVerb(check.source, true); got != check.want {
			t.Errorf("%s reads as %q, want %q", check.source.TxnType, got, check.want)
		}
	}
}

// The description carries the instrument's own terms, the way a custodian's
// statement does, rather than repeating the ledger's narration.
func TestCashMovementDescriptionReadsLikeACustodianStatement(t *testing.T) {
	source := cashMovementSource{
		TxnType:      models.TxnTypeInvestment,
		AssetClass:   "Fixed Deposit",
		Counterparty: "Dubai Islamic Bank",
		PriceRate:    3.25,
		MaturityDate: "2026-02-10",
	}
	want := "Purchase: Fixed Deposit placed with Dubai Islamic Bank @ 3.2500% maturing on 2026-02-10"
	if got := cashMovementDescription(source, "ignored narration", false); got != want {
		t.Errorf("description = %q,\n          want %q", got, want)
	}

	// Nothing to describe beyond what was posted: the narration stands.
	plain := cashMovementSource{TxnType: models.TxnTypeJournal}
	if got := cashMovementDescription(plain, "Custody fee taken from BOA", false); got != "Custody fee taken from BOA" {
		t.Errorf("description = %q, want the posting's own narration", got)
	}
}

// What each class did to cash, heaviest drawdown first — the question a
// control account is usually opened to answer.
func TestCashControlAssetClassSummaryRanksHeaviestDrawdownFirst(t *testing.T) {
	lines := []CashControlLine{
		{AssetClass: "Fixed Deposit", Credit: 400_000},
		{AssetClass: "Sukuk", Credit: 250_000},
		{AssetClass: "Fixed Deposit", Debit: 12_000},
		{AssetClass: "", Credit: 300},
	}
	totals := summariseCashControlByAssetClass(lines)

	if len(totals) != 3 {
		t.Fatalf("got %d classes, want 3", len(totals))
	}
	if totals[0].AssetClass != "Fixed Deposit" {
		t.Errorf("heaviest drawdown = %q, want \"Fixed Deposit\"", totals[0].AssetClass)
	}
	if totals[0].Out != 400_000 || totals[0].In != 12_000 || totals[0].Net != -388_000 {
		t.Errorf("fixed deposit totals = in %.2f / out %.2f / net %.2f, want 12000.00/400000.00/-388000.00",
			totals[0].In, totals[0].Out, totals[0].Net)
	}
	if totals[0].Postings != 2 {
		t.Errorf("fixed deposit postings = %d, want 2", totals[0].Postings)
	}
	// A movement with no class of its own is still accounted for, rather
	// than dropped out of the summary the figures are read from.
	if totals[2].AssetClass != "Unclassified" || totals[2].Out != 300 {
		t.Errorf("unclassed line = %q out %.2f, want \"Unclassified\" out 300.00",
			totals[2].AssetClass, totals[2].Out)
	}
}

// A credit of custody cash is what actually bought a placement, so the
// class summary counts the orders its credits paid for — once each, however
// many postings a settlement took, and never counting the debit that comes
// back on liquidation as a second placement.
func TestCashControlCountsTheOrdersEachClassPlaced(t *testing.T) {
	lines := []CashControlLine{
		{AssetClass: "Fixed Deposit", OrderID: "o1", OrderNumber: "ODR000012", Credit: 42_000},
		// The same order settled in two tranches: one placement, not two.
		{AssetClass: "Fixed Deposit", OrderID: "o1", OrderNumber: "ODR000012", Credit: 8_000},
		{AssetClass: "Fixed Deposit", OrderID: "o2", OrderNumber: "ODR000021", Credit: 34_833},
		// Money coming back on the same order — not a placement into the class.
		{AssetClass: "Fixed Deposit", OrderID: "o1", OrderNumber: "ODR000012", Debit: 1_200},
		{AssetClass: "Sukuk", OrderID: "o3", OrderNumber: "ODR000022", Credit: 135_767},
		// A custody fee buys nothing, so it places no order.
		{AssetClass: "Fees", Credit: 24.66},
	}
	totals := summariseCashControlByAssetClass(lines)

	byClass := map[string]CashControlAssetClassTotal{}
	for _, total := range totals {
		byClass[total.AssetClass] = total
	}
	if got := byClass["Fixed Deposit"].OrdersPlaced; got != 2 {
		t.Errorf("fixed deposit placed %d orders, want 2 — two orders over four postings", got)
	}
	if got := byClass["Fixed Deposit"].Postings; got != 4 {
		t.Errorf("fixed deposit postings = %d, want 4 — orders placed is not a posting count", got)
	}
	if got := byClass["Sukuk"].OrdersPlaced; got != 1 {
		t.Errorf("sukuk placed %d orders, want 1", got)
	}
	if got := byClass["Fees"].OrdersPlaced; got != 0 {
		t.Errorf("a custody fee placed %d orders, want 0 — it bought nothing", got)
	}
}

// Cash is only ever one half of an entry, so every debit and credit names
// the account on the other side of it: the same figure leaving custody is a
// placement against Wakala Fixed Deposits and a client taking their money
// back against Client Trust Funds, and nothing but the contra account tells
// the two apart.
func TestCashControlLinesNameTheAccountOnTheOtherSide(t *testing.T) {
	legs := []models.JournalEntry{
		controlLeg("2026-02-10", "FD1", AccCashBOAUSD, "fd-1", models.SideCredit, 400_000),
		controlLeg("2026-02-20", "WD1", AccCashBOAUSD, "wd-1", models.SideCredit, 50_000),
		controlLeg("2026-03-01", "PR1", AccCashBOAUSD, "pr-1", models.SideDebit, 12_000),
		// Both legs of a transfer between two custody accounts: the control
		// account controls both, so both are movements on it.
		controlLeg("2026-03-05", "TR1", AccCashBOAUSD, "tr-1", models.SideCredit, 100_000),
		controlLeg("2026-03-05", "TR1", AccCashAbsaUSD, "tr-1", models.SideDebit, 100_000),
		// The transaction behind this one is gone, so there is no other half
		// left to name — the posting still stands.
		controlLeg("2026-03-09", "ORPH", AccCashBOAUSD, "gone-1", models.SideCredit, 75),
	}
	accounts := map[string]models.LedgerAccount{
		AccCashBOAUSD:            {Code: AccCashBOAUSD, Name: "BOA Custody Account — USD"},
		AccCashAbsaUSD:           {Code: AccCashAbsaUSD, Name: "Absa Custody Account — USD"},
		AccFixedDeposits:         {Code: AccFixedDeposits, Name: "Wakala Fixed Deposits — Absa"},
		AccClientTrustFundsGroup: {Code: AccClientTrustFundsGroup, Name: "Client Trust Funds"},
		AccAccruedIncome:         {Code: AccAccruedIncome, Name: "Accrued Income"},
	}
	sources := map[string]cashMovementSource{
		"fd-1": {TxnType: models.TxnTypeInvestment, AssetClass: "Fixed Deposit",
			OrderID: "o-fd-1", OrderNumber: "ODR000012",
			DebitAccount: AccFixedDeposits, CreditAccount: AccCashBOAUSD},
		"wd-1": {TxnType: models.TxnTypeWithdrawal,
			DebitAccount: AccClientTrustFundsGroup, CreditAccount: AccCashBOAUSD},
		"pr-1": {TxnType: models.TxnTypeProfitReceived,
			DebitAccount: AccCashBOAUSD, CreditAccount: AccAccruedIncome},
		"tr-1": {TxnType: models.TxnTypeTransfer,
			DebitAccount: AccCashAbsaUSD, CreditAccount: AccCashBOAUSD},
	}

	_, lines, _, _, _ := foldCashControlLines(legs, accounts,
		map[string]string{}, sources, map[string]bool{}, "", "")

	if len(lines) != 6 {
		t.Fatalf("got %d lines, want 6 — every debit and credit on the accounts controlled", len(lines))
	}
	for index, want := range []struct {
		code string
		name string
	}{
		{AccFixedDeposits, "Wakala Fixed Deposits — Absa"},
		{AccClientTrustFundsGroup, "Client Trust Funds"},
		{AccAccruedIncome, "Accrued Income"},
		{AccCashAbsaUSD, "Absa Custody Account — USD"},
		{AccCashBOAUSD, "BOA Custody Account — USD"},
		{"", ""},
	} {
		if lines[index].ContraAccountCode != want.code {
			t.Errorf("line %d (%s) contra = %q, want %q", index, lines[index].EntryNo,
				lines[index].ContraAccountCode, want.code)
		}
		if lines[index].ContraAccountName != want.name {
			t.Errorf("line %d (%s) contra name = %q, want %q", index, lines[index].EntryNo,
				lines[index].ContraAccountName, want.name)
		}
	}

	// A placement and a withdrawal are the same money leaving the same
	// account: only the contra separates them, which is the whole reason it
	// is on the line.
	if lines[0].Credit != 400_000 || lines[1].Credit != 50_000 {
		t.Errorf("both movements should be credits of cash, got %.2f and %.2f",
			lines[0].Credit, lines[1].Credit)
	}
	if lines[0].ContraAccountCode == lines[1].ContraAccountCode {
		t.Error("a placement and a withdrawal both read against the same account — the contra tells them apart")
	}

	// The credit that bought the placement names the order it bought, so
	// the credit column reads as the orders placed into each class rather
	// than as bare figures. The withdrawal beside it bought nothing and
	// names no order.
	if lines[0].OrderNumber != "ODR000012" || lines[0].OrderID != "o-fd-1" {
		t.Errorf("the placement credit names order %q/%q, want ODR000012/o-fd-1",
			lines[0].OrderNumber, lines[0].OrderID)
	}
	if lines[1].OrderNumber != "" {
		t.Errorf("the withdrawal names order %q, want none — it bought nothing", lines[1].OrderNumber)
	}
}

// The opening balance has to be accountable: the postings listed for it
// must add up to exactly the figure stated, or the one number on the
// statement a reader cannot check is also the one most likely to be wrong.
func TestCashControlOpeningBalanceIsMadeOfItsOwnPostings(t *testing.T) {
	legs := []models.JournalEntry{
		// Before the window — these are the opening position.
		controlLeg("2025-06-01", "OPEN", AccCashBOAUSD, "open-1", models.SideDebit, 1_000_000),
		controlLeg("2025-11-30", "PRIOR", AccCashBOAUSD, "prior-1", models.SideDebit, 5_000),
		controlLeg("2025-12-02", "FEE0", AccCashBOAUSD, "fee-0", models.SideCredit, 300),
		// Inside the window — these are movements, not opening.
		controlLeg("2026-02-10", "FD1", AccCashBOAUSD, "fd-1", models.SideCredit, 400_000),
	}
	accounts := map[string]models.LedgerAccount{
		AccCashBOAUSD: {Code: AccCashBOAUSD, Name: "BOA Custody Account — USD"},
	}

	fold := foldCashControl(legs, accounts, map[string]string{},
		map[string]cashMovementSource{}, map[string]bool{}, "2026-01-01", "")

	if len(fold.OpeningLines) != 3 {
		t.Fatalf("got %d opening postings, want 3 — everything before the window opens it",
			len(fold.OpeningLines))
	}
	if len(fold.Lines) != 1 {
		t.Errorf("got %d movements, want 1 — an opening posting is not a movement in the period",
			len(fold.Lines))
	}

	// The listed postings must come to the stated figure.
	var sum float64
	for _, line := range fold.OpeningLines {
		sum = round2(sum + line.Debit - line.Credit)
	}
	if sum != fold.Opening {
		t.Errorf("the opening postings add to %.2f but the opening balance reads %.2f", sum, fold.Opening)
	}
	if fold.Opening != 1_004_700 {
		t.Errorf("opening = %.2f, want 1004700.00 (1,000,000 + 5,000 − 300)", fold.Opening)
	}

	// The last opening posting's running balance is the opening balance
	// itself, so the column a reader follows lands exactly on the figure.
	if last := fold.OpeningLines[len(fold.OpeningLines)-1].Balance; last != fold.Opening {
		t.Errorf("the last opening posting leaves %.2f, want it to land on the opening balance %.2f",
			last, fold.Opening)
	}

	// And every one of them must be followable to its own transaction.
	for _, line := range fold.OpeningLines {
		if line.TransactionID == "" {
			t.Errorf("opening posting %s carries no transaction to follow it to", line.EntryNo)
		}
	}
}
