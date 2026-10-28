package services

import (
	"os"
	"testing"

	"fundmanagementbackend/internal/models"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// A rollover must stay visible in the investment universe: the matured leg
// moves to RolledOverPlacements rather than vanishing, each side of the
// chain names the other by order number, and the book-wide total counts
// the open successor once — never both, never neither.
//
//	ROLLOVER_DSN="host=... dbname=... sslmode=disable" go test ./internal/services/ -run AssetClassPlacementsShowRolloversDB
func TestAssetClassPlacementsShowRolloversDB(t *testing.T) {
	dsn := os.Getenv("ROLLOVER_DSN")
	if dsn == "" {
		t.Skip("ROLLOVER_DSN not set")
	}
	database, err := gorm.Open(postgres.Open(dsn), &gorm.Config{
		Logger: logger.Default.LogMode(logger.Silent),
	})
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	DB = database

	const orderID = "9ec28635-7a0c-47f6-8698-ba3937a42c7e" // ODR000006
	maker := &models.User{ID: 6}

	var before models.Order
	if err := DB.Where("id = ?", orderID).First(&before).Error; err != nil {
		t.Fatalf("load fixture order: %v", err)
	}
	if before.Status != OrderApproved {
		t.Fatalf("fixture order is %q, want %q — pick a different fixture", before.Status, OrderApproved)
	}
	var portfolioBefore models.Portfolio
	DB.Where("id = ?", before.PortfolioID).First(&portfolioBefore)

	// Same accommodation the ReverseRollover round-trip test makes: the
	// fixture portfolio's own custodian has no custody cash account in
	// this database, so point it at BOA for the test only.
	DB.Model(&models.Portfolio{}).Where("id = ?", before.PortfolioID).
		Update("custodian", "BOA Custody Account")

	successor, err := RolloverOrder(maker, orderID, RolloverInput{
		InstrumentID:  before.InstrumentID,
		Amount:        before.Amount,
		Currency:      before.Currency,
		PriceRate:     before.PriceRate,
		PlacementDate: "2026-10-28",
		MaturityDate:  "2026-11-28",
		Counterparty:  before.Counterparty,
		Rationale:     "AssetClassPlacements rollover-visibility test",
	})
	if err != nil {
		t.Fatalf("rollover: %v", err)
	}
	t.Logf("rolled %s over into %s", before.OrderNumber, successor.OrderNumber)

	defer func() {
		DB.Exec("DELETE FROM journal_entries WHERE transaction_id IN (SELECT id FROM transactions WHERE order_id = ?)", orderID)
		DB.Exec("DELETE FROM transactions WHERE order_id = ?", orderID)
		// The successor's own approval request references it with a FOREIGN
		// KEY that has no ON DELETE action, so it has to go first — see
		// DeleteOrder, which clears the same row before deleting an order.
		DB.Exec("DELETE FROM approval_requests WHERE module = ? AND reference_id = ?", ModuleOrder, successor.ID)
		DB.Exec("DELETE FROM orders WHERE id = ?", successor.ID)
		DB.Model(&models.Order{}).Where("id = ?", orderID).Updates(map[string]any{
			"status": before.Status, "profit_received_to_date": before.ProfitReceivedToDate,
		})
		DB.Model(&models.Portfolio{}).Where("id = ?", before.PortfolioID).Updates(map[string]any{
			"placement_amount": portfolioBefore.PlacementAmount,
			"custodian":        portfolioBefore.Custodian,
		})
	}()

	summary, err := AssetClassPlacements(before.AssetClass)
	if err != nil {
		t.Fatalf("AssetClassPlacements: %v", err)
	}

	var openRow, matureRow *AssetClassPlacement
	for i := range summary.Placements {
		if summary.Placements[i].OrderID == successor.ID {
			openRow = &summary.Placements[i]
		}
		// The matured leg must not also appear among the open placements —
		// that would double it into TotalKES.
		if summary.Placements[i].OrderID == orderID {
			t.Errorf("matured leg %s appears in Placements, not just RolledOverPlacements", before.OrderNumber)
		}
	}
	for i := range summary.RolledOverPlacements {
		if summary.RolledOverPlacements[i].OrderID == orderID {
			matureRow = &summary.RolledOverPlacements[i]
		}
	}

	if openRow == nil {
		t.Fatalf("successor %s is not in Placements at all", successor.OrderNumber)
	}
	if matureRow == nil {
		t.Fatalf("matured leg %s is not in RolledOverPlacements at all", before.OrderNumber)
	}

	t.Logf("open:    %s rollover_of=%q rolled_into=%q", openRow.OrderNumber,
		openRow.RolloverOfOrderNumber, openRow.RolledIntoOrderNumber)
	t.Logf("matured: %s rollover_of=%q rolled_into=%q", matureRow.OrderNumber,
		matureRow.RolloverOfOrderNumber, matureRow.RolledIntoOrderNumber)

	if openRow.RolloverOfOrderNumber != before.OrderNumber {
		t.Errorf("successor's RolloverOfOrderNumber = %q, want %q",
			openRow.RolloverOfOrderNumber, before.OrderNumber)
	}
	if matureRow.RolledIntoOrderNumber != successor.OrderNumber {
		t.Errorf("matured leg's RolledIntoOrderNumber = %q, want %q",
			matureRow.RolledIntoOrderNumber, successor.OrderNumber)
	}
	if matureRow.Status != OrderRolledOver {
		t.Errorf("matured leg status = %q, want %q", matureRow.Status, OrderRolledOver)
	}
	if openRow.Status != OrderApproved {
		t.Errorf("successor status = %q, want %q", openRow.Status, OrderApproved)
	}

	// TotalKES is built only from Placements — asserting the matured leg is
	// absent from Placements above already guarantees this, but the sum is
	// checked directly too, as the control that actually matters.
	var sum float64
	for _, row := range summary.Placements {
		sum += row.AmountKES
	}
	if round2(sum) != summary.TotalKES {
		t.Errorf("TotalKES = %.2f, but Placements sums to %.2f", summary.TotalKES, round2(sum))
	}
}
