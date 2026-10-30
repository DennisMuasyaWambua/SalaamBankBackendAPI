package services

import (
	"math"
	"os"
	"testing"
	"time"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// Runs the curated P&L and Balance Sheet against a real database and checks
// the internal identities the curation is supposed to hold, whatever the
// data actually posted happens to be. Every other test in this file is a
// pure fixture, so this one only runs when it is pointed at a database:
//
//	SMOKE_DSN="host=... dbname=... sslmode=disable" go test ./internal/services/ -run DB
//
// It only ever reads.
func TestAccountingReportsAgainstDB(t *testing.T) {
	dsn := os.Getenv("SMOKE_DSN")
	if dsn == "" {
		t.Skip("SMOKE_DSN not set")
	}

	database, err := gorm.Open(postgres.Open(dsn), &gorm.Config{
		Logger: logger.Default.LogMode(logger.Silent),
	})
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	DB = database

	from := time.Now().AddDate(-1, 0, 0).Format(dateLayout)
	to := time.Now().Format(dateLayout)

	pl, err := BuildProfitAndLoss(from, to)
	if err != nil {
		t.Fatalf("profit and loss: %v", err)
	}
	t.Logf("income=%.2f deductions=%.2f net=%.2f direct=%.2f profit to clients=%.2f, %d client shares",
		pl.TotalIncome, pl.TotalDeductions, pl.NetIncomeAttributableToClients,
		pl.TotalDirectExpenses, pl.ProfitToClients, len(pl.ClientShares))
	for _, share := range pl.ClientShares {
		t.Logf("  of which %s (%s): %.2f", share.ClientName, share.ClientID, share.Amount)
	}

	if got := round2(pl.TotalIncome - pl.TotalDeductions); got != pl.NetIncomeAttributableToClients {
		t.Errorf("net income attributable to clients = %.2f, want total income less deductions = %.2f",
			pl.NetIncomeAttributableToClients, got)
	}
	if got := round2(pl.NetIncomeAttributableToClients - pl.TotalDirectExpenses); got != pl.ProfitToClients {
		t.Errorf("profit to clients = %.2f, want net income less direct expenses = %.2f", pl.ProfitToClients, got)
	}

	sheet, err := BuildBalanceSheet(to)
	if err != nil {
		t.Fatalf("balance sheet: %v", err)
	}
	t.Logf("assets=%.2f liabilities=%.2f net assets (AUM)=%.2f client funds=%.2f ledger=%.2f balanced=%v difference=%.2f",
		sheet.TotalAssets, sheet.TotalLiabilities, sheet.NetAssetsAUM, sheet.ClientFunds,
		sheet.ClientFundsLedger, sheet.Balanced, sheet.Difference)

	if got := round2(sheet.TotalAssets - sheet.TotalLiabilities); got != sheet.NetAssetsAUM {
		t.Errorf("net assets (AUM) = %.2f, want total assets less total liabilities = %.2f", sheet.NetAssetsAUM, got)
	}
	// The real double-entry identity: assets = liabilities + client money +
	// other equity. A break here means the asset/liability sweep missed an
	// account, not a data problem — every other figure above can legitimately
	// disagree with reality, but this one cannot.
	if diff := math.Abs(sheet.NetAssetsAUM - (sheet.ClientFundsLedger + sheet.TotalOtherEquity)); diff >= reconciliationTolerance {
		t.Errorf("balance sheet identity broken: net assets (AUM) %.2f != client funds ledger %.2f + other equity %.2f (off by %.2f)",
			sheet.NetAssetsAUM, sheet.ClientFundsLedger, sheet.TotalOtherEquity, diff)
	}
	if got := round2(sheet.ClientFundsLedger - sheet.ClientFunds); got != sheet.Difference {
		t.Errorf("difference = %.2f, want client funds ledger less client funds = %.2f", sheet.Difference, got)
	}
}
