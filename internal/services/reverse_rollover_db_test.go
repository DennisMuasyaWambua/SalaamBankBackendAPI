package services

import (
	"context"
	"errors"
	"os"
	"testing"

	"fundmanagementbackend/internal/models"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// Runs a real rollover and then undoes it, against a real database, and
// checks the book lands back exactly where it started: the matured leg
// Approved again, its profit_received_to_date and its portfolio's placement
// amount restored, the successor gone, and the ledger carrying a reversed
// original plus a contra for everything the rollover posted — never an
// edited or missing row.
//
//	ROLLOVER_DSN="host=... dbname=... sslmode=disable" go test ./internal/services/ -run ReverseRolloverRoundTripDB
func TestReverseRolloverRoundTripDB(t *testing.T) {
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

	const orderID = "9a34e844-7a75-4430-a99e-a354102ce6d7" // ODR000005
	maker := &models.User{ID: 6}
	checker := &models.User{ID: 5}
	ctx := context.Background()

	var before models.Order
	if err := DB.Where("id = ?", orderID).First(&before).Error; err != nil {
		t.Fatalf("load fixture order: %v", err)
	}
	if before.Status != OrderApproved {
		t.Fatalf("fixture order is %q, want %q — pick a different fixture", before.Status, OrderApproved)
	}
	var portfolioBefore models.Portfolio
	if err := DB.Where("id = ?", before.PortfolioID).First(&portfolioBefore).Error; err != nil {
		t.Fatalf("load fixture portfolio: %v", err)
	}
	t.Logf("before: status=%s profit_received_to_date=%.2f portfolio placement_amount=%.2f custodian=%q",
		before.Status, before.ProfitReceivedToDate, portfolioBefore.PlacementAmount, portfolioBefore.Custodian)

	// The fixture portfolio's own custodian carries no custody cash account
	// in this database's chart, so nothing would actually post and the
	// reversal path would never be exercised. Pointed at BOA for the
	// length of the test only — restored in the cleanup below — so the
	// rollover posts for real, the same as it would for a portfolio
	// genuinely held there.
	if err := DB.Model(&models.Portfolio{}).Where("id = ?", before.PortfolioID).
		Update("custodian", "BOA Custody Account").Error; err != nil {
		t.Fatalf("point fixture portfolio at BOA: %v", err)
	}

	successor, err := RolloverOrder(maker, orderID, RolloverInput{
		InstrumentID: before.InstrumentID,
		Amount:       before.Amount,
		Currency:     before.Currency,
		PriceRate:    before.PriceRate,
		// A full month after the matured leg's own placement date, so its
		// first monthly window has actually elapsed and there is real
		// profit for the rollover to post — otherwise the whole exercise
		// never touches the ledger and this test cannot prove the reversal
		// path at all.
		PlacementDate: "2026-11-23",
		MaturityDate:  "2026-12-23",
		Counterparty:  before.Counterparty,
		Rationale:     "ReverseRollover round-trip test",
	})
	if err != nil {
		t.Fatalf("rollover: %v", err)
	}
	t.Logf("rolled over into %s (%s)", successor.OrderNumber, successor.ID)

	var midway models.Order
	DB.Where("id = ?", orderID).First(&midway)
	var midwayTxns []models.Transaction
	DB.Where("order_id = ? AND status = ?", orderID, models.TxnPosted).Find(&midwayTxns)
	t.Logf("midway: status=%s profit_received_to_date=%.2f, %d posted transaction(s) on the matured leg",
		midway.Status, midway.ProfitReceivedToDate, len(midwayTxns))

	// However this test ends, nothing it created is left behind.
	defer func() {
		DB.Exec("DELETE FROM journal_entries WHERE transaction_id IN (SELECT id FROM transactions WHERE order_id = ?)", orderID)
		DB.Exec("DELETE FROM transactions WHERE order_id = ?", orderID)
		// Only needed if ReverseRollover itself failed before reaching its
		// own DeleteOrder call — on success the successor, and its approval
		// request, are already gone. The FK on approval_requests has no ON
		// DELETE action, so it has to go first regardless; see DeleteOrder.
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

	if err := ReverseRollover(ctx, checker, successor.ID); err != nil {
		t.Fatalf("reverse rollover: %v", err)
	}

	var after models.Order
	if err := DB.Where("id = ?", orderID).First(&after).Error; err != nil {
		t.Fatalf("reload matured leg: %v", err)
	}
	var portfolioAfter models.Portfolio
	DB.Where("id = ?", before.PortfolioID).First(&portfolioAfter)
	t.Logf("after: status=%s profit_received_to_date=%.2f portfolio placement_amount=%.2f",
		after.Status, after.ProfitReceivedToDate, portfolioAfter.PlacementAmount)

	if after.Status != OrderApproved {
		t.Errorf("status = %q, want Approved", after.Status)
	}
	if after.ProfitReceivedToDate != before.ProfitReceivedToDate {
		t.Errorf("profit_received_to_date = %.2f, want it back to %.2f",
			after.ProfitReceivedToDate, before.ProfitReceivedToDate)
	}
	if round2(portfolioAfter.PlacementAmount) != round2(portfolioBefore.PlacementAmount) {
		t.Errorf("portfolio placement_amount = %.2f, want it back to %.2f",
			portfolioAfter.PlacementAmount, portfolioBefore.PlacementAmount)
	}

	var successorGone models.Order
	err = DB.Where("id = ?", successor.ID).First(&successorGone).Error
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Errorf("successor %s still exists after the reversal (err=%v)", successor.ID, err)
	}

	var reversedCount, contraCount int64
	DB.Model(&models.Transaction{}).Where("order_id = ? AND status = ?", orderID, models.TxnReversed).Count(&reversedCount)
	DB.Model(&models.Transaction{}).Where("order_id = ? AND reversal_of_id IS NOT NULL", orderID).Count(&contraCount)
	t.Logf("matured leg now carries %d reversed posting(s) and %d contra entries", reversedCount, contraCount)
	if reversedCount == 0 {
		t.Error("expected the rollover's own postings to still be on record, marked Reversed")
	}
	if reversedCount != contraCount {
		t.Errorf("%d reversed postings but only %d contra entries — something was reversed without a counterpart",
			reversedCount, contraCount)
	}

	// Posted is still the right status for the four contra entries
	// themselves — only an *original* posting left Posted would mean the
	// reversal missed it.
	var originalStillPosted int64
	DB.Model(&models.Transaction{}).
		Where("order_id = ? AND status = ? AND reversal_of_id IS NULL", orderID, models.TxnPosted).
		Count(&originalStillPosted)
	if originalStillPosted != 0 {
		t.Errorf("%d original posting(s) on the matured leg are still Posted — the reversal missed them",
			originalStillPosted)
	}
}
