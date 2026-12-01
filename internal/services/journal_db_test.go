package services

import (
	"os"
	"strings"
	"testing"
	"time"

	"fundmanagementbackend/internal/models"

	"github.com/google/uuid"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// The journal engine end to end against a real database: maker-checker,
// rejection, reversal, client cash, allocation and the period lock.
//
// It migrates the schema and writes, so it only runs against a database it
// is explicitly pointed at — a throwaway one:
//
//	JOURNAL_DSN="host=localhost port=55432 user=postgres password=test dbname=sibk_test sslmode=disable" \
//	  go test ./internal/services/ -run JournalDB
func TestJournalEngineDB(t *testing.T) {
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

	maker, checker := journalTestUsers(t)
	clientID, portfolioID := journalTestClient(t, maker)
	setSetting := func(key, value string) {
		t.Helper()
		if err := DB.Save(&models.SystemSetting{Key: key, Value: value, UpdatedAt: time.Now()}).Error; err != nil {
			t.Fatalf("setting %s: %v", key, err)
		}
	}
	setSetting(SettingMakerChecker, "true")
	setSetting(SettingFiguresSource, FiguresSourceLegacy)

	entriesOf := func(journalID string) []models.JournalEntry {
		var entries []models.JournalEntry
		DB.Where("transaction_id = ?", journalID).Order("created_at, id").Find(&entries)
		return entries
	}
	receipt := func(amount float64, date string) *models.Transaction {
		t.Helper()
		journal, err := CreateTransaction(maker, CreateTransactionInput{
			TxnType: models.TxnTypeReceipt, TxnDate: date, Currency: "USD", Amount: amount,
			PortfolioID: portfolioID, Narration: "Journal engine test receipt",
		})
		if err != nil {
			t.Fatalf("receipt: %v", err)
		}
		return journal
	}

	var posted *models.Transaction
	t.Run("a capture waits for a different person", func(t *testing.T) {
		journal := receipt(5000, "2026-06-01")
		if journal.Status != models.TxnPending {
			t.Fatalf("status = %s, want PENDING", journal.Status)
		}
		if n := len(entriesOf(journal.ID)); n != 0 {
			t.Fatalf("a pending journal wrote %d ledger lines", n)
		}
		if _, err := ApproveJournal(maker, journal.ID); err == nil {
			t.Fatal("the maker approved their own journal")
		}
		approved, err := ApproveJournal(checker, journal.ID)
		if err != nil {
			t.Fatalf("approve: %v", err)
		}
		if approved.Status != models.TxnPosted {
			t.Fatalf("status = %s, want POSTED", approved.Status)
		}
		entries := entriesOf(journal.ID)
		if len(entries) != 2 {
			t.Fatalf("posted lines = %d, want 2", len(entries))
		}
		for _, entry := range entries {
			if stringValue(entry.ClientID) != clientID || stringValue(entry.PortfolioID) != portfolioID {
				t.Errorf("line on %s missing its dimensions: %+v", entry.AccountCode, entry)
			}
			if entry.Category != models.LineReceipt || entry.NativeAmount != 5000 || entry.NativeCurrency != "USD" {
				t.Errorf("line on %s = category %q native %.2f %s", entry.AccountCode,
					entry.Category, entry.NativeAmount, entry.NativeCurrency)
			}
		}
		posted = approved
	})

	cashAccount := AccCashAbsaUSD

	t.Run("pending outflows count against what is available", func(t *testing.T) {
		available, err := ClientCashAvailable(clientID, cashAccount)
		if err != nil {
			t.Fatal(err)
		}
		if available != 5000 {
			t.Fatalf("available = %.2f, want 5000", available)
		}
		first, err := CreateTransaction(maker, CreateTransactionInput{
			TxnType: models.TxnTypeWithdrawal, TxnDate: "2026-06-02", Currency: "USD", Amount: 3000,
			PortfolioID: portfolioID,
		})
		if err != nil || len(first.Exceptions) != 0 {
			t.Fatalf("withdrawal within funds: err %v, exceptions %v", err, first.Exceptions)
		}
		second, err := CreateTransaction(maker, CreateTransactionInput{
			TxnType: models.TxnTypeWithdrawal, TxnDate: "2026-06-02", Currency: "USD", Amount: 3000,
			PortfolioID: portfolioID,
		})
		if err != nil {
			t.Fatalf("while the ledger is not the book of record a shortfall is flagged, not refused: %v", err)
		}
		if len(second.Exceptions) != 1 || !strings.Contains(second.Exceptions[0], "Insufficient client funds") {
			t.Fatalf("exceptions = %v, want the shortfall flagged", second.Exceptions)
		}

		setSetting(SettingFiguresSource, FiguresSourceLedger)
		defer setSetting(SettingFiguresSource, FiguresSourceLegacy)
		if _, err := CreateTransaction(maker, CreateTransactionInput{
			TxnType: models.TxnTypeWithdrawal, TxnDate: "2026-06-02", Currency: "USD", Amount: 3000,
			PortfolioID: portfolioID,
		}); err == nil {
			t.Fatal("with the ledger as book of record an overdraw was accepted")
		}

		for _, journal := range []*models.Transaction{first, second} {
			if _, err := RejectJournal(checker, journal.ID, "Test clean-up"); err != nil {
				t.Fatalf("reject: %v", err)
			}
		}
	})

	t.Run("rejection needs a reason and leaves no ledger lines", func(t *testing.T) {
		journal := receipt(100, "2026-06-03")
		if _, err := RejectJournal(checker, journal.ID, " "); err == nil {
			t.Fatal("rejected without a reason")
		}
		rejected, err := RejectJournal(checker, journal.ID, "Wrong portfolio")
		if err != nil {
			t.Fatalf("reject: %v", err)
		}
		if rejected.Status != models.TxnRejected || rejected.RejectionReason != "Wrong portfolio" {
			t.Fatalf("rejected = %+v", rejected)
		}
		if _, err := ApproveJournal(checker, journal.ID); err == nil {
			t.Fatal("a rejected journal was approved")
		}
		if n := len(entriesOf(journal.ID)); n != 0 {
			t.Fatalf("a rejected journal has %d ledger lines", n)
		}
	})

	t.Run("allocation carries a client journal's profit to the client's trust funds", func(t *testing.T) {
		journal, err := CaptureJournal(maker, JournalInput{
			Source: JournalSourceInvestment, Date: "2026-06-30", ClientID: clientID, PortfolioID: portfolioID,
			Narration: "Accrual test", Allocate: true,
			Lines: []JournalLineInput{
				{Account: AccAccruedIncome, Debit: 1000},
				{Account: AccFixedDepositIncome, Credit: 1000},
				{Account: AccCustodyFeeExpense, Debit: 10},
				{Account: AccCustodyFeePayable, Credit: 10},
			},
		})
		if err != nil {
			t.Fatalf("capture: %v", err)
		}
		if len(journal.ProposedLines) != 6 {
			t.Fatalf("lines = %d, want the 4 given plus 2 allocation lines", len(journal.ProposedLines))
		}
		if _, err := ApproveJournal(checker, journal.ID); err != nil {
			t.Fatalf("approve: %v", err)
		}
		trust, _ := clientFundsAccount(clientID)
		var allocated float64
		for _, entry := range entriesOf(journal.ID) {
			if entry.AccountCode == trust && entry.Side == models.SideCredit && entry.Category == models.LineAlloc {
				allocated += entry.Amount
			}
		}
		if allocated != 990 {
			t.Fatalf("allocated to client trust = %.2f, want 990", allocated)
		}
	})

	t.Run("a reversal is approved like any other journal", func(t *testing.T) {
		reversal, err := ReverseJournal(maker, posted.ID, "Receipt was for another client", "")
		if err != nil {
			t.Fatalf("reverse: %v", err)
		}
		if reversal.Status != models.TxnPending {
			t.Fatalf("reversal status = %s, want PENDING", reversal.Status)
		}
		if original, _ := loadTransaction(posted.ID); original.Status != models.TxnPosted {
			t.Fatalf("original became %s before its reversal posted", original.Status)
		}
		if _, err := ReverseJournal(maker, posted.ID, "again", ""); err == nil {
			t.Fatal("a second reversal was raised while one is pending")
		}
		if _, err := ApproveJournal(checker, reversal.ID); err != nil {
			t.Fatalf("approve reversal: %v", err)
		}
		if original, _ := loadTransaction(posted.ID); original.Status != models.TxnReversed {
			t.Fatalf("original = %s, want REVERSED", original.Status)
		}
		var net float64
		for _, journalID := range []string{posted.ID, reversal.ID} {
			for _, entry := range entriesOf(journalID) {
				if entry.AccountCode == cashAccount {
					if entry.Side == models.SideDebit {
						net += entry.NativeAmount
					} else {
						net -= entry.NativeAmount
					}
				}
			}
		}
		if net != 0 {
			t.Fatalf("receipt and its reversal net to %.2f on cash, want 0", net)
		}
		if _, err := ReverseJournal(checker, reversal.ID, "undo the undo", ""); err == nil {
			t.Fatal("a reversal was reversed")
		}
	})

	t.Run("a draft is submitted, then approved", func(t *testing.T) {
		draft, err := CaptureManualJournal(maker, JournalRequest{
			Date: "2026-07-01", Narration: "Draft test", Draft: true,
			Lines: []JournalLineInput{
				{Account: AccBankCharges, Debit: 25},
				{Account: AccCashHouse, Credit: 25},
			},
		})
		if err != nil {
			t.Fatalf("draft: %v", err)
		}
		if draft.Status != models.TxnDraft {
			t.Fatalf("status = %s, want DRAFT", draft.Status)
		}
		if _, err := ApproveJournal(checker, draft.ID); err == nil {
			t.Fatal("a draft was approved before being submitted")
		}
		if _, err := SubmitJournal(maker, draft.ID); err != nil {
			t.Fatalf("submit: %v", err)
		}
		if _, err := ApproveJournal(checker, draft.ID); err != nil {
			t.Fatalf("approve: %v", err)
		}
	})

	t.Run("with maker-checker off a capture posts at once", func(t *testing.T) {
		setSetting(SettingMakerChecker, "false")
		defer setSetting(SettingMakerChecker, "true")
		journal := receipt(700, "2026-07-02")
		if journal.Status != models.TxnPosted || len(entriesOf(journal.ID)) != 2 {
			t.Fatalf("status = %s with %d lines, want POSTED with 2", journal.Status, len(entriesOf(journal.ID)))
		}
	})

	t.Run("a locked day refuses postings, in the service and in the database", func(t *testing.T) {
		now := time.Now()
		lock := models.DayLock{BusinessDate: "2026-07-31", Status: models.DayLocked,
			LockedByUserID: &checker.ID, LockedAt: &now}
		if err := DB.Create(&lock).Error; err != nil {
			t.Fatalf("lock: %v", err)
		}
		defer DB.Delete(&models.DayLock{}, "business_date = ?", lock.BusinessDate)

		if _, err := CreateTransaction(maker, CreateTransactionInput{
			TxnType: models.TxnTypeReceipt, TxnDate: "2026-07-15", Currency: "USD", Amount: 10,
			PortfolioID: portfolioID,
		}); err == nil {
			t.Fatal("captured a journal dated in a locked period")
		}
		err := DB.Create(&models.JournalEntry{
			ID: uuid.NewString(), EntryNo: "JE-LOCKTEST", TransactionID: posted.ID, EntryDate: "2026-07-15",
			AccountCode: AccCashHouse, Side: models.SideDebit, Amount: 1, Currency: "USD", CreatedAt: now,
		}).Error
		if err == nil || !strings.Contains(err.Error(), "E_DAY_LOCKED") {
			t.Fatalf("the database accepted a line in a locked period: %v", err)
		}
	})

	t.Run("the boot backfill gives an old posting its dimensions", func(t *testing.T) {
		// A receipt as the system wrote it before journals carried lines:
		// one debit, one credit, and nothing on the entries but the account.
		date := time.Now().AddDate(1, 0, 0).Format(dateLayout)
		trust, _ := clientFundsAccount(clientID)
		legacy := models.Transaction{
			ID: uuid.NewString(), Reference: "RCT-LEGACY-" + uuid.NewString()[:6], TxnType: models.TxnTypeReceipt,
			TxnDate: date, PortfolioID: &portfolioID, ClientID: &clientID, Currency: "KES", Amount: 12900,
			FXRate: 1.0 / 129.0, BaseAmount: 100, DebitAccount: AccCashAbsaKES, CreditAccount: trust,
			Status: models.TxnPosted, MakerID: maker.ID, CreatedAt: time.Now(),
		}
		if err := DB.Create(&legacy).Error; err != nil {
			t.Fatalf("legacy transaction: %v", err)
		}
		for _, side := range []string{models.SideDebit, models.SideCredit} {
			account := legacy.DebitAccount
			if side == models.SideCredit {
				account = legacy.CreditAccount
			}
			if err := DB.Create(&models.JournalEntry{
				ID: uuid.NewString(), EntryNo: "JE-LEGACY", TransactionID: legacy.ID, EntryDate: date,
				AccountCode: account, Side: side, Amount: 100, Currency: "USD", CreatedAt: time.Now(),
			}).Error; err != nil {
				t.Fatalf("legacy entry: %v", err)
			}
		}

		backfillJournalLineDimensions()
		backfillJournalLineDimensions() // and again: a second run changes nothing

		for _, entry := range entriesOf(legacy.ID) {
			if stringValue(entry.ClientID) != clientID || stringValue(entry.PortfolioID) != portfolioID ||
				entry.Category != models.LineReceipt || entry.NativeAmount != 12900 || entry.NativeCurrency != "KES" {
				t.Errorf("backfilled line on %s = %+v", entry.AccountCode, entry)
			}
			if entry.CustodianID == nil {
				t.Errorf("backfilled line on %s has no custodian", entry.AccountCode)
			}
		}
		available, _ := ClientCashAvailable(clientID, AccCashAbsaKES)
		if available != 12900 {
			t.Errorf("KES cash available = %.2f, want 12900 in shillings", available)
		}
	})

	t.Run("journal numbers are unique", func(t *testing.T) {
		var duplicates int64
		DB.Raw(`SELECT COUNT(*) FROM (SELECT entry_no FROM journal_entries WHERE entry_no ~ '^JE-[0-9]+$'
			GROUP BY entry_no HAVING COUNT(DISTINCT transaction_id) > 1) d`).Scan(&duplicates)
		if duplicates != 0 {
			t.Fatalf("%d journal numbers are shared by more than one journal", duplicates)
		}
	})

	t.Run("the ledger balances", func(t *testing.T) {
		balance, err := BuildTrialBalance("", "")
		if err != nil {
			t.Fatal(err)
		}
		if !balance.Balanced {
			t.Fatalf("trial balance debits %.2f ≠ credits %.2f", balance.TotalDebit, balance.TotalCredit)
		}
	})
}

func journalTestUsers(t *testing.T) (maker, checker *models.User) {
	t.Helper()
	var role models.Role
	if err := DB.Where("name = ?", "JOURNAL TEST").FirstOrCreate(&role, models.Role{Name: "JOURNAL TEST"}).Error; err != nil {
		t.Fatalf("role: %v", err)
	}
	user := func(name string) *models.User {
		email := strings.ToLower(strings.ReplaceAll(name, " ", ".")) + "@journal.test"
		account := models.User{RoleID: role.ID, Name: name, Email: email, Password: "x"}
		if err := DB.Where("email = ?", email).FirstOrCreate(&account).Error; err != nil {
			t.Fatalf("user: %v", err)
		}
		account.Role = models.Role{Name: role.Name, Permissions: []models.Permission{
			{Name: PermAccountingWrite}, {Name: PermAccountingPost},
		}}
		return &account
	}
	return user("Journal Maker"), user("Journal Checker")
}

func journalTestClient(t *testing.T, maker *models.User) (clientID, portfolioID string) {
	t.Helper()
	custodian := models.Custodian{ID: uuid.NewString(), Name: "Absa Custody " + uuid.NewString()[:8], Active: true}
	if err := DB.Create(&custodian).Error; err != nil {
		t.Fatalf("custodian: %v", err)
	}
	client := models.ClientProfile{ClientID: uuid.NewString(), ClientType: "INDIVIDUAL",
		OnboardingStatus: StatusActive, AccountOfficerID: maker.ID}
	if err := DB.Omit("IndividualDetail", "CorporateDetail", "AccountOfficer").Create(&client).Error; err != nil {
		t.Fatalf("client: %v", err)
	}
	portfolio := models.Portfolio{ID: uuid.NewString(), ClientID: client.ClientID, ManagerID: maker.ID,
		Name: "Journal test portfolio", Currency: "USD", Status: PortfolioActive,
		CustodianID: &custodian.ID, Custodian: custodian.Name, CreatedAt: time.Now()}
	if err := DB.Omit("IPS", "Orders", "Assignments").Create(&portfolio).Error; err != nil {
		t.Fatalf("portfolio: %v", err)
	}
	return client.ClientID, portfolio.ID
}
