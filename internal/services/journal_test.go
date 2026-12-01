package services

import (
	"strings"
	"testing"

	"fundmanagementbackend/internal/models"
)

// testChart is the slice of the chart the journal rules are checked against.
func testChart() map[string]models.LedgerAccount {
	account := func(code, accountType, level, parent string) models.LedgerAccount {
		return models.LedgerAccount{Code: code, Type: accountType, Level: level, ParentCode: parent, IsActive: true}
	}
	chart := map[string]models.LedgerAccount{
		"1100": account("1100", models.AccountAsset, models.AccountLevelGroup, "1000"),
		"1110": account("1110", models.AccountAsset, models.AccountLevelAccount, "1100"),
		"1140": account("1140", models.AccountAsset, models.AccountLevelAccount, "1100"),
		"1220": account("1220", models.AccountAsset, models.AccountLevelAccount, "1200"),
		"1310": account("1310", models.AccountAsset, models.AccountLevelAccount, "1300"),
		"2110": account("2110", models.AccountLiability, models.AccountLevelAccount, "2100"),
		"2320": account("2320", models.AccountLiability, models.AccountLevelAccount, "2300"),
		"3130": account("3130", models.AccountEquity, models.AccountLevelAccount, "3100"),
		"4110": account("4110", models.AccountIncome, models.AccountLevelAccount, "4100"),
		"5110": account("5110", models.AccountExpense, models.AccountLevelAccount, "5100"),
		"5230": account("5230", models.AccountExpense, models.AccountLevelAccount, "5200"),
	}
	retired := account("1999", models.AccountAsset, models.AccountLevelAccount, "1900")
	retired.IsActive = false
	chart["1999"] = retired
	return chart
}

func TestBuildJournalLinesBalancedJournal(t *testing.T) {
	lines, err := buildJournalLines([]JournalLineInput{
		{Account: "1220", Debit: 1000},
		{Account: "1140", Credit: 1000, Category: models.LineInvestment},
	}, 1, lineDefaults{ClientID: "client-1", PortfolioID: "portfolio-1", CustodianID: "absa"}, testChart())
	if err != nil {
		t.Fatalf("balanced journal refused: %v", err)
	}
	if len(lines) != 2 {
		t.Fatalf("lines = %d, want 2", len(lines))
	}
	for _, line := range lines {
		if line.ClientID != "client-1" || line.PortfolioID != "portfolio-1" || line.CustodianID != "absa" {
			t.Errorf("line on %s did not take the journal's dimensions: %+v", line.Account, line)
		}
	}
	if lines[1].Category != models.LineInvestment || lines[1].BaseCredit != 1000 {
		t.Errorf("cash line = %+v", lines[1])
	}
}

func TestBuildJournalLinesRefusals(t *testing.T) {
	cases := []struct {
		name  string
		lines []JournalLineInput
		want  string
	}{
		{"unbalanced", []JournalLineInput{{Account: "1220", Debit: 100}, {Account: "1140", Credit: 90}}, "does not balance"},
		{"negative", []JournalLineInput{{Account: "1220", Debit: -100}, {Account: "1140", Credit: -100}}, "negative"},
		{"both sides", []JournalLineInput{{Account: "1220", Debit: 100, Credit: 100}, {Account: "1140", Credit: 0}}, "not both"},
		{"heading", []JournalLineInput{{Account: "1100", Debit: 100}, {Account: "1140", Credit: 100}}, "heading"},
		{"unknown account", []JournalLineInput{{Account: "9999", Debit: 100}, {Account: "1140", Credit: 100}}, "not set up"},
		{"inactive account", []JournalLineInput{{Account: "1999", Debit: 100}, {Account: "1140", Credit: 100}}, "not set up"},
		{"one line", []JournalLineInput{{Account: "1220", Debit: 100}, {Account: "1140"}}, "at least two lines"},
		{"no account", []JournalLineInput{{Debit: 100}, {Account: "1140", Credit: 100}}, "choose the account"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := buildJournalLines(c.lines, 1, lineDefaults{}, testChart())
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("error = %v, want one mentioning %q", err, c.want)
			}
		})
	}
}

// Three shilling lines that balance to the cent can be a cent apart once each
// is restated in dollars; the cent goes on the largest line on the short side.
func TestBuildJournalLinesAbsorbsBaseRounding(t *testing.T) {
	rate := 1.0 / 129.0
	lines, err := buildJournalLines([]JournalLineInput{
		{Account: "1220", Debit: 100.01},
		{Account: "1220", Debit: 100.01},
		{Account: "1110", Credit: 200.02},
	}, rate, lineDefaults{}, testChart())
	if err != nil {
		t.Fatalf("refused: %v", err)
	}
	debit, credit := baseTotals(lines)
	if debit != credit {
		t.Fatalf("base debits %.2f ≠ base credits %.2f", debit, credit)
	}
}

// A reversal carries the base figures of the entry it backs out exactly,
// rather than restating them at a rate that may round differently.
func TestBuildJournalLinesExactBase(t *testing.T) {
	lines, err := buildJournalLines([]JournalLineInput{
		{Account: "1140", Debit: 129000, baseDebit: 1000.37, exactBase: true},
		{Account: "1220", Credit: 129000, baseCredit: 1000.37, exactBase: true},
	}, 1.0/129.0, lineDefaults{}, testChart())
	if err != nil {
		t.Fatalf("refused: %v", err)
	}
	if lines[0].BaseDebit != 1000.37 || lines[1].BaseCredit != 1000.37 {
		t.Fatalf("base figures not carried: %+v", lines)
	}
}

func TestAllocationLinesCarryNetProfitToClientTrust(t *testing.T) {
	// A month's accrual without the client-share leg: gross 1,000 earned,
	// custody 10 and SIBK share 198 charged. What is left, 792, is the
	// client's.
	lines := []models.JournalLine{
		{Account: "1310", Debit: 1000, BaseDebit: 1000},
		{Account: "4110", Credit: 1000, BaseCredit: 1000},
		{Account: "5230", Debit: 10, BaseDebit: 10},
		{Account: "2320", Credit: 10, BaseCredit: 10},
		{Account: "5110", Debit: 198, BaseDebit: 198},
		{Account: "2320", Credit: 198, BaseCredit: 198},
	}
	allocation := allocationLines(lines, testChart(), "client-1", "portfolio-1", "2110")
	if len(allocation) != 2 {
		t.Fatalf("allocation lines = %d, want 2", len(allocation))
	}
	if allocation[0].Account != AccProfitAllocatedToClients || allocation[0].Debit != 792 {
		t.Errorf("first allocation line = %+v, want Dr 3130 792", allocation[0])
	}
	if allocation[1].Account != "2110" || allocation[1].Credit != 792 || allocation[1].ClientID != "client-1" {
		t.Errorf("second allocation line = %+v, want Cr 2110 792 for the client", allocation[1])
	}
	for _, line := range allocation {
		if line.Category != models.LineAlloc {
			t.Errorf("allocation line not marked alloc: %+v", line)
		}
	}
}

func TestAllocationLinesLossComesOutOfClientTrust(t *testing.T) {
	lines := []models.JournalLine{
		{Account: "5230", Debit: 40, BaseDebit: 40},
		{Account: "1140", Credit: 40, BaseCredit: 40},
	}
	allocation := allocationLines(lines, testChart(), "client-1", "", "2110")
	if len(allocation) != 2 || allocation[0].Account != "2110" || allocation[0].Debit != 40 ||
		allocation[1].Account != AccProfitAllocatedToClients || allocation[1].Credit != 40 {
		t.Fatalf("loss allocation = %+v, want Dr 2110 40 / Cr 3130 40", allocation)
	}
}

func TestAllocationLinesNothingForBalanceSheetJournal(t *testing.T) {
	lines := []models.JournalLine{
		{Account: "1220", Debit: 500, BaseDebit: 500},
		{Account: "1140", Credit: 500, BaseCredit: 500},
	}
	if allocation := allocationLines(lines, testChart(), "client-1", "", "2110"); allocation != nil {
		t.Fatalf("a placement touches no income or expense, got %+v", allocation)
	}
}

func TestFillJournalHeader(t *testing.T) {
	header := &models.Transaction{}
	fillJournalHeader(header, []models.JournalLine{
		{Account: "1310", Debit: 1000, BaseDebit: 1000},
		{Account: "4110", Credit: 1000, BaseCredit: 1000},
		{Account: "5230", Debit: 10, BaseDebit: 10},
		{Account: "2320", Credit: 10, BaseCredit: 10},
	})
	if header.DebitAccount != "1310" || header.CreditAccount != "4110" ||
		header.Amount != 1010 || header.BaseAmount != 1010 {
		t.Fatalf("header = Dr %s Cr %s %.2f / %.2f", header.DebitAccount, header.CreditAccount,
			header.Amount, header.BaseAmount)
	}
}

func TestLegacyLineCategory(t *testing.T) {
	chart := testChart()
	cases := []struct {
		name    string
		journal models.Transaction
		want    string
	}{
		{"receipt", models.Transaction{TxnType: models.TxnTypeReceipt}, models.LineReceipt},
		{"opening receipt", models.Transaction{TxnType: models.TxnTypeReceipt,
			Narration: openingBalanceNarrationPrefix + "Rayan Portfolio on Absa Custody"}, models.LineOpening},
		{"placement", models.Transaction{TxnType: models.TxnTypeInvestment, DebitAccount: "1220", CreditAccount: "1140"}, models.LineInvestment},
		{"principal released", models.Transaction{TxnType: models.TxnTypeInvestment, DebitAccount: "1140", CreditAccount: "1220"}, models.LineProceeds},
		{"profit received", models.Transaction{TxnType: models.TxnTypeProfitReceived}, models.LineProceeds},
		{"fee", models.Transaction{TxnType: models.TxnTypeFee}, models.LineFee},
		{"withdrawal", models.Transaction{TxnType: models.TxnTypeWithdrawal}, models.LineWithdrawal},
		{"transfer", models.Transaction{TxnType: models.TxnTypeTransfer}, models.LineTransfer},
		{"opening balance", models.Transaction{TxnType: models.TxnTypeOpeningBalance}, models.LineOpening},
		{"client share leg", models.Transaction{TxnType: models.TxnTypeJournal, DebitAccount: "4110", CreditAccount: "2110"}, models.LineAlloc},
		{"other journal", models.Transaction{TxnType: models.TxnTypeJournal, DebitAccount: "5230", CreditAccount: "2320"}, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := legacyLineCategory(&c.journal, chart); got != c.want {
				t.Fatalf("category = %q, want %q", got, c.want)
			}
		})
	}
}
