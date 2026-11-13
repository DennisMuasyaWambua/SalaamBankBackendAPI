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
