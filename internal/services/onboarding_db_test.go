package services

import (
	"os"
	"testing"
	"time"

	"fundmanagementbackend/internal/models"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// The client onboarding wizard end to end against a real database: a
// Wakala holding and its opening journal, raised by one person and posted
// only once a different one approves; a placeholder holding that is never
// promoted to a live order.
//
//	JOURNAL_DSN="host=localhost port=55432 user=postgres password=test dbname=sibk_test sslmode=disable" \
//	  go test ./internal/services/ -run OnboardingDB
func TestOnboardingEngineDB(t *testing.T) {
	dsn := os.Getenv("JOURNAL_DSN")
	if dsn == "" {
		t.Skip("JOURNAL_DSN not set")
	}
	database, err := gorm.Open(postgres.Open(dsn), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	DB = database
	SynchronizeDatabase()
	EnsureChartOfAccountsSeeded()
	EnsureNeedsHoldingBackfilled()

	maker, checker := journalTestUsers(t)
	clientID, portfolioID := journalTestClient(t, maker)
	setSetting := func(key, value string) {
		t.Helper()
		if err := DB.Save(&models.SystemSetting{Key: key, Value: value, UpdatedAt: time.Now()}).Error; err != nil {
			t.Fatalf("setting %s: %v", key, err)
		}
	}
	setSetting(SettingMakerChecker, "true")

	trustAccount, err := clientFundsAccount(clientID)
	if err != nil {
		t.Fatalf("provision trust account: %v", err)
	}

	holdings := []OnboardingHoldingInput{
		{
			AssetClass: "WAKALA", CustodyAccount: "1220", Currency: "USD", FaceAmount: 1000000,
			ProfitRate: 0.0425, StartDate: "2026-01-01", MaturityDate: "2026-08-14",
			ShariahCertRef: "SSB/TEST-1", Counterparty: "Absa Bank Kenya PLC",
		},
		{
			AssetClass: "WAKALA", CustodyAccount: "1220", Currency: "USD", FaceAmount: 500000,
			IsPlaceholder: true,
		},
	}

	preview, err := ValidateOnboardingBatch(clientID, "2026-01-01", holdings, nil, nil, nil)
	if err != nil {
		t.Fatalf("validate (holdings only): %v", err)
	}
	if len(preview.Errors) != 0 {
		t.Fatalf("unexpected errors validating holdings: %+v", preview.Errors)
	}
	if len(preview.AssignedHoldingIDs) != 2 {
		t.Fatalf("assigned ids = %d, want 2", len(preview.AssignedHoldingIDs))
	}
	liveHoldingID := preview.AssignedHoldingIDs[0].HoldingID
	placeholderHoldingID := preview.AssignedHoldingIDs[1].HoldingID
	holdings = preview.Holdings

	lines := []LineInput{
		{AccountCode: "1220", HoldingID: liveHoldingID, Currency: "USD", Debit: 1000000, Description: "Wakala deposit"},
		{AccountCode: trustAccount, Currency: "USD", Credit: 1000000, Description: "Initial investment"},
	}

	result, err := ValidateOnboardingBatch(clientID, "2026-01-01", holdings, lines, nil, nil)
	if err != nil {
		t.Fatalf("validate: %v", err)
	}
	if len(result.Errors) != 0 {
		t.Fatalf("unexpected errors: %+v", result.Errors)
	}
	if !result.Balanced {
		t.Fatal("expected the batch to balance")
	}

	t.Run("a maker cannot approve their own batch", func(t *testing.T) {
		batch, err := SubmitOnboardingBatch(maker, clientID, "2026-01-01", portfolioID, "test batch",
			result.Holdings, result.Lines, nil, nil, nil)
		if err != nil {
			t.Fatalf("submit: %v", err)
		}
		if batch.Status != models.OnboardingPendingApproval {
			t.Fatalf("status = %s, want PENDING_APPROVAL", batch.Status)
		}
		if _, err := ApproveOnboardingBatch(maker, batch.ID); err == nil {
			t.Fatal("the maker approved their own batch")
		}

		approved, err := ApproveOnboardingBatch(checker, batch.ID)
		if err != nil {
			t.Fatalf("approve: %v", err)
		}
		if approved.Status != models.OnboardingApproved {
			t.Fatalf("status = %s, want APPROVED", approved.Status)
		}

		var holdingRows []models.ClientHolding
		if err := DB.Where("batch_id = ?", batch.ID).Order("face_amount DESC").Find(&holdingRows).Error; err != nil {
			t.Fatalf("load holdings: %v", err)
		}
		if len(holdingRows) != 2 {
			t.Fatalf("holdings = %d, want 2", len(holdingRows))
		}
		live, placeholder := holdingRows[0], holdingRows[1]
		if live.OrderID == nil {
			t.Fatal("the non-placeholder holding was not promoted to an order")
		}
		if placeholder.OrderID != nil {
			t.Fatal("the placeholder holding was promoted to an order, but should wait for its real terms")
		}

		var order models.Order
		if err := DB.Where("id = ?", *live.OrderID).First(&order).Error; err != nil {
			t.Fatalf("load order: %v", err)
		}
		if order.ExternalRef != liveHoldingID || order.Status != OrderApproved {
			t.Fatalf("order external_ref=%s status=%s, want %s/%s", order.ExternalRef, order.Status, liveHoldingID, OrderApproved)
		}
		if order.ShariahCertRef != "SSB/TEST-1" {
			t.Fatalf("order shariah_cert_ref = %q, want SSB/TEST-1", order.ShariahCertRef)
		}

		var entries []models.JournalEntry
		if err := DB.Where("transaction_id = ?", batch.JournalIDs).Find(&entries).Error; err != nil {
			t.Fatalf("load journal entries: %v", err)
		}
		if len(entries) != 2 {
			t.Fatalf("posted journal lines = %d, want 2", len(entries))
		}
	})

	_ = placeholderHoldingID
}
