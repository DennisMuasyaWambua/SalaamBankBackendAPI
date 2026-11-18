package services

// The ledger's invariants, exercised against a real database — because the
// whole point of them is what the database refuses, and a trigger that is
// never fired is a trigger nobody knows works.
//
// It writes, so it only runs against a database it is explicitly pointed at,
// and it uses its own portfolio id so it cannot disturb anything else:
//
//	LEDGER_DSN="host=localhost ... dbname=... sslmode=disable" \
//	    go test ./internal/services/ -run LedgerDB

import (
	"os"
	"strings"
	"testing"

	"fundmanagementbackend/internal/models"
	"fundmanagementbackend/internal/money"

	"github.com/google/uuid"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestLedgerDBInvariants(t *testing.T) {
	dsn := os.Getenv("LEDGER_DSN")
	if dsn == "" {
		t.Skip("LEDGER_DSN not set")
	}

	database, err := gorm.Open(postgres.Open(dsn), &gorm.Config{
		Logger: logger.Default.LogMode(logger.Silent),
	})
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	DB = database
	invalidateChartCache()

	maker := &models.User{ID: 7, Name: "Maker"}
	checker := &models.User{ID: 5, Name: "Checker"}
	portfolio := uuid.NewString()

	post := func(input PostLedgerInput) (*models.LedgerTransaction, error) {
		var posted *models.LedgerTransaction
		err := withLedgerTransaction(func(tx *gorm.DB) error {
			var err error
			posted, err = postLedgerTransaction(tx, maker, checker, input)
			return err
		})
		return posted, err
	}

	deposit := func(amount string) PostLedgerInput {
		lines, err := buildCashFlowLines(cashFlowSpec{
			Direction: models.LedgerCashDeposit, Amount: dec(t, amount),
			Currency: "KES", FXRate: dec(t, "1"), ValueDate: "2026-11-02",
		})
		if err != nil {
			t.Fatalf("buildCashFlowLines: %v", err)
		}
		return PostLedgerInput{
			TransactionType: models.LedgerCashDeposit, PortfolioID: portfolio,
			BaseCurrency: "KES", TradeDate: "2026-11-02", SettlementDate: "2026-11-02",
			Narration: "Opening contribution", Lines: lines,
		}
	}

	t.Run("a balanced entry posts and reads back", func(t *testing.T) {
		posted, err := post(deposit("5000000.00"))
		if err != nil {
			t.Fatalf("post: %v", err)
		}
		if !strings.HasPrefix(posted.Reference, "TXN") {
			t.Errorf("reference = %s, want a TXN prefix", posted.Reference)
		}

		read, err := GetLedgerTransaction(posted.ID)
		if err != nil {
			t.Fatalf("read back: %v", err)
		}
		if len(read.Lines) != 2 {
			t.Fatalf("read back %d lines, want 2", len(read.Lines))
		}
		// Decimal in, decimal out, to the cent.
		var cash models.TransactionLine
		for _, line := range read.Lines {
			if line.AccountRole == models.RoleCash {
				cash = line
			}
		}
		if got := cash.Amount.StringFixed(money.PresentScale); got != "5000000.00" {
			t.Errorf("cash amount read back as %s, want 5000000.00", got)
		}
		if read.EnteredByUserID != maker.ID || read.ApprovedByUserID != checker.ID {
			t.Error("the entry should carry both the maker and the checker")
		}
	})

	t.Run("the maker cannot be the checker", func(t *testing.T) {
		err := withLedgerTransaction(func(tx *gorm.DB) error {
			_, err := postLedgerTransaction(tx, maker, maker, deposit("1000.00"))
			return err
		})
		if err == nil {
			t.Fatal("posting one's own entry should be refused")
		}
		if !strings.Contains(err.Error(), "cannot also post") {
			t.Errorf("error = %v, want the separation message", err)
		}
	})

	t.Run("settlement cannot precede the trade", func(t *testing.T) {
		input := deposit("1000.00")
		input.TradeDate, input.SettlementDate = "2026-11-05", "2026-11-02"
		if _, err := post(input); err == nil {
			t.Fatal("settling before the trade should be refused")
		}
	})

	// I1 at the database. The service check is bypassed deliberately: this
	// is the path a support script or a hand-written INSERT would take.
	t.Run("the database refuses an unbalanced entry", func(t *testing.T) {
		posted, err := post(deposit("250000.00"))
		if err != nil {
			t.Fatalf("post: %v", err)
		}

		err = withLedgerTransaction(func(tx *gorm.DB) error {
			return tx.Create(&models.TransactionLine{
				ID: uuid.NewString(), TransactionID: posted.ID, LineNo: 99,
				AccountCode: AccClientCash, AccountRole: models.RoleCash,
				PortfolioID: portfolio, Side: models.SideDebit,
				ValueDate: "2026-11-02", Currency: "KES",
				Amount: dec(t, "1.00"), FXRate: dec(t, "1"), BaseAmount: dec(t, "1.00"),
			}).Error
		})
		if err == nil {
			t.Fatal("a stray line should have unbalanced the entry and been refused")
		}
		if !strings.Contains(err.Error(), "E_UNBALANCED") {
			t.Errorf("error = %v, want E_UNBALANCED from the trigger", err)
		}
	})

	// I2: a posted entry is never rewritten.
	t.Run("the database refuses an edit to a posted entry", func(t *testing.T) {
		posted, err := post(deposit("100000.00"))
		if err != nil {
			t.Fatalf("post: %v", err)
		}

		err = DB.Model(&models.LedgerTransaction{}).Where("id = ?", posted.ID).
			Update("narration", "something else").Error
		if err == nil {
			t.Fatal("editing a posted entry should be refused")
		}
		if !strings.Contains(err.Error(), "E_IMMUTABLE") {
			t.Errorf("error = %v, want E_IMMUTABLE", err)
		}

		err = DB.Model(&models.TransactionLine{}).
			Where("transaction_id = ?", posted.ID).
			Update("amount", "1.00").Error
		if err == nil {
			t.Fatal("editing a posted line should be refused")
		}
		if !strings.Contains(err.Error(), "E_IMMUTABLE") {
			t.Errorf("line edit error = %v, want E_IMMUTABLE", err)
		}
	})

	t.Run("a delete affects nothing", func(t *testing.T) {
		posted, err := post(deposit("77000.00"))
		if err != nil {
			t.Fatalf("post: %v", err)
		}

		if err := DB.Where("id = ?", posted.ID).
			Delete(&models.LedgerTransaction{}).Error; err != nil {
			t.Fatalf("the delete should be swallowed, not error: %v", err)
		}
		if _, err := GetLedgerTransaction(posted.ID); err != nil {
			t.Errorf("the entry should still be there: %v", err)
		}

		var lines int64
		DB.Model(&models.TransactionLine{}).
			Where("transaction_id = ?", posted.ID).Count(&lines)
		if lines != 2 {
			t.Errorf("%d lines survive, want 2", lines)
		}
	})

	// I3: a correction is a reversal, once.
	t.Run("a reversal mirrors the original and happens once", func(t *testing.T) {
		posted, err := post(deposit("3000000.00"))
		if err != nil {
			t.Fatalf("post: %v", err)
		}

		// The maker of the original cannot reverse it either.
		if _, err := ReverseLedgerTransaction(maker, checker, posted.ID,
			"Captured against the wrong portfolio entirely"); err == nil {
			t.Fatal("the original's maker should not be able to reverse it")
		}

		reversal, err := ReverseLedgerTransaction(checker, maker, posted.ID,
			"Captured against the wrong portfolio entirely")
		if err != nil {
			t.Fatalf("reverse: %v", err)
		}
		if reversal.ReversalOfTransactionID == nil || *reversal.ReversalOfTransactionID != posted.ID {
			t.Error("the reversal should name what it reverses")
		}

		original, err := GetLedgerTransaction(posted.ID)
		if err != nil {
			t.Fatalf("read back: %v", err)
		}
		if !original.Reversed || original.Status != models.LedgerReversed {
			t.Error("the original should be flagged reversed")
		}
		if original.Narration != "Opening contribution" {
			t.Errorf("the original's narration changed to %q", original.Narration)
		}

		// The two together net to nothing on every account.
		type row struct {
			AccountCode string
			Net         string
		}
		var rows []row
		DB.Raw(`SELECT account_code,
			       SUM(CASE WHEN side='DEBIT' THEN base_amount ELSE -base_amount END)::text AS net
			  FROM transaction_lines
			 WHERE transaction_id IN (?, ?)
			 GROUP BY account_code`, posted.ID, reversal.ID).Scan(&rows)
		if len(rows) == 0 {
			t.Fatal("expected lines from both entries")
		}
		for _, r := range rows {
			net, err := money.NumericFromString(r.Net)
			if err != nil {
				t.Fatalf("parse %q: %v", r.Net, err)
			}
			if !net.IsZero() {
				t.Errorf("%s nets to %s after reversal, want zero", r.AccountCode, r.Net)
			}
		}

		if _, err := ReverseLedgerTransaction(checker, maker, posted.ID,
			"Trying to reverse the same entry a second time"); err == nil {
			t.Error("a second reversal should be refused")
		}
	})

	t.Run("the trial balance of the test portfolio is zero", func(t *testing.T) {
		var net string
		DB.Raw(`SELECT COALESCE(SUM(CASE WHEN side='DEBIT'
		                                THEN base_amount ELSE -base_amount END), 0)::text
		          FROM transaction_lines WHERE portfolio_id = ?`, portfolio).Scan(&net)
		balance, err := money.NumericFromString(net)
		if err != nil {
			t.Fatalf("parse %q: %v", net, err)
		}
		if !balance.IsZero() {
			t.Errorf("the portfolio's lines net to %s, want zero", net)
		}
	})
}
