package services

import (
	"encoding/json"
	"os"
	"testing"

	"fundmanagementbackend/internal/models"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// Runs the period statements against a real database, so the SQL itself is
// exercised and the drill-down is checked against the trial balance it has to
// agree with. Every other test in this package is a pure fixture, so this one
// only runs when it is pointed at a database:
//
//	SMOKE_DSN="host=... dbname=... sslmode=disable" go test ./internal/services/ -run DB
//
// It only ever reads.
func TestPeriodStatementsAgainstDB(t *testing.T) {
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

	show := func(name string, value any, err error) {
		if err != nil {
			t.Errorf("%s: %v", name, err)
			return
		}
		encoded, _ := json.Marshal(value)
		if len(encoded) > 1400 {
			encoded = append(encoded[:1400], []byte("…")...)
		}
		t.Logf("%s => %s", name, encoded)
	}

	comparison, err := BuildPeriodComparison("2025-01-01", "2026-12-31", "quarterly")
	show("comparison", comparison, err)

	firm, err := BuildFirmStatement("2025-01-01", "2026-12-31", "quarterly")
	if err != nil {
		t.Fatalf("firm statement: %v", err)
	}
	show("firm statement", firm, nil)

	client, err := BuildClientPeriodStatement("", "", "2025-01-01", "2026-12-31", "quarterly")
	if err != nil {
		t.Fatalf("client statement: %v", err)
	}
	for _, row := range client.Rows {
		if row.ProfitEarned == 0 && len(row.AssetClasses) == 0 {
			continue
		}
		t.Logf("%s: opening=%.2f earned=%.2f withdrawals=%.2f closing=%.2f",
			row.Label, row.Opening, row.ProfitEarned, row.Withdrawals, row.Closing)
		for _, class := range row.AssetClasses {
			t.Logf("    %-18s placements=%d gross=%.2f expenses=%.2f sibk=%.2f client=%.2f",
				class.AssetClass, class.Placements, class.GrossProfit,
				class.Expenses, class.FirmShare, class.ClientShare)
		}
	}
	t.Logf("client span: earned=%.2f closing=%.2f classes=%d",
		client.ProfitEarned, client.Closing, len(client.AssetClasses))
	if client.ProfitEarned == 0 {
		t.Error("the whole book earned nothing: profit is not reaching the statement")
	}
	for _, class := range firm.AssetClasses {
		t.Logf("SIBK %-18s gross=%.2f sibk=%.2f client=%.2f",
			class.AssetClass, class.GrossProfit, class.FirmShare, class.ClientShare)
		if class.ClientShare < 0 {
			t.Errorf("SIBK statement reports a negative client share for %s", class.AssetClass)
		}
	}

	if client != nil && len(client.Assets) > 0 {
		asset := client.Assets[0]
		t.Logf("top placement: %s %s gross=%.2f expenses=%.2f firm=%.2f client=%.2f",
			asset.OrderNumber, asset.ClientName,
			asset.GrossProfit, asset.Expenses, asset.FirmShare, asset.ClientShare)

		drill, err := BuildDrilldown(DrilldownFilters{
			OrderID: asset.OrderID, From: "2025-01-01", To: "2026-12-31",
		})
		show("drilldown on that placement", drill, err)
	}

	// The balance breakdown is the same arithmetic the statement's own
	// Opening settles on, read for its own sake — so the two can never
	// disagree, which is exactly what let the client-statement drill-down
	// bug through: the generic ledger drill-down had no way to reconstruct
	// this figure at all.
	breakdown, err := BuildClientBalanceBreakdown("", "", "2024-12-31")
	if err != nil {
		t.Fatalf("balance breakdown: %v", err)
	}
	if diff := breakdown.Movement - client.Opening; diff > 0.01 || diff < -0.01 {
		t.Errorf("balance breakdown settles at %.2f, statement opening says %.2f",
			breakdown.Movement, client.Opening)
	}
	show("balance breakdown", breakdown, nil)

	// A drill-down's own total has to come to the figure it was opened from.
	// Net cannot say so on a payable — debits less credits states the
	// negative of what the firm is owed — which is why Movement is signed
	// the way the account reads.
	firmBalance, err := BuildDrilldown(DrilldownFilters{Account: AccFeePayableSIBK, To: "2026-12-31"})
	if err != nil {
		t.Fatalf("firm balance drilldown: %v", err)
	}
	if diff := firmBalance.Movement - firm.Closing; diff > 0.01 || diff < -0.01 {
		t.Errorf("drilldown on %s moves %.2f, the firm statement closes on %.2f",
			AccFeePayableSIBK, firmBalance.Movement, firm.Closing)
	}

	firmEarned, err := BuildDrilldown(DrilldownFilters{
		Account: AccFeePayableSIBK, Side: models.SideCredit, From: "2025-01-01", To: "2026-12-31",
	})
	if err != nil {
		t.Fatalf("firm earned drilldown: %v", err)
	}
	if diff := firmEarned.Movement - firm.TotalEarned; diff > 0.01 || diff < -0.01 {
		t.Errorf("drilldown credits %.2f to the firm, the firm statement earned %.2f",
			firmEarned.Movement, firm.TotalEarned)
	}

	trial, err := BuildTrialBalance("", "2026-12-31")
	if err != nil {
		t.Fatalf("trial balance: %v", err)
	}
	for _, row := range trial.Rows {
		drill, err := BuildDrilldown(DrilldownFilters{Account: row.Code, To: "2026-12-31"})
		if err != nil {
			t.Errorf("drilldown %s: %v", row.Code, err)
			continue
		}
		// What the drill-down lists has to net to the row it was opened from,
		// or the figure and its explanation disagree.
		want := row.Debit - row.Credit
		if diff := drill.Net - want; diff > 0.01 || diff < -0.01 {
			t.Errorf("account %s (%s): drilldown nets %.2f, trial balance says %.2f",
				row.Code, row.Name, drill.Net, want)
		}
	}
	t.Logf("drill-down ties to all %d trial balance rows", len(trial.Rows))
}
