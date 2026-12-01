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

// Exercises capture → edit → delete against a real database, because the
// whole point of these two is what the database refuses: a posted entry is
// never edited or deleted, and a capture belongs to whoever raised it.
//
// It writes, so it only runs against a database it is explicitly pointed at,
// and it clears up after itself:
//
//	EDIT_DSN="host=localhost ... dbname=... sslmode=disable" go test ./internal/services/ -run EditDB
func TestTransactionEditAndDeleteDB(t *testing.T) {
	dsn := os.Getenv("EDIT_DSN")
	if dsn == "" {
		t.Skip("EDIT_DSN not set")
	}

	database, err := gorm.Open(postgres.Open(dsn), &gorm.Config{
		Logger: logger.Default.LogMode(logger.Silent),
	})
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	DB = database

	// Capture waits for a checker only while maker-checker is on; this test
	// is about that wait, so it switches it on and puts it back after.
	previous := settingValue(DB, SettingMakerChecker)
	DB.Save(&models.SystemSetting{Key: SettingMakerChecker, Value: "true", UpdatedAt: time.Now()})
	defer DB.Save(&models.SystemSetting{Key: SettingMakerChecker, Value: previous, UpdatedAt: time.Now()})

	maker := &models.User{ID: 7}
	checker := &models.User{ID: 5}

	capture := CreateTransactionInput{
		TxnType:       models.TxnTypeJournal,
		TxnDate:       "2026-01-15",
		Currency:      "USD",
		Amount:        1234.56,
		DebitAccount:  AccAccruedIncome,
		CreditAccount: AccFixedDepositIncome,
		Narration:     "Edit/delete test — safe to remove",
	}

	created, err := CreateTransaction(maker, capture)
	if err != nil {
		t.Fatalf("capture: %v", err)
	}
	// Whatever happens below, the row does not outlive the test.
	defer DB.Delete(&models.Transaction{}, "id = ?", created.ID)

	if created.Status != models.TxnPending {
		t.Fatalf("a capture should start pending, got %q", created.Status)
	}

	t.Run("the maker can correct it while it is pending", func(t *testing.T) {
		amended := capture
		amended.Amount = 999.99
		amended.Narration = "Corrected before posting"
		amended.CreditAccount = AccPrivateFinancingIncome

		updated, err := UpdateTransaction(maker, created.ID, amended)
		if err != nil {
			t.Fatalf("edit: %v", err)
		}
		if updated.Amount != 999.99 || updated.CreditAccount != AccPrivateFinancingIncome {
			t.Errorf("edit did not take: %+v", updated)
		}
		// The reference is what the entry is known by, so it survives.
		if updated.Reference != created.Reference {
			t.Errorf("reference changed from %q to %q", created.Reference, updated.Reference)
		}
		if updated.Status != models.TxnPending || updated.MakerID != maker.ID {
			t.Errorf("edit disturbed the capture's standing: %+v", updated)
		}
	})

	t.Run("nobody else can", func(t *testing.T) {
		if _, err := UpdateTransaction(checker, created.ID, capture); err == nil {
			t.Error("a checker was allowed to edit the capture they are to approve")
		}
		if err := DeleteTransaction(checker, created.ID); err == nil {
			t.Error("a checker was allowed to delete someone else's capture")
		}
	})

	t.Run("posting closes both doors", func(t *testing.T) {
		if _, err := PostTransaction(checker, created.ID); err != nil {
			t.Fatalf("post: %v", err)
		}
		defer func() {
			// Posting writes the journal pair; clear it with the row.
			DB.Delete(&models.JournalEntry{}, "transaction_id = ?", created.ID)
		}()

		if _, err := UpdateTransaction(maker, created.ID, capture); err == nil {
			t.Error("a posted entry was editable")
		}
		if err := DeleteTransaction(maker, created.ID); err == nil {
			t.Error("a posted entry was deletable")
		}
	})

	t.Run("a pending capture can be discarded", func(t *testing.T) {
		second, err := CreateTransaction(maker, capture)
		if err != nil {
			t.Fatalf("capture: %v", err)
		}
		if err := DeleteTransaction(maker, second.ID); err != nil {
			t.Fatalf("delete: %v", err)
		}

		var left int64
		DB.Model(&models.Transaction{}).Where("id = ?", second.ID).Count(&left)
		if left != 0 {
			t.Errorf("the capture survived deletion")
		}
		// Nothing was ever posted against it, so the ledger is untouched.
		var entries int64
		DB.Model(&models.JournalEntry{}).Where("transaction_id = ?", second.ID).Count(&entries)
		if entries != 0 {
			t.Errorf("deleting a pending capture left %d journal entries behind", entries)
		}
	})
}
